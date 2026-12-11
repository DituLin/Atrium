package config

import (
	"strings"
	"testing"
)

const readingConfigYAML = `
home: {timezone: Asia/Singapore}
iot:
 enabled: true
 home_assistant:
  id: synthetic-home
  url: https://ha.example.invalid
  token_file: ./synthetic-token
  devices:
   - id: bedroom-climate
     name: Bedroom climate
     aliases: [Bed Climate]
     room_id: bedroom
     room_name: Bedroom
     room_aliases: [Sleeping room]
     capabilities:
      - id: temperature
        kind: temperature
        entity_id: sensor.bedroom_temperature
        reading: {metric: air_temperature, label: Bedroom air temperature, room_default: true}
      - id: humidity
        kind: humidity
        entity_id: sensor.bedroom_humidity
        reading: {metric: relative_humidity, room_default: true}
`

func TestIoTReadingsExplicitMetadata(t *testing.T) {
	c, err := Parse([]byte(readingConfigYAML))
	if err != nil {
		t.Fatal(err)
	}
	if err = c.Validate(); err != nil {
		t.Fatal(err)
	}
}
func TestIoTReadingsRejectAmbiguousOrIncompatibleMetadata(t *testing.T) {
	cases := []struct{ name, from, to string }{
		{"unsupported_metric", "metric: air_temperature", "metric: temperature"},
		{"wrong_kind", "metric: air_temperature", "metric: relative_humidity"},
		{"water_not_room_default", "metric: air_temperature", "metric: water_temperature"},
		{"device_not_room_default", "metric: air_temperature", "metric: device_temperature"},
		{"target_not_room_default", "metric: relative_humidity", "metric: target_humidity"},
		{"blank_label", "label: Bedroom air temperature", "label: '   '"},
		{"duplicate_alias", "aliases: [Bed Climate]", "aliases: [Bed Climate, '  bed  climate  ']"},
		{"blank_alias", "aliases: [Bed Climate]", "aliases: ['   ']"},
		{"control_alias", "aliases: [Bed Climate]", "aliases: [\"bad\\nname\"]"},
		{"unknown_metadata", "metric: air_temperature", "metric: air_temperature, source_entity: sensor.secret"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, e := Parse([]byte(strings.Replace(readingConfigYAML, tc.from, tc.to, 1)))
			if e == nil {
				e = c.Validate()
			}
			if e == nil {
				t.Fatal("invalid reading metadata accepted")
			}
		})
	}
}

func TestIoTReadingsDefaultUniquenessAndBounds(t *testing.T) {
	c, err := Parse([]byte(readingConfigYAML))
	if err != nil {
		t.Fatal(err)
	}
	device := c.IoT.HomeAssistant.Devices[0]
	device.ID = "second-meter"
	device.Capabilities = append([]IoTCapability{}, device.Capabilities...)
	for i := range device.Capabilities {
		device.Capabilities[i].EntityID += "_second"
	}
	c.IoT.HomeAssistant.Devices = append(c.IoT.HomeAssistant.Devices, device)
	if err = c.IoT.Validate(); err == nil {
		t.Fatal("multiple ambient defaults accepted")
	}
	for i := range c.IoT.HomeAssistant.Devices[1].Capabilities {
		copy := *c.IoT.HomeAssistant.Devices[1].Capabilities[i].Reading
		copy.RoomDefault = false
		c.IoT.HomeAssistant.Devices[1].Capabilities[i].Reading = &copy
	}
	if err = c.IoT.Validate(); err != nil {
		t.Fatal(err)
	}
	c.IoT.HomeAssistant.Devices[1].Aliases = make([]string, 9)
	if err = c.IoT.Validate(); err == nil {
		t.Fatal("alias limit ignored")
	}
	c.IoT.HomeAssistant.Devices[1].Aliases = []string{strings.Repeat("a", 129)}
	if err = c.IoT.Validate(); err == nil {
		t.Fatal("alias byte limit ignored")
	}
	c.IoT.HomeAssistant.Devices[1].Aliases = []string{string([]byte{0xff})}
	if err = c.IoT.Validate(); err == nil {
		t.Fatal("invalid UTF8 alias accepted")
	}
}
