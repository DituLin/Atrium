package integration

import "time"

// ReadingMetadata is the explicit, permission-filtered reading catalog. A room
// default is a configured semantic choice, never a fallback to another metric.
type ReadingMetadata struct {
	ReadingID   string `json:"reading_id"`
	Room        string `json:"room"`
	Device      string `json:"device"`
	RoomID      string `json:"room_id"`
	DeviceID    string `json:"device_id"`
	Label       string `json:"label"`
	Metric      string `json:"metric"`
	RoomDefault bool   `json:"room_default"`
}

// ReadingList is a permission-filtered catalog, including an empty non-null list.
type ReadingList struct {
	Readings []ReadingMetadata `json:"readings"`
}

// Reading retains independent source, measurement and confirmation clocks. A
// stale value is the last valid observation while its source is disconnected.
type Reading struct {
	ReadingID       string     `json:"reading_id"`
	Label           string     `json:"label"`
	Metric          string     `json:"metric"`
	Availability    string     `json:"availability"`
	Value           any        `json:"value"`
	Unit            string     `json:"unit"`
	SampledAt       *time.Time `json:"sampled_at"`
	SourceUpdatedAt *time.Time `json:"source_updated_at"`
	ConfirmedAt     *time.Time `json:"confirmed_at"`
	ReceivedAt      *time.Time `json:"received_at"`
	Reason          string     `json:"reason,omitempty"`
}
