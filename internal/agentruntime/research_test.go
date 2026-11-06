package agentruntime

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DituLin/Atrium/internal/agentcore"
	"github.com/DituLin/Atrium/internal/agentresearch"
	"github.com/stretchr/testify/require"
)

type researchFixture struct {
	*monitorFixture
	callsPath string
	modePath  string
}

// A real subprocess consumes the public model protocol. It is a deterministic
// local fixture, never a real model or network client.
const researchFixtureAdapter = `import json,sys,os,time
req=json.load(sys.stdin)
assert 'PRIVATE_REGISTRY_CANARY' not in json.dumps(req)
p=json.loads(req['prompt'].split('\nREQUEST_JSON:\n',1)[1])
base=os.path.dirname(__file__)
mode=open(os.path.join(base,'research-mode')).read()
with open(os.path.join(base,'research-calls'),'a') as f: f.write(json.dumps({'operation':p['operation'],'round':p['binding']['round'],'sources':[s['source_id'] for s in p['sources']]})+'\n')
if p['operation']=='plan':
 steps=[{'id':'analyze_'+s['source_id'],'kind':'analyze','source_id':s['source_id'],'focus':'Read the selected fields','dependencies':[]} for s in p['sources']]
 steps.append({'id':'summary','kind':'synthesize','focus':'Compare verified source fields','dependencies':[s['id'] for s in steps]})
 result={'schema':1,'steps':steps}
else:
 if p['operation']=='analyze': time.sleep(.15)
 result=dict(schema=1,**p['binding'],facts=[],unknown_fields=[],interpretations=[],recommendations=[])
 for s in p['sources']:
  doc=json.loads(s['content'])
  for pointer in ['/name','/version','/license','/engines/node']:
   value=doc;reason=''
   for part in pointer[1:].split('/'):
    if not isinstance(value,dict): reason='not_string';break
    if part not in value: reason='missing';break
    value=value[part]
   if not reason and not isinstance(value,str): reason='not_string'
   if reason: result['unknown_fields'].append({'source_id':s['source_id'],'pointer':pointer,'reason':reason})
   else: result['facts'].append({'source_id':s['source_id'],'artifact_sha256':s['artifact_sha256'],'pointer':pointer,'value':value})
 if p['operation']=='synthesize' and (mode=='always_bad' or (mode=='repair_once' and p['binding']['round']==0)):
  result['facts'][0]['value']='WRONG_SYNTHETIC_VALUE'
text=json.dumps(result) if mode!='malformed' else 'not JSON'
print(json.dumps({'text':text,'summary':'Synthetic public research fixture'}))
`

