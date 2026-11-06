package agentruntime

import (
	"context"
	"errors"
	"github.com/DituLin/Atrium/internal/agentcontext"
	"github.com/DituLin/Atrium/internal/agentcore"
	"time"
)

// Fixed freshness bound is independent of polling frequency; a slow/failed poll
// must not turn old observations into indefinitely valid execution context.
const atriumContextMaxAge = 10 * time.Minute

var atriumContextSources = []string{"atrium:home.core", "atrium:home.photos", "atrium:home.nas", "atrium:home.screens", "atrium:family.members", "atrium:archives.search"}

func (e *Engine) observeAtrium(ctx context.Context, input agentcontext.AtriumInput) error {
	now := time.Now().UTC()
	if e.Now != nil {
		now = e.Now()
	}
	p, err := agentcontext.MapAtrium(input, agentcontext.AtriumOptions{Now: now, MaxAge: atriumContextMaxAge, MaxFutureSkew: 30 * time.Second, BasePriority: 30})
	if err != nil {
		return e.suspendAtrium(ctx, err)
	}
	var errs []error
	for _, source := range p.Sources {
		metadata := agentcore.ContextSourceMetadata{Tool: source.Tool, Availability: source.Availability, Reason: source.Reason, ReceivedAt: now, CoverageComplete: source.Coverage.Complete, HasMore: source.Coverage.HasMore, CoverageReason: source.Coverage.Reason, IndexStatus: source.Coverage.IndexStatus, SourceGeneration: source.Generation}
		if source.ObservedAt != nil {
			metadata.ObservedAt = *source.ObservedAt
		}
		if source.ReceivedAt != nil {
			metadata.ReceivedAt = *source.ReceivedAt
		}
		if source.FreshUntil != nil {
			metadata.FreshUntil = *source.FreshUntil
		}
		for _, stamp := range source.Timestamps {
			metadata.Timestamps = append(metadata.Timestamps, agentcore.ContextSourceTimestamp{Pointer: stamp.Pointer, EntityID: stamp.EntityID, At: stamp.At})
		}
		observations := make([]agentcore.ContextObservation, 0, len(source.Facts))
		for _, fact := range source.Facts {
			evidence := make([]agentcore.ContextEvidence, 0, len(fact.Evidence))
			for _, v := range fact.Evidence {
				evidence = append(evidence, agentcore.ContextEvidence{Type: "json", Tool: v.Tool, Pointer: v.Pointer, Value: v.Value})
			}
			observations = append(observations, agentcore.ContextObservation{Key: fact.Key, Kind: fact.Kind, Text: fact.Text, State: fact.State, Evidence: evidence, Priority: fact.Priority, Reasons: fact.Reasons})
		}
		if _, err = e.Store.ObserveStructuredContext(ctx, source.SourceKey, source.SemanticRevision, observations, metadata); err != nil {
			errs = append(errs, errors.Join(errPerceptionBarrier, e.suspendSource(ctx, source.SourceKey, err)))
		}
	}
	// Facts do not imply a personal goal or authorization. This projection does
	// not create model plans from archive excerpts, review flags, or member names.
	return errors.Join(errs...)
}
func (e *Engine) suspendAtrium(ctx context.Context, cause error) error {
	var errs []error
	for _, source := range atriumContextSources {
		errs = append(errs, e.suspendSource(ctx, source, cause))
	}
	return errors.Join(errs...)
}
