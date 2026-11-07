package agentproject

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestSelectionMatchesNativeCanonicalGolden(t *testing.T) {
	s, e := NewSelection([]string{"src/main.go", "README.md"})
	require.NoError(t, e)
	require.Equal(t, "c4ff11d0a7acb9075e28af9102c323b6c50f26cbf109287f2b89fda427942126", s.Digest)
	require.Equal(t, []string{"README.md", "src/main.go"}, s.Paths)
}
func TestSelectionRejectsUnsafeAndAliasedPaths(t *testing.T) {
	for _, paths := range [][]string{nil, {"/etc/passwd"}, {"../x"}, {"a//b"}, {".env"}, {"private_key.txt"}, {"x.pem"}, {"a", "a"}, {"Src/a", "src/b"}, {"a", "a/b"}, {"读.md"}, {"a\\b"}} {
		_, e := NewSelection(paths)
		require.Error(t, e, "%v", paths)
	}
}
func TestStrictDecodeRejectsAmbiguity(t *testing.T) {
	for _, raw := range []string{`{"schema":1,"schema":1}`, `{"Schema":1}`, `{"schema":null}`, `{"schema":1,"extra":1}`, `{"schema":1} {}`, `{"schema":1,"value":{"x":1,"x":2}}`} {
		var v struct {
			Schema int `json:"schema"`
			Value  any `json:"value"`
		}
		require.Error(t, StrictDecode([]byte(raw), &v, 1024), raw)
	}
	var v any
	require.ErrorIs(t, StrictDecode([]byte(strings.Repeat("x", 12)), &v, 10), ErrLimit)
}
func beginFixture(t *testing.T, b *Broker, check func(context.Context) error) (context.CancelFunc, <-chan outcome, Request, Selection) {
	t.Helper()
	s, e := NewSelection([]string{"README.md"})
	require.NoError(t, e)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := make(chan outcome, 1)
	go func() { r, e := b.Do(ctx, Binding{"task", "run", "project", 1}, s, check); done <- outcome{r, e} }()
	var q *Request
	require.Eventually(t, func() bool { q, e = b.Poll(context.Background(), "project", 1, s.Digest); return e == nil && q != nil }, time.Second, time.Millisecond)
	return cancel, done, *q, s
}
func successful(q Request) Response {
	return Response{Schema: 1, InstanceID: q.InstanceID, RequestID: q.RequestID, TaskID: q.TaskID, RunID: q.RunID, ProjectID: q.ProjectID, GrantGeneration: q.GrantGeneration, SelectionDigest: q.SelectionDigest, Profile: Profile, ObservedAt: time.Now().UTC(), CompletedAt: time.Now().UTC(), Outcome: "succeeded", Files: []File{{Path: "README.md", Bytes: 9, SHA256: Hash([]byte("synthetic")), Text: "synthetic"}}, CoverageComplete: true}
}
func TestBrokerBindsExactResponseAndRejectsReplay(t *testing.T) {
	b := NewBroker()
	_, done, q, _ := beginFixture(t, b, func(context.Context) error { return nil })
	r := successful(q)
	bad := r
	bad.RunID = "other"
	require.ErrorIs(t, b.Submit(context.Background(), bad), ErrStale)
	bad = r
	bad.Files = []File{{Path: "README.md", Text: "different", Bytes: 9, SHA256: r.Files[0].SHA256}}
	require.Error(t, b.Submit(context.Background(), bad))
	require.NoError(t, b.Submit(context.Background(), r))
	result := <-done
	require.NoError(t, result.err)
	require.Equal(t, r, result.response)
	require.ErrorIs(t, b.Submit(context.Background(), r), ErrStale)
	require.ErrorIs(t, NewBroker().Submit(context.Background(), r), ErrStale)
}
func TestBrokerCancellationRevocationAndLeaseInvalidation(t *testing.T) {
	for _, which := range []string{"cancel", "revoke", "lease"} {
		t.Run(which, func(t *testing.T) {
			b := NewBroker()
			invalid := false
			cancel, done, q, _ := beginFixture(t, b, func(context.Context) error {
				if invalid {
					return errors.New("expired")
				}
				return nil
			})
			switch which {
			case "cancel":
				cancel()
				require.Error(t, (<-done).err)
			case "revoke":
				b.Invalidate()
				require.ErrorIs(t, (<-done).err, ErrStale)
			case "lease":
				invalid = true
				require.ErrorIs(t, b.Submit(context.Background(), successful(q)), ErrStale)
				require.ErrorIs(t, (<-done).err, ErrStale)
			}
			require.ErrorIs(t, b.Submit(context.Background(), successful(q)), ErrStale)
		})
	}
}
func TestBrokerSingleSlotAndBoundedDeadline(t *testing.T) {
	b := NewBroker()
	cancel, _, q, s := beginFixture(t, b, func(context.Context) error { return nil })
	defer cancel()
	require.LessOrEqual(t, time.Until(q.DeadlineAt), 15*time.Second)
	_, err := b.Do(context.Background(), Binding{"task2", "run2", "project", 1}, s, func(context.Context) error { return nil })
	require.ErrorIs(t, err, ErrBusy)
}
func TestBrokerRejectsCoverageAndBounds(t *testing.T) {
	b := NewBroker()
	_, _, q, _ := beginFixture(t, b, func(context.Context) error { return nil })
	for _, mutate := range []func(*Response){func(r *Response) { r.CoverageComplete = false }, func(r *Response) { r.Files = nil }, func(r *Response) { r.Files = append(r.Files, r.Files[0]) }, func(r *Response) { r.Files[0].Path = "other.md" }, func(r *Response) {
		r.Files[0].Text = strings.Repeat("x", 8193)
		r.Files[0].Bytes = 8193
		r.Files[0].SHA256 = Hash([]byte(r.Files[0].Text))
	}, func(r *Response) { r.CompletedAt = q.DeadlineAt.Add(time.Second) }, func(r *Response) { r.Outcome = "failed"; r.ErrorCode = "host/private/secret" }} {
		r := successful(q)
		mutate(&r)
		require.Error(t, b.Submit(context.Background(), r))
	}
}
func TestBrokerFailureIsBoundedDataNotRawError(t *testing.T) {
	b := NewBroker()
	_, done, q, _ := beginFixture(t, b, func(context.Context) error { return nil })
	r := successful(q)
	r.Outcome = "failed"
	r.ErrorCode = "project_access_unavailable"
	r.Files = []File{}
	r.CoverageComplete = false
	require.NoError(t, b.Submit(context.Background(), r))
	require.Equal(t, r, (<-done).response)
	raw, e := json.Marshal(r)
	require.NoError(t, e)
	decoded, e := DecodeResponse(raw)
	require.NoError(t, e)
	require.Equal(t, r, decoded)
}

