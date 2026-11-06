package agentruntime

import (
	"encoding/json"
	"errors"
	"sort"

	"github.com/DituLin/Atrium/internal/agentcore"
	"github.com/DituLin/Atrium/internal/agentresearch"
)

func (c *Config) validateResearchGoals() error {
	if len(c.PublicResearchGoals) > 16 {
		return errors.New("invalid public research configuration")
	}
	monitors := map[string]int{}
	for _, m := range c.PublicMonitors {
		monitors[m.ID] = len(m.Sources)
	}
	seen := map[string]bool{}
	for i, spec := range c.PublicResearchGoals {
		normalized, _, err := agentcore.NormalizeResearchGoalSpec(spec)
		if err != nil || seen[spec.ID] || monitors[spec.MonitorID] < 1 || monitors[spec.MonitorID] > 2 {
			return errors.New("invalid public research configuration")
		}
		seen[spec.ID] = true
		c.PublicResearchGoals[i] = normalized
	}
	sort.Slice(c.PublicResearchGoals, func(i, j int) bool { return c.PublicResearchGoals[i].ID < c.PublicResearchGoals[j].ID })
	return nil
}

func (c Config) researchGoalFingerprint() string {
	data, _ := json.Marshal(c.PublicResearchGoals)
	return digest(publicResearchContextVersion + ":" + agentresearch.VerifierVersion + ":" + c.ModelFingerprint + ":" + string(data))
}
