package config

import (
	"github.com/DituLin/Atrium/internal/iot"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestIoTControlRequiresTypedSeparateExplicitScope(t *testing.T) {
	h := HomeAssistant{TokenFile: "/synthetic/read", Control: HomeAssistantControl{Enabled: true, TokenFile: "/synthetic/write", Actions: []IoTAction{{ID: "target", DeviceID: "humidifier", CapabilityID: "target", Kind: "target_humidity"}}}, Devices: []IoTDevice{{ID: "humidifier", Capabilities: []IoTCapability{{ID: "target", Kind: iot.Humidity, EntityID: "humidifier.synthetic", Attribute: "humidity"}}}}}
	require.NoError(t, h.ValidateControl())
	require.True(t, h.Control.Actions[0].RequiresApproval())
	no := false
	h.Control.Actions[0].ApprovalRequired = &no
	require.False(t, h.Control.Actions[0].RequiresApproval())
	for _, mutation := range []func(*HomeAssistant){func(h *HomeAssistant) { h.Control.TokenFile = h.TokenFile }, func(h *HomeAssistant) { h.Control.Actions[0].CapabilityID = "not-registered" }, func(h *HomeAssistant) { h.Control.Actions[0].Kind = "arbitrary-service" }, func(h *HomeAssistant) { h.Devices[0].Capabilities[0].Attribute = "current_humidity" }, func(h *HomeAssistant) { h.Devices[0].Capabilities[0].EntityID = "lock.door" }} {
		x := h
		x.Control.Actions = append([]IoTAction(nil), h.Control.Actions...)
		x.Devices = append([]IoTDevice(nil), h.Devices...)
		x.Devices[0].Capabilities = append([]IoTCapability(nil), h.Devices[0].Capabilities...)
		mutation(&x)
		require.Error(t, x.ValidateControl())
	}
}