func TestBrokerDeadlineDropsSlotWithoutOtherRequests(t *testing.T) {
	b := NewBroker()
	s, e := NewSelection([]string{"README.md"})
	require.NoError(t, e)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	// No readiness race: no caller must poll before this short deadline.
	_, e = b.Do(ctx, Binding{"task", "run", "project", 1}, s, func(context.Context) error { return nil })
	require.ErrorIs(t, e, context.DeadlineExceeded)
	require.ErrorIs(t, b.Submit(context.Background(), Response{InstanceID: b.InstanceID()}), ErrStale)
	current, e := b.Poll(context.Background(), "project", 1, s.Digest)
	require.NoError(t, e)
	require.Nil(t, current)
}

func TestResponseRequiresExplicitFalseCoverageOnFailure(t *testing.T) {
	raw := []byte(`{"schema":1,"outcome":"failed","error_code":"project_access_unavailable","files":[]}`)
	_, err := DecodeResponse(raw)
	require.ErrorIs(t, err, ErrInvalid)
}

func TestBrokerDeadlineRecheckedAfterLeaseCallback(t *testing.T) {
	for _, operation := range []string{"poll", "submit"} {
		t.Run(operation, func(t *testing.T) {
			b := NewBroker()
			expire := false
			_, done, q, s := beginFixture(t, b, func(context.Context) error {
				if expire {
					b.now = func() time.Time { return time.Now().Add(time.Minute) }
				}
				return nil
			})
			expire = true
			if operation == "submit" {
				require.ErrorIs(t, b.Submit(context.Background(), successful(q)), ErrStale)
			} else {
				request, e := b.Poll(context.Background(), "project", 1, s.Digest)
				require.ErrorIs(t, e, ErrStale)
				require.Nil(t, request)
			}
			result := <-done
			require.ErrorIs(t, result.err, ErrStale)
			require.Empty(t, result.response.Files)
		})
	}
}
func TestBrokerScopedInvalidationPreservesNewGeneration(t *testing.T) {
	b := NewBroker()
	_, done, q, s := beginFixture(t, b, func(context.Context) error { return nil })
	b.InvalidateBeforeGeneration("other", 2)
	b.InvalidateBeforeGeneration("project", q.GrantGeneration)
	current, e := b.Poll(context.Background(), "project", 1, s.Digest)
	require.NoError(t, e)
	require.NotNil(t, current)
	b.InvalidateBeforeGeneration("project", q.GrantGeneration+1)
	require.ErrorIs(t, (<-done).err, ErrStale)
}
func TestBrokerRejectsNULTextLikeNativeExporter(t *testing.T) {
	b := NewBroker()
	_, _, q, _ := beginFixture(t, b, func(context.Context) error { return nil })
	r := successful(q)
	r.Files[0].Text = "nul\x00text"
	r.Files[0].Bytes = int64(len(r.Files[0].Text))
	r.Files[0].SHA256 = Hash([]byte(r.Files[0].Text))
	require.ErrorIs(t, b.Submit(context.Background(), r), ErrInvalid)
}

