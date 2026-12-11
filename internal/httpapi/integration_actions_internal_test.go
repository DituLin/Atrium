package httpapi

import (
	"encoding/json"
	"github.com/stretchr/testify/require"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestActionRequestRejectsDuplicateAndNull(t *testing.T) {
	for _, body := range []string{`{"confirm":false,"confirm":true}`, `{"value":40,"value":45,"request_id":"x"}`, `null`, `[]`, `{"confirm":true} {"confirm":false}`} {
		r := httptest.NewRequest("POST", "/", strings.NewReader(body))
		var out struct {
			Confirm   bool            `json:"confirm"`
			Value     json.RawMessage `json:"value"`
			RequestID string          `json:"request_id"`
		}
		require.Error(t, decodeIoTActionJSON(httptest.NewRecorder(), r, &out), body)
	}
}
