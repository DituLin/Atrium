package agentproject

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"sync"
	"time"
)

type slot struct {
	ctx       context.Context
	request   Request
	selection Selection
	started   time.Time
	check     func(context.Context) error
	done      chan outcome
}
type outcome struct {
	response Response
	err      error
}
type Broker struct {
	mu       sync.Mutex
	instance string
	active   *slot
	now      func() time.Time
}

func randomID() string {
	var b [32]byte
	if _, e := rand.Read(b[:]); e != nil {
		panic("secure randomness unavailable")
	}
	return hex.EncodeToString(b[:])
}
func NewBroker() *Broker             { return &Broker{instance: randomID(), now: time.Now} }
func (b *Broker) InstanceID() string { return b.instance }
func (b *Broker) finishLocked(s *slot, result outcome) {
	if b.active == s {
		b.active = nil
		s.done <- result
	}
}
func (b *Broker) expireLocked() {
	if b.active != nil && !b.now().Before(b.active.request.DeadlineAt) {
		b.finishLocked(b.active, outcome{err: ErrStale})
	}
}
func (b *Broker) Invalidate() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.active != nil {
		b.finishLocked(b.active, outcome{err: ErrStale})
	}
}

// InvalidateBeforeGeneration preserves requests created after a durable grant
// update while its HTTP acknowledgement is still being assembled.
func (b *Broker) InvalidateBeforeGeneration(projectID string, generation int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.active != nil && b.active.request.ProjectID == projectID && b.active.request.GrantGeneration < generation {
		b.finishLocked(b.active, outcome{err: ErrStale})
	}
}
func (b *Broker) stillLiveLocked(ctx context.Context, s *slot) bool {
	if ctx.Err() != nil || s.ctx.Err() != nil || !b.now().Before(s.request.DeadlineAt) {
		b.finishLocked(s, outcome{err: ErrStale})
		return false
	}
	return true
}
func (b *Broker) Do(ctx context.Context, binding Binding, selection Selection, check func(context.Context) error) (Response, error) {
	normalized, err := NewSelection(selection.Paths)
	if err != nil || normalized.Digest != selection.Digest || !ValidID(binding.TaskID) || !ValidID(binding.RunID) || !ValidID(binding.ProjectID) || binding.GrantGeneration < 1 || check == nil {
		return Response{}, ErrInvalid
	}
	if err = ctx.Err(); err != nil {
		return Response{}, err
	}
	// Bound callback I/O to the same request lifetime. No lease token is serialized.
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err = check(ctx); err != nil {
		return Response{}, err
	}
	if err = ctx.Err(); err != nil {
		return Response{}, err
	}
	b.mu.Lock()
	b.expireLocked()
	if b.active != nil {
		b.mu.Unlock()
		return Response{}, ErrBusy
	}
	now := b.now()
	deadline, _ := ctx.Deadline()
	s := &slot{ctx: ctx, request: Request{Schema: 1, InstanceID: b.instance, RequestID: randomID(), TaskID: binding.TaskID, RunID: binding.RunID, ProjectID: binding.ProjectID, GrantGeneration: binding.GrantGeneration, Operation: "snapshot", SelectionDigest: selection.Digest, DeadlineAt: deadline}, selection: normalized, started: now, check: check, done: make(chan outcome, 1)}
	b.active = s
	b.mu.Unlock()
	select {
	case result := <-s.done:
		if err := ctx.Err(); err != nil {
			return Response{}, err
		}
		return result.response, result.err
	case <-ctx.Done():
		b.mu.Lock()
		b.finishLocked(s, outcome{err: ctx.Err()})
		b.mu.Unlock()
		return Response{}, ctx.Err()
	}
}
func (b *Broker) Poll(ctx context.Context, projectID string, generation int64, digest string) (*Request, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.expireLocked()
	s := b.active
	if s == nil {
		return nil, nil
	}
	if projectID != s.request.ProjectID || generation != s.request.GrantGeneration || digest != s.request.SelectionDigest {
		return nil, ErrStale
	}
	if err := s.check(ctx); err != nil {
		b.finishLocked(s, outcome{err: ErrStale})
		return nil, ErrStale
	}
	if !b.stillLiveLocked(ctx, s) {
		return nil, ErrStale
	}
	q := s.request
	return &q, nil
}
func (b *Broker) Submit(ctx context.Context, response Response) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.expireLocked()
	s := b.active
	if s == nil {
		return ErrStale
	}
	if err := validateResponse(response, s.request, s.selection, s.started, b.now()); err != nil {
		return err
	}
	if err := s.check(ctx); err != nil {
		b.finishLocked(s, outcome{err: ErrStale})
		return ErrStale
	}
	if !b.stillLiveLocked(ctx, s) {
		return ErrStale
	}
	// Copy response slices: callers cannot mutate the result after acceptance.
	response.Files = append([]File{}, response.Files...)
	b.finishLocked(s, outcome{response: response})
	return nil
}