func newResearchFixture(t *testing.T, mode string) *researchFixture {
	t.Helper()
	f := &researchFixture{monitorFixture: newMonitorFixture(t)}
	f.bodies["https://example.org/a"] = `{"name":"synthetic-alpha","version":"1.0.0","license":"MIT"}`
	f.bodies["https://example.org/b"] = `{"name":"synthetic-beta","version":"2.0.0","engines":{"node":">=22"}}`
	f.perceive(t)
	f.runTasks(t)
	f.perceive(t)
	cfg := &f.engine.Tools.Config
	adapter := filepath.Join(cfg.DataDir, "research-adapter.py")
	require.NoError(t, os.WriteFile(adapter, []byte(researchFixtureAdapter), 0600))
	python, err := exec.LookPath("python3")
	require.NoError(t, err)
	cfg.NodePath = python
	cfg.AdapterPath = adapter
	cfg.ModelEnvFile = filepath.Join(cfg.DataDir, "research-env.json")
	require.NoError(t, os.WriteFile(cfg.ModelEnvFile, []byte(`{"ATRIUM_AGENT_PROVIDER":"synthetic","ATRIUM_AGENT_MODEL":"fixture"}`), 0600))
	cfg.ModelDataPolicy = "operator-approved"
	cfg.DocumentSources = map[string]string{"PRIVATE_REGISTRY_CANARY": filepath.Join(cfg.DataDir, "not-read")}
	cfg.PublicResearchGoals = []agentcore.ResearchGoalSpec{{ID: "packages", Title: "Public package research", MonitorID: "ecosystem", Objective: "Compare the selected public package metadata", Profile: agentresearch.Profile, Priority: 50}}
	f.callsPath = filepath.Join(cfg.DataDir, "research-calls")
	f.modePath = filepath.Join(cfg.DataDir, "research-mode")
	require.NoError(t, os.WriteFile(f.modePath, []byte(mode), 0600))
	require.NoError(t, cfg.Validate())
	f.reopen(t)
	return f
}
func (f *researchFixture) goal(t *testing.T) agentcore.ResearchGoal {
	t.Helper()
	goals, err := f.engine.Store.ResearchGoals(context.Background())
	require.NoError(t, err)
	require.Len(t, goals, 1)
	return goals[0]
}
func (f *researchFixture) runs(t *testing.T) []agentcore.ResearchRun {
	t.Helper()
	runs, err := f.engine.Store.ResearchRuns(context.Background(), "packages", "", 64)
	require.NoError(t, err)
	return runs
}
func (f *researchFixture) modelCalls(t *testing.T) int {
	t.Helper()
	raw, err := os.ReadFile(f.callsPath)
	if os.IsNotExist(err) {
		return 0
	}
	require.NoError(t, err)
	return len(strings.Split(strings.TrimSpace(string(raw)), "\n"))
}
func (f *researchFixture) pump(t *testing.T) {
	t.Helper()
	for i := 0; i < 40; i++ {
		f.perceive(t)
		ran, err := f.engine.Tick(context.Background(), "research-test")
		require.NoError(t, err)
		if !ran {
			// A verify acceptance may advance a phase without enqueuing until next poll.
			f.perceive(t)
			ran, err = f.engine.Tick(context.Background(), "research-test")
			require.NoError(t, err)
			if !ran {
				return
			}
		}
	}
	t.Fatal("research reconciliation did not quiesce")
}
func (f *researchFixture) approveDelivery(t *testing.T, approve bool) {
	t.Helper()
	snap, err := f.engine.Store.Snapshot(context.Background())
	require.NoError(t, err)
	found := false
	for _, a := range snap.Outbox {
		if a.Status == "pending" {
			task, err := f.engine.Store.Get(context.Background(), a.TaskID)
			require.NoError(t, err)
			require.Equal(t, "delivery.review", task.Kind)
			require.False(t, found)
			found = true
			require.NoError(t, f.engine.Store.Decide(context.Background(), a.ID, a.Digest, approve, "synthetic-reviewer"))
		}
	}
	require.True(t, found)
}

func TestResearchRuntimeDeliveryRestartAndUnchangedEvidence(t *testing.T) {
	f := newResearchFixture(t, "valid")
	f.pump(t)
	runs := f.runs(t)
	require.Len(t, runs, 1)
	require.Equal(t, "awaiting_review", runs[0].State)
	require.Equal(t, 4, f.modelCalls(t))
	runID := runs[0].ID
	for _, binding := range runs[0].Tasks {
		task, err := f.engine.Store.Get(context.Background(), binding.TaskID)
		require.NoError(t, err)
		if task.Status == "succeeded" {
			for _, a := range task.Result.Artifacts {
				_, err = ReadVerifiedArtifact(f.engine.Tools.Config.ArtifactDir, a)
				require.NoError(t, err)
			}
		}
	}
	f.reopen(t)
	f.pump(t)
	require.Equal(t, 4, f.modelCalls(t))
	require.Equal(t, runID, f.runs(t)[0].ID)
	f.approveDelivery(t, true)
	f.pump(t)
	require.Equal(t, "delivered", f.runs(t)[0].State)
	require.Equal(t, "active", f.goal(t).State)
	f.now = f.now.Add(301 * time.Second)
	f.pump(t)
	require.Equal(t, 4, f.modelCalls(t))
	require.Len(t, f.runs(t), 1)
	require.Equal(t, "unchanged", f.cycles(t)[0].Classification)
}

