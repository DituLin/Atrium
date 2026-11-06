package agentruntime

import (
	"testing"

	"github.com/DituLin/Atrium/internal/agentcore"
	"github.com/DituLin/Atrium/internal/agentresearch"
	"github.com/stretchr/testify/require"
)

func TestResearchConfigurationBoundsAndPolicyScope(t *testing.T) {
	f := newMonitorFixture(t)
	cfg := f.engine.Tools.Config
	spec := agentcore.ResearchGoalSpec{ID: "brief", Title: "Public brief", MonitorID: "ecosystem", Objective: "Compare public package fields", Profile: agentresearch.Profile, Priority: 50}
	cfg.PublicResearchGoals = []agentcore.ResearchGoalSpec{spec}
	require.NoError(t, cfg.validateResearchGoals())
	before := cfg.researchGoalFingerprint()
	cfg.PublicResearchGoals[0].Objective = "Changed public objective"
	require.NotEqual(t, before, cfg.researchGoalFingerprint())
	cfg.PublicResearchGoals = []agentcore.ResearchGoalSpec{spec, spec}
	require.Error(t, cfg.validateResearchGoals())
	spec.MonitorID = "not-configured"
	cfg.PublicResearchGoals = []agentcore.ResearchGoalSpec{spec}
	require.Error(t, cfg.validateResearchGoals())
	spec.MonitorID = "ecosystem"
	cfg.PublicResearchGoals = []agentcore.ResearchGoalSpec{spec}
	cfg.PublicMonitors[0].Sources = append(cfg.PublicMonitors[0].Sources, agentcore.PublicMonitorSource{ID: "third", URL: "https://example.org/c"})
	require.Error(t, cfg.validateResearchGoals())
	require.Equal(t, agentcore.ResearchVerifier, agentresearch.VerifierVersion)
	require.Equal(t, agentcore.ResearchProfile, agentresearch.Profile)
}
