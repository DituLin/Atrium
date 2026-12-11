package config

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/DituLin/Atrium/internal/iot"
)

// IoTReading explicitly exposes one capability as a semantically named reading.
// No metric or room-default status is inferred from a provider entity or device.
type IoTReading struct {
	Metric      string `yaml:"metric"`
	Label       string `yaml:"label,omitempty"`
	RoomDefault bool   `yaml:"room_default,omitempty"`
}

// NormalizeReadingSelector permits registered labels/aliases with case and
// whitespace differences. It intentionally does not perform fuzzy matching.
func NormalizeReadingSelector(value string) string {
	return strings.ToLower(strings.Join(strings.Fields(value), " "))
}

// ReadingMetricKind maps exact public semantics to a normalized capability kind.
func ReadingMetricKind(metric string) (iot.Kind, bool) {
	switch metric {
	case "air_temperature", "device_temperature", "water_temperature", "target_temperature":
		return iot.Temperature, true
	case "relative_humidity", "target_humidity":
		return iot.Humidity, true
	case "power":
		return iot.Power, true
	case "operating_state":
		return iot.OperatingState, true
	case "battery":
		return iot.Battery, true
	case "filter_life":
		return iot.FilterLife, true
	default:
		return "", false
	}
}

func validReadingText(value string) bool {
	if !utf8.ValidString(value) || len(value) > 128 || strings.TrimSpace(value) == "" {
		return false
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}
func validateReadingAliases(values []string) bool {
	if len(values) > 8 {
		return false
	}
	seen := map[string]bool{}
	for _, value := range values {
		key := NormalizeReadingSelector(value)
		if !validReadingText(value) || seen[key] {
			return false
		}
		seen[key] = true
	}
	return true
}

// ValidateReadings checks explicit measurement semantics, defaults and selector bounds.
func (h HomeAssistant) ValidateReadings() error {
	var errs []error
	defaults := map[string]bool{}
	count := 0
	for i, d := range h.Devices {
		if !validateReadingAliases(d.Aliases) || !validateReadingAliases(d.RoomAliases) {
			errs = append(errs, fmt.Errorf("iot: home_assistant.devices[%d] reading aliases are invalid", i))
		}
		for j, c := range d.Capabilities {
			if c.Reading == nil {
				continue
			}
			count++
			p := fmt.Sprintf("iot: home_assistant.devices[%d].capabilities[%d].reading", i, j)
			kind, ok := ReadingMetricKind(c.Reading.Metric)
			if !ok || kind != c.Kind {
				errs = append(errs, errors.New(p+" metric is unsupported or incompatible"))
			}
			if c.Reading.Label != "" && !validReadingText(c.Reading.Label) {
				errs = append(errs, errors.New(p+" label is invalid"))
			}
			if !validReadingText(d.Name) || !validReadingText(d.RoomName) || (c.Name != "" && !validReadingText(c.Name)) {
				errs = append(errs, errors.New(p+" public names are invalid"))
			}
			if c.Reading.RoomDefault {
				if c.Reading.Metric != "air_temperature" && c.Reading.Metric != "relative_humidity" {
					errs = append(errs, errors.New(p+" room_default requires an ambient measurement"))
				}
				key := d.RoomID + "\x00" + c.Reading.Metric
				if defaults[key] {
					errs = append(errs, errors.New(p+" room_default conflicts with another reading"))
				}
				defaults[key] = true
			}
		}
	}
	if count > 256 {
		errs = append(errs, errors.New("iot: readings exceed 256 entries"))
	}
	return errors.Join(errs...)
}
