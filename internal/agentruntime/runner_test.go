package agentruntime

import (
	"github.com/stretchr/testify/require"
	"strings"
	"testing"
)

func TestRunnerConfigurationRequiresExplicitCompleteProfile(t *testing.T) {
	c := Config{DataDir: t.TempDir(), RunnerRoot: "/private/runner"}
	require.Error(t, c.Validate())
	c = Config{DataDir: t.TempDir(), DevelopmentSources: map[string]DevelopmentSource{"repo": {Path: "/private/repo", Commit: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Files: []string{"add.go"}, TestProfile: "custom-shell"}}}
	require.Error(t, c.Validate())
}

func TestRunnerReportDoesNotTurnTestFailureIntoPassingEvidence(t *testing.T) {
	r := runnerResponse{Schema: 1, JobID: "atrium-test", RequestSHA256: "request", CleanupConfirmed: true, Outcome: "completed", Baseline: &runnerPhase{ExitCode: 1}, Candidate: &runnerPhase{ExitCode: 1}}
	require.Equal(t, "command_failed", runnerVerification(r))
	r.Candidate.ExitCode = 0
	require.Equal(t, "command_passed", runnerVerification(r))
	r.CleanupConfirmed = false
	require.Equal(t, "unverified", runnerVerification(r))
	r.CleanupConfirmed = true
	r.Candidate.Termination = "timeout"
	require.Equal(t, "unverified", runnerVerification(r))
}

func TestRunnerResponseRequiresExplicitExecutionEvidence(t *testing.T) {
	phase := `{"exit_code":0,"oom_killed":false,"output_b64":"","output_sha256":"x","output_bytes":0,"termination":""}`
	raw := `{"schema":1,"job_id":"j","request_sha256":"r","cleanup_confirmed":true,"outcome":"completed","baseline":` + phase + `,"candidate":` + phase + `}`
	require.True(t, validRunnerResponseJSON([]byte(raw)))
	for _, bad := range []string{strings.Replace(raw, `"exit_code":0,`, "", 1), strings.Replace(raw, `"exit_code":0`, `"exit_code":null`, 1), strings.Replace(raw, `"exit_code":0`, `"exit_code":1,"exit_code":0`, 1), strings.Replace(raw, `"cleanup_confirmed":true`, `"cleanup_confirmed":null`, 1)} {
		require.False(t, validRunnerResponseJSON([]byte(bad)))
	}
}
