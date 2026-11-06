package agentcontext

import (
	"bytes"
	"encoding/json"
	"io"
	"reflect"
	"strings"
	"time"
	"unicode/utf8"
)

type atriumEnvelope struct {
	SchemaVersion string          `json:"schema_version"`
	ObservedAt    time.Time       `json:"observed_at"`
	Availability  string          `json:"availability"`
	Data          json.RawMessage `json:"data"`
	Error         *struct {
		Code        string `json:"code"`
		Message     string `json:"message"`
		OperationID string `json:"operation_id,omitempty"`
	} `json:"error,omitempty"`
}

func decodeAtriumEnvelope(raw []byte) (atriumEnvelope, error) {
	var e atriumEnvelope
	if err := atriumScan(raw); err != nil {
		return e, err
	}
	if err := atriumDecode(raw, &e); err != nil {
		return e, err
	}
	if e.SchemaVersion != "1" || e.ObservedAt.IsZero() || e.Availability == "" {
		return e, ErrInvalidInput
	}
	return e, nil
}
func atriumScan(raw []byte) error {
	if !utf8.Valid(raw) {
		return ErrInvalidInput
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	tokens := 0
	var walk func(int) error
	walk = func(depth int) error {
		if depth > 16 {
			return ErrInvalidInput
		}
		tokens++
		if tokens > 10000 {
			return ErrTooManyItems
		}
		token, err := d.Token()
		if err != nil {
			return ErrInvalidInput
		}
		if str, ok := token.(string); ok {
			if len(str) > MaxTextBytes {
				return ErrItemTooLarge
			}
			if strings.ContainsRune(str, 0) {
				return ErrInvalidInput
			}
		}
		if delim, ok := token.(json.Delim); ok {
			switch delim {
			case '{':
				seen := map[string]bool{}
				for d.More() {
					key, err := d.Token()
					if err != nil {
						return ErrInvalidInput
					}
					k, ok := key.(string)
					if !ok || seen[k] || len(k) > 128 {
						return ErrInvalidInput
					}
					seen[k] = true
					if err := walk(depth + 1); err != nil {
						return err
					}
				}
				if t, e := d.Token(); e != nil || t != json.Delim('}') {
					return ErrInvalidInput
				}
			case '[':
				for d.More() {
					if err := walk(depth + 1); err != nil {
						return err
					}
				}
				if t, e := d.Token(); e != nil || t != json.Delim(']') {
					return ErrInvalidInput
				}
			default:
				return ErrInvalidInput
			}
		}
		return nil
	}
	if err := walk(0); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return ErrInvalidInput
	}
	return nil
}
func atriumDecode(raw []byte, out any) error {
	if !atriumShape(raw, reflect.TypeOf(out).Elem()) {
		return ErrInvalidInput
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(out) != nil {
		return ErrInvalidInput
	}
	return nil
}

// Exact-case known fields and required presence are checked before Go decoding
// can silently fill zero values or accept case-insensitive alternate keys.
func atriumShape(raw []byte, t reflect.Type) bool {
	if t == reflect.TypeOf(json.RawMessage{}) {
		return true
	}
	if t.Kind() == reflect.Pointer {
		if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return true
		}
		return atriumShape(raw, t.Elem())
	}
	if t == reflect.TypeOf(time.Time{}) {
		var v time.Time
		return json.Unmarshal(raw, &v) == nil && !v.IsZero()
	}
	switch t.Kind() {
	case reflect.Struct:
		var obj map[string]json.RawMessage
		if json.Unmarshal(raw, &obj) != nil || obj == nil {
			return false
		}
		fields := map[string]reflect.StructField{}
		var collect func(reflect.Type)
		collect = func(v reflect.Type) {
			for i := 0; i < v.NumField(); i++ {
				f := v.Field(i)
				if f.Anonymous && f.Tag.Get("json") == "" {
					collect(f.Type)
					continue
				}
				name := strings.Split(f.Tag.Get("json"), ",")[0]
				if name != "-" {
					fields[name] = f
				}
			}
		}
		collect(t)
		for k := range obj {
			if _, ok := fields[k]; !ok {
				return false
			}
		}
		for k, f := range fields {
			v, ok := obj[k]
			if !ok {
				if !strings.Contains(f.Tag.Get("json"), ",omitempty") {
					return false
				}
				continue
			}
			if !atriumShape(v, f.Type) {
				return false
			}
		}
	case reflect.Slice:
		if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return true
		}
		var entries []json.RawMessage
		if json.Unmarshal(raw, &entries) != nil {
			return false
		}
		for _, e := range entries {
			if !atriumShape(e, t.Elem()) {
				return false
			}
		}
	case reflect.Map:
		var entries map[string]json.RawMessage
		if json.Unmarshal(raw, &entries) != nil {
			return false
		}
		for _, e := range entries {
			if !atriumShape(e, t.Elem()) {
				return false
			}
		}
	default:
		if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return false
		}
	}
	return true
}