func TestBrokerCallbackCannotAcceptCancelledRequestContext(t *testing.T) {
	b := NewBroker()
	var cancelRequest context.CancelFunc
	cancel, done, q, _ := beginFixture(t, b, func(context.Context) error {
		if cancelRequest != nil {
			cancelRequest()
		}
		return nil
	})
	// Cancel the original Do context inside the otherwise-successful lease check;
	// the independent HTTP submit context remains live.
	cancelRequest = cancel
	require.ErrorIs(t, b.Submit(context.Background(), successful(q)), ErrStale)
	require.Error(t, (<-done).err)
}

func TestNativeUTF8FailureCodeIsSafeAndAccepted(t *testing.T) {
	require.True(t, ValidErrorCode("project_invalid_utf8"))
	b := NewBroker()
	_, done, q, _ := beginFixture(t, b, func(context.Context) error { return nil })
	r := successful(q)
	r.Outcome = "failed"
	r.ErrorCode = "project_invalid_utf8"
	r.Files = []File{}
	r.CoverageComplete = false
	require.NoError(t, b.Submit(context.Background(), r))
	require.Equal(t, "project_invalid_utf8", (<-done).response.ErrorCode)
}

func TestNativeHTMLResponseUsesNonHTMLEncodingBudget(t *testing.T) {
	selection, err := NewSelection([]string{"README.md", "src/main.go"})
	require.NoError(t, err)
	now := time.Now().UTC()
	request := Request{Schema: 1, InstanceID: strings.Repeat("a", 64), RequestID: strings.Repeat("b", 64), TaskID: "task", RunID: "run", ProjectID: "project", GrantGeneration: 1, SelectionDigest: selection.Digest, DeadlineAt: now.Add(time.Second)}
	response := Response{Schema: 1, InstanceID: request.InstanceID, RequestID: request.RequestID, TaskID: request.TaskID, RunID: request.RunID, ProjectID: request.ProjectID, GrantGeneration: 1, SelectionDigest: selection.Digest, Profile: Profile, ObservedAt: now, CompletedAt: now, Outcome: "succeeded", CoverageComplete: true}
	for _, path := range selection.Paths {
		content := strings.Repeat("<>&", 2730) + "<>"
		response.Files = append(response.Files, File{Path: path, Bytes: int64(len(content)), SHA256: Hash([]byte(content)), Text: content})
	}
	escaped, err := json.Marshal(response)
	require.NoError(t, err)
	require.Greater(t, len(escaped), MaxResponseBytes)
	var wire bytes.Buffer
	encoder := json.NewEncoder(&wire)
	encoder.SetEscapeHTML(false)
	require.NoError(t, encoder.Encode(response))
	require.Less(t, wire.Len(), MaxResponseBytes)
	decoded, err := DecodeResponse(wire.Bytes())
	require.NoError(t, err)
	require.NoError(t, validateResponse(decoded, request, selection, now, now))
	// The original HTTP byte limit is strict, even if extra bytes are only legal
	// JSON whitespace. A small canonical representation cannot excuse big input.
	oversized := append(append([]byte{}, wire.Bytes()...), bytes.Repeat([]byte(" "), MaxResponseBytes-wire.Len()+1)...)
	_, err = DecodeResponse(oversized)
	require.ErrorIs(t, err, ErrLimit)
}