func TestResearchRuntimeBoundedRepairAndExhaustion(t *testing.T) {
	for _, mode := range []string{"repair_once", "always_bad"} {
		t.Run(mode, func(t *testing.T) {
			f := newResearchFixture(t, mode)
			f.pump(t)
			runs := f.runs(t)
			require.Len(t, runs, 1)
			if mode == "repair_once" {
				require.Equal(t, "awaiting_review", runs[0].State)
				require.Equal(t, 1, runs[0].RepairRound)
				require.Equal(t, 5, f.modelCalls(t))
			} else {
				require.Equal(t, "failed", runs[0].State)
				require.Equal(t, "needs_review", f.goal(t).State)
				require.Equal(t, 2, runs[0].RepairRound)
				require.Equal(t, 6, f.modelCalls(t))
			}
			f.reopen(t)
			f.pump(t)
			want := 5
			if mode == "always_bad" {
				want = 6
			}
			require.Equal(t, want, f.modelCalls(t))
		})
	}
}

func TestResearchRuntimeRejectedAndMalformedDoNotRepeatModels(t *testing.T) {
	for _, mode := range []string{"valid", "malformed"} {
		t.Run(mode, func(t *testing.T) {
			f := newResearchFixture(t, mode)
			f.pump(t)
			if mode == "valid" {
				f.approveDelivery(t, false)
				f.pump(t)
				require.Equal(t, "rejected", f.runs(t)[0].State)
			} else {
				require.Equal(t, "failed", f.runs(t)[0].State)
			}
			require.Equal(t, "needs_review", f.goal(t).State)
			calls := f.modelCalls(t)
			f.reopen(t)
			f.pump(t)
			require.Equal(t, calls, f.modelCalls(t))
		})
	}
}

func TestResearchRuntimeChangedEvidenceSupersedesPendingDelivery(t *testing.T) {
	f := newResearchFixture(t, "valid")
	f.pump(t)
	old := f.runs(t)[0]
	snap, err := f.engine.Store.Snapshot(context.Background())
	require.NoError(t, err)
	require.Len(t, snap.Outbox, 1)
	approval := snap.Outbox[0]
	f.now = f.now.Add(301 * time.Second)
	f.bodies["https://example.org/a"] = `{"name":"synthetic-alpha","version":"1.1.0","license":"MIT"}`
	f.pump(t)
	require.Equal(t, 8, f.modelCalls(t))
	runs := f.runs(t)
	require.Len(t, runs, 2)
	previous, err := f.engine.Store.GetResearchRun(context.Background(), old.ID)
	require.NoError(t, err)
	require.Equal(t, "superseded", previous.State)
	require.ErrorIs(t, f.engine.Store.Decide(context.Background(), approval.ID, approval.Digest, true, "synthetic-reviewer"), agentcore.ErrConflict)
	require.NotEqual(t, old.EvidenceDigest, runs[0].EvidenceDigest)
}

func TestResearchRuntimeAnalysisBranchesRunInParallel(t *testing.T) {
	f := newResearchFixture(t, "valid")
	// Use the actual clock for overlap evidence; other scheduling fixtures use
	// a controllable clock and therefore cannot prove execution overlap.
	require.NoError(t, f.engine.Store.Close())
	store, openErr := agentcore.Open(filepath.Join(f.engine.Tools.Config.DataDir, "agent.db"), agentcore.Options{Capabilities: f.engine.Tools.Config.Capabilities(), Now: time.Now, MaxRunsPerHour: 100})
	require.NoError(t, openErr)
	f.engine.Store = store
	f.perceive(t)
	ran, err := f.engine.Tick(context.Background(), "planner")
	require.NoError(t, err)
	require.True(t, ran)
	f.perceive(t)
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ran, err := f.engine.Tick(context.Background(), "parallel")
			if err == nil && !ran {
				err = errors.New("analysis_not_claimed")
			}
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	snap, err := f.engine.Store.Snapshot(context.Background())
	require.NoError(t, err)
	analyses := []agentcore.Run{}
	for _, run := range snap.Runs {
		task, err := f.engine.Store.Get(context.Background(), run.TaskID)
		require.NoError(t, err)
		if task.Kind == "public.research.analyze" {
			analyses = append(analyses, run)
		}
	}
	require.Len(t, analyses, 2)
	require.NotNil(t, analyses[0].FinishedAt)
	require.NotNil(t, analyses[1].FinishedAt)
	require.True(t, analyses[0].StartedAt.Before(*analyses[1].FinishedAt) && analyses[1].StartedAt.Before(*analyses[0].FinishedAt))
}

