package agentcore

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/stretchr/testify/require"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestProjectSnapshotRejectsUnboundScope(t *testing.T) {
	s, _, _ := setup(t)
	s.capabilities["project.snapshot"] = Capability{Name: "project.snapshot", Risk: "read", MaxLevel: 1, Available: true}
	_, _, err := s.Enqueue(context.Background(), spec("project.snapshot", "unbound-project"))
	require.Error(t, err)
}
func projectStore(t *testing.T) (*Store, *time.Time, string, ProjectGrant) {
	t.Helper()
	s, now, path := setup(t)
	c := Capability{Name: "project.snapshot", Risk: "read", MaxLevel: 1, Available: true}
	s.capabilities[c.Name] = c
	s.opts.Capabilities = append(s.opts.Capabilities, c)
	ctx := context.Background()
	require.NoError(t, s.SyncProjectScopes(ctx, []ProjectScopeSpec{{ID: "synthetic", Profile: ProjectProfile, SelectionDigest: strings.Repeat("a", 64)}}))
	grants, e := s.ProjectGrants(ctx)
	require.NoError(t, e)
	require.Len(t, grants, 1)
	g, e := s.BindProjectCompanion(ctx, "synthetic", "synthetic-companion-01", grants[0].Generation)
	require.NoError(t, e)
	g, e = s.ApplyProjectGrant(ctx, g.CompanionID, ProjectGrantUpdate{ProjectID: g.ProjectID, SelectionDigest: g.SelectionDigest, ExpectedGeneration: g.Generation, Sequence: 1, State: "active"})
	require.NoError(t, e)
	return s, now, path, g
}
func projectSpec(g ProjectGrant, key string) TaskSpec {
	return TaskSpec{Kind: "project.snapshot", Title: "Synthetic selected-file observation", Priority: 80, SourceKey: key, Input: json.RawMessage(encode(ProjectSnapshotInput{ProjectID: g.ProjectID, GrantGeneration: g.Generation, SelectionDigest: g.SelectionDigest}))}
}
func TestProjectGrantSequenceReplayAndRevoke(t *testing.T) {
	s, now, _, g := projectStore(t)
	ctx := context.Background()
	u := ProjectGrantUpdate{ProjectID: g.ProjectID, SelectionDigest: g.SelectionDigest, ExpectedGeneration: g.Generation, Sequence: 2, State: "paused"}
	paused, e := s.ApplyProjectGrant(ctx, g.CompanionID, u)
	require.NoError(t, e)
	require.Equal(t, g.Generation+1, paused.Generation)
	require.Nil(t, paused.ConnectedUntil)
	*now = now.Add(time.Second)
	replay, e := s.ApplyProjectGrant(ctx, g.CompanionID, u)
	require.NoError(t, e)
	require.Equal(t, paused, replay)
	u.State = "active"
	_, e = s.ApplyProjectGrant(ctx, g.CompanionID, u)
	require.ErrorIs(t, e, ErrConflict)
	u.Sequence = 3
	_, e = s.ApplyProjectGrant(ctx, g.CompanionID, u)
	require.ErrorIs(t, e, ErrConflict)
	u.ExpectedGeneration = paused.Generation
	active, e := s.ApplyProjectGrant(ctx, g.CompanionID, u)
	require.NoError(t, e)
	require.NotNil(t, active.ConnectedUntil)
	revoke := ProjectGrantUpdate{ProjectID: g.ProjectID, SelectionDigest: g.SelectionDigest, ExpectedGeneration: active.Generation, Sequence: 4, State: "revoked"}
	revoked, e := s.ApplyProjectGrant(ctx, g.CompanionID, revoke)
	require.NoError(t, e)
	_, e = s.RenewProjectGrant(ctx, g.CompanionID, g.ProjectID, active.Generation, g.SelectionDigest)
	require.ErrorIs(t, e, ErrConflict)
	require.Equal(t, "revoked", revoked.State)
	require.NoError(t, s.SyncProjectScopes(ctx, []ProjectScopeSpec{{ID: g.ProjectID, Profile: g.Profile, SelectionDigest: g.SelectionDigest}}))
	grants, e := s.ProjectGrants(ctx)
	require.NoError(t, e)
	require.Equal(t, "revoked", grants[0].State)
}
func TestProjectOfflineWaitDoesNotConsumeAttemptsOrBlockOthers(t *testing.T) {
	s, now, _, g := projectStore(t)
	ctx := context.Background()
	project, _, e := s.Enqueue(ctx, projectSpec(g, "project-offline"))
	require.NoError(t, e)
	other, _, e := s.Enqueue(ctx, spec("read", "unrelated"))
	require.NoError(t, e)
	*now = now.Add(31 * time.Second)
	claimed, e := s.Claim(ctx, "w", time.Minute)
	require.NoError(t, e)
	require.NotNil(t, claimed)
	require.Equal(t, other.ID, claimed.ID)
	require.NoError(t, s.Complete(ctx, claimed.ID, claimed.LeaseToken, Result{Summary: "unrelated succeeded"}))
	stored, e := s.Get(ctx, project.ID)
	require.NoError(t, e)
	require.Zero(t, stored.Attempts)
	require.Equal(t, "project_companion_unavailable", stored.ErrorCode)
	_, e = s.RenewProjectGrant(ctx, g.CompanionID, g.ProjectID, g.Generation, g.SelectionDigest)
	require.NoError(t, e)
	claimed, e = s.Claim(ctx, "w", time.Minute)
	require.NoError(t, e)
	require.NotNil(t, claimed)
	require.Equal(t, project.ID, claimed.ID)
	require.Equal(t, 1, claimed.Attempts)
}
func TestProjectRevocationFencesClaimLeaseAndComplete(t *testing.T) {
	s, _, _, g := projectStore(t)
	ctx := context.Background()
	task, _, e := s.Enqueue(ctx, projectSpec(g, "running-project"))
	require.NoError(t, e)
	running, e := s.Claim(ctx, "w", time.Minute)
	require.NoError(t, e)
	require.Equal(t, task.ID, running.ID)
	require.NoError(t, s.ValidateProjectLease(ctx, running.ID, running.RunID, running.LeaseToken))
	require.ErrorIs(t, s.ValidateProjectLease(ctx, running.ID, "different-run", running.LeaseToken), ErrConflict)
	_, e = s.ApplyProjectGrant(ctx, g.CompanionID, ProjectGrantUpdate{ProjectID: g.ProjectID, SelectionDigest: g.SelectionDigest, ExpectedGeneration: g.Generation, Sequence: 2, State: "revoked"})
	require.NoError(t, e)
	require.ErrorIs(t, s.ValidateProjectLease(ctx, running.ID, running.RunID, running.LeaseToken), ErrConflict)
	require.ErrorIs(t, s.Complete(ctx, running.ID, running.LeaseToken, Result{Summary: "late"}), ErrConflict)
	stored, e := s.Get(ctx, task.ID)
	require.NoError(t, e)
	require.NotEqual(t, "succeeded", stored.Status)
	_, _, e = s.Enqueue(ctx, projectSpec(g, "obsolete"))
	require.ErrorIs(t, e, ErrConflict)
}
func TestProjectStartupFreshnessResetAndPersistence(t *testing.T) {
	s, _, path, g := projectStore(t)
	ctx := context.Background()
	task, _, e := s.Enqueue(ctx, projectSpec(g, "restart"))
	require.NoError(t, e)
	require.NoError(t, s.Close())
	s2, e := Open(path, s.opts)
	require.NoError(t, e)
	defer s2.Close()
	require.NoError(t, s2.ResetProjectConnections(ctx))
	grants, e := s2.ProjectGrants(ctx)
	require.NoError(t, e)
	require.Equal(t, g.Generation, grants[0].Generation)
	require.Nil(t, grants[0].ConnectedUntil)
	claimed, e := s2.Claim(ctx, "w", time.Minute)
	require.NoError(t, e)
	require.Nil(t, claimed)
	_, e = s2.RenewProjectGrant(ctx, g.CompanionID, g.ProjectID, g.Generation, g.SelectionDigest)
	require.NoError(t, e)
	claimed, e = s2.Claim(ctx, "w", time.Minute)
	require.NoError(t, e)
	require.Equal(t, task.ID, claimed.ID)
}
func TestProjectSingleRunningAndOfflineAssessment(t *testing.T) {
	s, now, _, g := projectStore(t)
	ctx := context.Background()
	first, _, e := s.Enqueue(ctx, projectSpec(g, "first"))
	require.NoError(t, e)
	second, _, e := s.Enqueue(ctx, projectSpec(g, "second"))
	require.NoError(t, e)
	active, e := s.Claim(ctx, "one", time.Minute)
	require.NoError(t, e)
	require.Equal(t, first.ID, active.ID)
	another, e := s.Claim(ctx, "two", time.Minute)
	require.NoError(t, e)
	require.Nil(t, another, "one native project observation at a time")
	require.NoError(t, s.Complete(ctx, active.ID, active.LeaseToken, Result{Summary: "first observed"}))
	*now = now.Add(31 * time.Second)
	another, e = s.Claim(ctx, "two", time.Minute)
	require.NoError(t, e)
	require.Nil(t, another)
	assessments, e := s.AssessTasks(ctx, []string{second.ID})
	require.NoError(t, e)
	require.Len(t, assessments, 1)
	assessment := assessments[0]
	require.Equal(t, "waiting_companion", assessment.Advance)
	for _, reason := range assessment.Reasons {
		require.NotEqual(t, "manual_retry_required", reason.Code)
	}
}
func TestProjectPairReplacementAndConfigChangeRejectOldFrames(t *testing.T) {
	s, _, _, g := projectStore(t)
	ctx := context.Background()
	oldUpdate := ProjectGrantUpdate{ProjectID: g.ProjectID, SelectionDigest: g.SelectionDigest, ExpectedGeneration: g.Generation - 1, Sequence: 1, State: "active"}
	newPeer, e := s.BindProjectCompanion(ctx, g.ProjectID, "synthetic-companion-02", g.Generation)
	require.NoError(t, e)
	require.Zero(t, newPeer.Sequence)
	require.Equal(t, "needs_selection", newPeer.State)
	_, e = s.ApplyProjectGrant(ctx, g.CompanionID, oldUpdate)
	require.ErrorIs(t, e, ErrConflict)
	_, e = s.RenewProjectGrant(ctx, g.CompanionID, g.ProjectID, g.Generation, g.SelectionDigest)
	require.ErrorIs(t, e, ErrConflict)
	newPeer, e = s.ApplyProjectGrant(ctx, newPeer.CompanionID, ProjectGrantUpdate{ProjectID: newPeer.ProjectID, SelectionDigest: newPeer.SelectionDigest, ExpectedGeneration: newPeer.Generation, Sequence: 1, State: "active"})
	require.NoError(t, e)
	task, _, e := s.Enqueue(ctx, projectSpec(newPeer, "changed-selection"))
	require.NoError(t, e)
	require.NoError(t, s.SyncProjectScopes(ctx, []ProjectScopeSpec{{ID: g.ProjectID, Profile: g.Profile, SelectionDigest: strings.Repeat("b", 64)}}))
	require.NoError(t, s.SyncProjectScopes(ctx, []ProjectScopeSpec{{ID: g.ProjectID, Profile: g.Profile, SelectionDigest: g.SelectionDigest}}))
	_, e = s.ApplyProjectGrant(ctx, newPeer.CompanionID, ProjectGrantUpdate{ProjectID: newPeer.ProjectID, SelectionDigest: newPeer.SelectionDigest, ExpectedGeneration: newPeer.Generation - 1, Sequence: 1, State: "active"})
	require.ErrorIs(t, e, ErrConflict)
	claimed, e := s.Claim(ctx, "w", time.Minute)
	require.NoError(t, e)
	require.Nil(t, claimed)
	saved, e := s.Get(ctx, task.ID)
	require.NoError(t, e)
	require.Equal(t, "cancelled", saved.Status)
	require.Zero(t, saved.Attempts)
	require.ErrorIs(t, s.Retry(ctx, task.ID), ErrConflict)
}
func TestProjectActiveReplayDoesNotRenewAfterStartupReset(t *testing.T) {
	s, _, _, g := projectStore(t)
	ctx := context.Background()
	u := ProjectGrantUpdate{ProjectID: g.ProjectID, SelectionDigest: g.SelectionDigest, ExpectedGeneration: g.Generation - 1, Sequence: 1, State: "active"}
	require.NoError(t, s.ResetProjectConnections(ctx))
	same, e := s.ApplyProjectGrant(ctx, g.CompanionID, u)
	require.NoError(t, e)
	require.Equal(t, g.Generation, same.Generation)
	require.Nil(t, same.ConnectedUntil)
	_, e = s.RenewProjectGrant(ctx, g.CompanionID, g.ProjectID, g.Generation, g.SelectionDigest)
	require.NoError(t, e)
}
func TestProjectCompletionAndRevocationAreSerialized(t *testing.T) {
	for i := 0; i < 12; i++ {
		t.Run(fmt.Sprintf("race_%02d", i), func(t *testing.T) {
			s, _, _, g := projectStore(t)
			ctx := context.Background()
			task, _, e := s.Enqueue(ctx, projectSpec(g, "racing-project"))
			require.NoError(t, e)
			running, e := s.Claim(ctx, "w", time.Minute)
			require.NoError(t, e)
			require.NotNil(t, running)
			var wg sync.WaitGroup
			var completeErr, revokeErr error
			start := make(chan struct{})
			wg.Add(2)
			go func() {
				defer wg.Done()
				<-start
				completeErr = s.Complete(ctx, running.ID, running.LeaseToken, Result{Summary: "observed"})
			}()
			go func() {
				defer wg.Done()
				<-start
				_, revokeErr = s.ApplyProjectGrant(ctx, g.CompanionID, ProjectGrantUpdate{ProjectID: g.ProjectID, SelectionDigest: g.SelectionDigest, ExpectedGeneration: g.Generation, Sequence: 2, State: "revoked"})
			}()
			close(start)
			wg.Wait()
			require.NoError(t, revokeErr)
			saved, e := s.Get(ctx, task.ID)
			require.NoError(t, e)
			if completeErr == nil {
				require.Equal(t, "succeeded", saved.Status)
				var completed, revoked int64
				require.NoError(t, s.db.QueryRow(`SELECT rowid FROM agent_events WHERE json_extract(body,'$.task_id')=? AND json_extract(body,'$.kind')='completed'`, task.ID).Scan(&completed))
				require.NoError(t, s.db.QueryRow(`SELECT MAX(rowid) FROM agent_events WHERE json_extract(body,'$.kind')='project_grant_updated'`).Scan(&revoked))
				require.Less(t, completed, revoked)
			} else {
				require.ErrorIs(t, completeErr, ErrConflict)
				require.NotEqual(t, "succeeded", saved.Status)
			}
		})
	}
}
func TestProjectExpiredLeaseAndResetRejectCompletion(t *testing.T) {
	for _, mode := range []string{"lease", "connection", "reset"} {
		t.Run(mode, func(t *testing.T) {
			s, now, _, g := projectStore(t)
			ctx := context.Background()
			_, _, e := s.Enqueue(ctx, projectSpec(g, mode))
			require.NoError(t, e)
			running, e := s.Claim(ctx, "w", 10*time.Second)
			require.NoError(t, e)
			require.NotNil(t, running)
			switch mode {
			case "lease":
				*now = now.Add(11 * time.Second)
			case "connection":
				require.NoError(t, s.Heartbeat(ctx, running.ID, running.LeaseToken, time.Minute))
				*now = now.Add(31 * time.Second)
			case "reset":
				require.NoError(t, s.ResetProjectConnections(ctx))
			}
			require.ErrorIs(t, s.ValidateProjectLease(ctx, running.ID, running.RunID, running.LeaseToken), ErrConflict)
			require.ErrorIs(t, s.Complete(ctx, running.ID, running.LeaseToken, Result{Summary: "late"}), ErrConflict)
		})
	}
}
func TestProjectMigrationAndStrictInput(t *testing.T) {
	s, _, path := setup(t)
	ctx := context.Background()
	legacy, _, e := s.Enqueue(ctx, spec("read", "project-migration"))
	require.NoError(t, e)
	_, e = s.db.Exec(`DROP TABLE agent_project_grants`)
	require.NoError(t, e)
	require.NoError(t, s.Close())
	s2, e := Open(path, s.opts)
	require.NoError(t, e)
	defer s2.Close()
	grants, e := s2.ProjectGrants(ctx)
	require.NoError(t, e)
	require.Empty(t, grants)
	task, e := s2.Get(ctx, legacy.ID)
	require.NoError(t, e)
	require.Equal(t, legacy, task)
	for _, raw := range []string{`{"project_id":"synthetic","grant_generation":1,"selection_digest":"` + strings.Repeat("a", 64) + `","path":"/private/source"}`, `{"project_id":"synthetic","project_id":"synthetic","grant_generation":1,"selection_digest":"` + strings.Repeat("a", 64) + `"}`, `{"project_id":"synthetic","grant_generation":null,"selection_digest":"` + strings.Repeat("a", 64) + `"}`} {
		_, e := decodeProjectInput([]byte(raw))
		require.ErrorIs(t, e, ErrInvalid)
	}
}
func TestProjectGrantConfigurationCapacityAndFailedUpdateRollback(t *testing.T) {
	s, _, _, g := projectStore(t)
	ctx := context.Background()
	require.ErrorIs(t, s.SyncProjectScopes(ctx, []ProjectScopeSpec{{ID: "one", Profile: g.Profile, SelectionDigest: g.SelectionDigest}, {ID: "two", Profile: g.Profile, SelectionDigest: g.SelectionDigest}}), ErrInvalid)
	_, e := s.db.Exec(`CREATE TRIGGER project_fail_audit BEFORE INSERT ON agent_events WHEN json_extract(NEW.body,'$.kind')='project_grant_updated' BEGIN SELECT RAISE(ABORT,'synthetic rollback'); END`)
	require.NoError(t, e)
	_, e = s.ApplyProjectGrant(ctx, g.CompanionID, ProjectGrantUpdate{ProjectID: g.ProjectID, SelectionDigest: g.SelectionDigest, ExpectedGeneration: g.Generation, Sequence: 2, State: "revoked"})
	require.Error(t, e)
	grants, e := s.ProjectGrants(ctx)
	require.NoError(t, e)
	require.Equal(t, g, grants[0])
}
