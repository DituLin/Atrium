package config

import (
	"errors"
	"github.com/DituLin/Atrium/internal/iot"
	"strings"
)

// HomeAssistantControl enables only explicitly registered actions with a separate write credential.
type HomeAssistantControl struct {
	Enabled   bool        `yaml:"enabled"`
	TokenFile string      `yaml:"token_file"`
	Actions   []IoTAction `yaml:"actions"`
}

// IoTAction binds one fixed control operation to a configured device capability.
type IoTAction struct {
	ID               string `yaml:"id"`
	DeviceID         string `yaml:"device_id"`
	CapabilityID     string `yaml:"capability_id"`
	Kind             string `yaml:"kind"`
	ApprovalRequired *bool  `yaml:"approval_required,omitempty"`
}

// RequiresApproval defaults to human confirmation unless configuration explicitly opts out.
func (a IoTAction) RequiresApproval() bool { return a.ApprovalRequired == nil || *a.ApprovalRequired }

// ValidateControl rejects missing credentials, ambiguous IDs and incompatible action bindings.
func (h HomeAssistant) ValidateControl() error {
	c := h.Control
	if !c.Enabled && c.TokenFile == "" && len(c.Actions) == 0 {
		return nil
	}
	if strings.TrimSpace(c.TokenFile) == "" || c.TokenFile == h.TokenFile || len(c.Actions) == 0 || len(c.Actions) > 64 {
		return errors.New("iot: control requires a separate credential and 1..64 explicit actions")
	}
	seen := map[string]bool{}
	for _, a := range c.Actions {
		if !iotID.MatchString(a.ID) || seen[a.ID] {
			return errors.New("iot: action ID invalid or duplicate")
		}
		seen[a.ID] = true
		found := false
		for _, d := range h.Devices {
			if d.ID != a.DeviceID {
				continue
			}
			for _, cap := range d.Capabilities {
				if cap.ID != a.CapabilityID {
					continue
				}
				domain, _, _ := strings.Cut(cap.EntityID, ".")
				switch a.Kind {
				case "power":
					found = cap.Kind == iot.Power && cap.Attribute == "" && (domain == "switch" || domain == "light" || domain == "humidifier")
				case "target_humidity":
					found = cap.Kind == iot.Humidity && cap.Attribute == "humidity" && domain == "humidifier"
				}
			}
		}
		if !found {
			return errors.New("iot: action must bind a compatible configured capability")
		}
	}
	return nil
}