func TestResearchPromptRejectsEscapingExpansionWithoutTruncation(t *testing.T) {
	_, err := buildResearchPrompt(researchPromptInput{Operation: "analyze", Sources: []researchPromptSource{{Text: strings.Repeat("\x00", 6000)}}})
	require.ErrorContains(t, err, "public_research_input_limit")
}

func TestResearchRuntimeTamperedRawEvidenceNeverReachesModel(t *testing.T) {
	f := newResearchFixture(t, "valid")
	cycle := f.cycles(t)[0]
	artifact := cycle.Accepted["a"].Artifact
	require.NoError(t, os.WriteFile(filepath.Join(f.engine.Tools.Config.ArtifactDir, artifact.Path), []byte("tampered synthetic evidence"), 0600))
	f.pump(t)
	require.Zero(t, f.modelCalls(t))
	require.Equal(t, "needs_review", f.goal(t).State)
}

func TestResearchRuntimeDisclosureApprovalPrecedesModel(t *testing.T) {
	f := newResearchFixture(t, "valid")
	f.engine.Tools.Config.ModelDataPolicy = "approval"
	require.NoError(t, f.engine.Tools.Config.Validate())
	f.reopen(t)
	f.pump(t)
	require.Zero(t, f.modelCalls(t))
	snap, err := f.engine.Store.Snapshot(context.Background())
	require.NoError(t, err)
	require.Len(t, snap.Outbox, 1)
	approval := snap.Outbox[0]
	require.Equal(t, "pending", approval.Status)
	run := f.runs(t)[0]
	for _, source := range run.Evidence {
		require.Contains(t, string(approval.Payload), source.SHA256)
	}
	require.NoError(t, f.engine.Store.Decide(context.Background(), approval.ID, approval.Digest, true, "synthetic-public-disclosure"))
	f.pump(t)
	require.Equal(t, 1, f.modelCalls(t)) // Analysis disclosures remain independently gated.
	snap, err = f.engine.Store.Snapshot(context.Background())
	require.NoError(t, err)
	pending := 0
	for _, a := range snap.Outbox {
		if a.Status == "pending" {
			pending++
		}
	}
	require.Equal(t, 2, pending)
}

func TestResearchRuntimeTamperAfterReceiptDoesNotAcceptGoalRun(t *testing.T) {
	f := newResearchFixture(t, "valid")
	f.pump(t)
	run := f.runs(t)[0]
	f.approveDelivery(t, true)
	ran, err := f.engine.Tick(context.Background(), "local-delivery")
	require.NoError(t, err)
	require.True(t, ran)
	require.NoError(t, os.WriteFile(filepath.Join(f.engine.Tools.Config.ArtifactDir, run.Evidence[0].Artifact.Path), []byte("tampered after receipt"), 0600))
	f.perceive(t)
	require.Equal(t, "failed", f.runs(t)[0].State)
	require.Equal(t, "needs_review", f.goal(t).State)
	require.Empty(t, f.goal(t).LastDeliveredRunID)
}

func TestResearchSeparatelyReadGoalRemainsBoundToApprovedRun(t *testing.T) {
	f := newResearchFixture(t, "valid")
	f.perceive(t)
	run := f.runs(t)[0]
	goal := f.goal(t)
	require.True(t, researchGoalBoundToRun(goal, run))
	// Simulate configuration changing after the first scope read, before the
	// separately fetched goal is used to construct a model prompt.
	specs := append([]agentcore.ResearchGoalSpec(nil), f.engine.Tools.Config.PublicResearchGoals...)
	specs[0].Objective = "NEW_UNAPPROVED_OBJECTIVE"
	require.NoError(t, f.engine.Store.SyncResearchGoals(context.Background(), specs))
	changed := f.goal(t)
	require.NotEqual(t, goal.Objective, changed.Objective)
	require.False(t, researchGoalBoundToRun(changed, run))
	require.Equal(t, 0, f.modelCalls(t))
	for _, field := range []string{"id", "generation", "revision", "state", "current_run"} {
		t.Run(field, func(t *testing.T) {
			altered := goal
			switch field {
			case "id":
				altered.ID = "different"
			case "generation":
				altered.Generation++
			case "revision":
				altered.Revision = "different"
			case "state":
				altered.State = "paused"
			case "current_run":
				altered.CurrentRunID = "different"
			}
			require.False(t, researchGoalBoundToRun(altered, run))
		})
	}
}
