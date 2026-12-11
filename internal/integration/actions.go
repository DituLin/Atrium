package integration

import (
	"encoding/json"
	"time"
)

// Action describes an explicitly configured control without provider entity IDs or credentials.
type Action struct {
	Device           string `json:"device"`
	Room             string `json:"room"`
	RoomID           string `json:"room_id"`
	Label            string `json:"label"`
	ID               string `json:"id"`
	DeviceID         string `json:"device_id"`
	Kind             string `json:"kind"`
	ApprovalRequired bool   `json:"approval_required"`
	ValueType        string `json:"value_type"`
	Min              *int   `json:"min,omitempty"`
	Max              *int   `json:"max,omitempty"`
}

// ActionList is the permission-filtered control catalog.
type ActionList struct {
	Items []Action `json:"items"`
}

// ActionOperation records consent and delivery independently of physical effects.
// An unknown status means dispatch may have happened and never authorizes retry.
type ActionOperation struct {
	Device        string          `json:"device"`
	Room          string          `json:"room"`
	RoomID        string          `json:"room_id"`
	Label         string          `json:"label"`
	ID            string          `json:"id"`
	RequestID     string          `json:"request_id"`
	ActionID      string          `json:"action_id"`
	DeviceID      string          `json:"device_id"`
	Kind          string          `json:"kind"`
	Value         json.RawMessage `json:"value"`
	Status        string          `json:"status"`
	ErrorCode     string          `json:"error_code,omitempty"`
	CreatedAt     time.Time       `json:"created_at"`
	ExpiresAt     time.Time       `json:"expires_at"`
	ApprovedAt    *time.Time      `json:"approved_at,omitempty"`
	CompletedAt   *time.Time      `json:"completed_at,omitempty"`
	ObservedValue json.RawMessage `json:"observed_value,omitempty"`
	Verification  string          `json:"verification,omitempty"`
}

// ActionResult carries bounded provider target readback, not proof of a physical effect.
type ActionResult struct {
	Status        string
	ErrorCode     string
	ObservedValue json.RawMessage
	Verification  string
}