func TestNativeUnicodeSeparatorsFitActualUTF8WireBudget(t *testing.T) {
	selection, err := NewSelection([]string{"a.md", "b.md", "c.md", "d.md"})
	require.NoError(t, err)
	now := time.Now().UTC()
	request := Request{Schema: 1, InstanceID: strings.Repeat("a", 64), RequestID: strings.Repeat("b", 64), TaskID: "task", RunID: "run", ProjectID: "project", GrantGeneration: 1, SelectionDigest: selection.Digest, DeadlineAt: now.Add(time.Second)}
	response := Response{Schema: 1, InstanceID: request.InstanceID, RequestID: request.RequestID, TaskID: request.TaskID, RunID: request.RunID, ProjectID: request.ProjectID, GrantGeneration: 1, SelectionDigest: selection.Digest, Profile: Profile, ObservedAt: now, CompletedAt: now, Outcome: "succeeded", CoverageComplete: true}
	for _, path := range selection.Paths {
		content := strings.Repeat("\u2028\u2029", 1365) + "ab"
		response.Files = append(response.Files, File{Path: path, Bytes: int64(len(content)), SHA256: Hash([]byte(content)), Text: content})
	}
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	require.NoError(t, encoder.Encode(response))
	require.Greater(t, encoded.Len(), MaxResponseBytes)
	// Native UTF-8 JSON may emit these separators literally. This fixture has no
	// literal backslash-u sequences, so these replacements preserve its value.
	wire := bytes.ReplaceAll(encoded.Bytes(), []byte(`\u2028`), []byte("\u2028"))
	wire = bytes.ReplaceAll(wire, []byte(`\u2029`), []byte("\u2029"))
	require.Less(t, len(wire), MaxResponseBytes)
	decoded, err := DecodeResponse(wire)
	require.NoError(t, err)
	require.NoError(t, validateResponse(decoded, request, selection, now, now))
	exact := append(append([]byte{}, wire...), bytes.Repeat([]byte(" "), MaxResponseBytes-len(wire))...)
	_, err = DecodeResponse(exact)
	require.NoError(t, err)
	_, err = DecodeResponse(append(exact, ' '))
	require.ErrorIs(t, err, ErrLimit)
	for i := range response.Files {
		content := strings.Repeat("\b", 8192)
		response.Files[i].Text = content
		response.Files[i].SHA256 = Hash([]byte(content))
	}
	require.ErrorIs(t, validateResponse(response, request, selection, now, now), ErrLimit)
}

func TestMinimalJSONUTF8BytesDoesNotDiscountLiteralEscapes(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want int
	}{
		{`"\u2028"`, 5}, {`"\u2029"`, 5}, {`"\\u2028"`, 9},
		{`"\\\u2028"`, 7}, {`"\\\\u2028"`, 11},
		{`"\\\\\u2029"`, 9}, {`"\b"`, 4}, {`"\u0001"`, 8},
	} {
		require.True(t, json.Valid([]byte(tc.raw)))
		require.Equal(t, tc.want, minimalJSONUTF8Bytes([]byte(tc.raw)), tc.raw)
	}
}
