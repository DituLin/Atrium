package agentcontext

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/DituLin/Atrium/internal/integration"
)

func atriumFields(raw []byte) map[string]json.RawMessage {
	var v map[string]json.RawMessage
	_ = json.Unmarshal(raw, &v)
	return v
}
func mapAtriumHome(raw []byte, s []AtriumSourceProjection, opts AtriumOptions) error {
	var home integration.Home
	if atriumDecode(raw, &home) != nil || home.Capabilities == nil || !atriumNonempty(home.Core) {
		return ErrInvalidInput
	}
	if !atriumNonempty(home.Timezone) || len(home.Timezone) > 128 {
		return ErrInvalidInput
	}
	if t, e := time.Parse("2006-01-02", home.Day); e != nil || t.Format("2006-01-02") != home.Day {
		return ErrInvalidInput
	}
	fields := atriumFields(raw)
	for _, field := range []string{"core", "timezone", "day", "capabilities"} {
		e := AtriumEvidence{Tool: s[0].Tool, Pointer: "/data/" + field, Value: fields[field]}
		if err := atriumFact(&s[0], field, "Atrium reports "+field+": "+string(fields[field]), []AtriumEvidence{e}, opts); err != nil {
			return err
		}
	}
	for index, field := range []string{"photos", "nas", "screens"} {
		v, ok := fields[field]
		if !ok || string(v) == "null" {
			s[index+1].Availability = "unavailable"
			s[index+1].Reason = "section_not_provided"
			if ok {
				s[index+1].Reason = "section_null"
			}
			s[index+1].Coverage.Complete = false
		}
	}
	if home.Photos != nil {
		p := home.Photos
		if p.Ready < 0 || p.PendingPreview < 0 || p.Unsupported < 0 || p.UnknownCaptured < 0 || p.Baseline < 0 || p.CapturedToday < 0 || p.NewToday < 0 {
			return ErrInvalidInput
		}
		if err := atriumFact(&s[1], "counts", "Authorized photo counts: "+atriumLiteral(p), []AtriumEvidence{{Tool: s[1].Tool, Pointer: "/data/photos", Value: fields["photos"]}}, opts); err != nil {
			return err
		}
	}
	if home.NAS != nil {
		seen := map[string]bool{}
		if *home.NAS == nil {
			return ErrInvalidInput
		}
		for i, n := range *home.NAS {
			if !atriumValidID(n.ID) || seen[n.ID] || !atriumNonempty(n.Health) || n.ReadyPhotos < 0 {
				return ErrInvalidInput
			}
			seen[n.ID] = true
			base := "/data/nas/" + strconv.Itoa(i)
			evidence := []AtriumEvidence{atriumEvidence(s[2].Tool, base+"/id", n.ID), atriumEvidence(s[2].Tool, base+"/health", n.Health), atriumEvidence(s[2].Tool, base+"/ready_photos", n.ReadyPhotos)}
			if err := atriumFact(&s[2], n.ID, "NAS "+atriumLiteral(n.ID)+" reports health "+atriumLiteral(n.Health)+" and ready_photos "+strconv.FormatInt(n.ReadyPhotos, 10), evidence, opts); err != nil {
				return err
			}
			s[2].Timestamps = append(s[2].Timestamps, AtriumTimestamp{base + "/last_check_at", n.ID, n.LastCheckAt}, AtriumTimestamp{base + "/last_success_at", n.ID, n.LastSuccessAt}, AtriumTimestamp{base + "/last_scan_at", n.ID, n.LastScanAt})
		}
	}
	if home.Screens != nil {
		seen := map[string]bool{}
		if *home.Screens == nil {
			return ErrInvalidInput
		}
		for i, n := range *home.Screens {
			if !atriumValidID(n.ID) || seen[n.ID] || n.AppliedSequence < 0 {
				return ErrInvalidInput
			}
			seen[n.ID] = true
			base := "/data/screens/" + strconv.Itoa(i)
			screenRaw, _ := json.Marshal(n)
			fields := atriumFields(screenRaw)
			evidence := []AtriumEvidence{}
			values := map[string]json.RawMessage{}
			for _, field := range []string{"id", "name", "registered", "online", "current_route", "applied_sequence"} {
				evidence = append(evidence, AtriumEvidence{Tool: s[3].Tool, Pointer: base + "/" + field, Value: fields[field]})
				values[field] = fields[field]
			}
			if err := atriumFact(&s[3], n.ID, "Screen application session (not panel power): "+atriumLiteral(values), evidence, opts); err != nil {
				return err
			}
			s[3].Timestamps = append(s[3].Timestamps, AtriumTimestamp{base + "/last_seen_at", n.ID, n.LastSeenAt})
		}
	}
	return nil
}
func mapAtriumMembers(raw []byte, s *AtriumSourceProjection, opts AtriumOptions) error {
	var members integration.FamilyMembers
	if atriumDecode(raw, &members) != nil || members.Members == nil {
		return ErrInvalidInput
	}
	seen := map[string]bool{}
	for i, m := range members.Members {
		if !atriumValidID(m.ID) || seen[m.ID] || !atriumNonempty(m.Name) {
			return ErrInvalidInput
		}
		seen[m.ID] = true
		evidence := []AtriumEvidence{atriumEvidence(s.Tool, "/data/members/"+strconv.Itoa(i)+"/name", m.Name)}
		if err := atriumFact(s, m.ID, "Family record owner "+atriumLiteral(m.ID)+" has display name "+atriumLiteral(m.Name)+".", evidence, opts); err != nil {
			return err
		}
	}
	return nil
}
func mapAtriumArchives(raw []byte, s *AtriumSourceProjection, opts AtriumOptions) error {
	var data integration.ArchiveSearch
	if atriumDecode(raw, &data) != nil || data.SchemaVersion != "archive-query/1" || data.Items == nil || !atriumNonempty(data.IndexStatus) {
		return ErrInvalidInput
	}
	if len(data.Coverage.Reason) > 512 || len(data.IndexStatus) > 256 || len(data.Generation) > 256 {
		return ErrItemTooLarge
	}
	if (data.Coverage.Reason != "" && !atriumNonempty(data.Coverage.Reason)) || (data.Generation != "" && !atriumNonempty(data.Generation)) {
		return ErrInvalidInput
	}
	s.NextCursor = data.NextCursor
	s.QueryRef = data.QueryRef
	s.Generation = data.Generation
	s.Coverage = AtriumCoverage{Complete: data.Coverage.Complete && data.NextCursor == "", HasMore: data.NextCursor != "", IndexStatus: data.IndexStatus, Reason: data.Coverage.Reason}
	rawFields := atriumFields(raw)
	var rawItems []json.RawMessage
	_ = json.Unmarshal(rawFields["items"], &rawItems)
	seen := map[string]bool{}
	for i, item := range data.Items {
		if !atriumValidID(item.DocumentID) || seen[item.DocumentID] || item.DocumentRevision < 0 {
			return ErrInvalidInput
		}
		seen[item.DocumentID] = true
		fields := atriumFields(rawItems[i])
		base := "/data/items/" + strconv.Itoa(i)
		values := map[string]json.RawMessage{}
		evidence := []AtriumEvidence{}
		for _, field := range []string{"document_id", "publication_id", "document_revision", "domain", "document_type", "ownership", "parse_status", "entity_ids", "dates", "metadata_only", "truncated", "review_required", "task_status"} {
			value, ok := fields[field]
			if !ok {
				continue
			}
			values[field] = value
			evidence = append(evidence, AtriumEvidence{Tool: s.Tool, Pointer: base + "/" + field, Value: value, DocumentID: item.DocumentID})
		}
		if err := atriumFact(s, item.DocumentID+":metadata", "Archive document metadata (not a personal task): "+atriumLiteral(values), evidence, opts); err != nil {
			return err
		}
		var rawEvidence []json.RawMessage
		_ = json.Unmarshal(fields["evidence"], &rawEvidence)
		if len(item.Evidence) > MaxEvidence {
			return ErrTooManyEvidence
		}
		type citationGroup struct {
			evidence []AtriumEvidence
			text     []string
			seen     map[string]bool
		}
		groups := map[string]*citationGroup{}
		for j, e := range item.Evidence {
			if !atriumValidID(e.DocumentID) || e.Start < 0 || e.End < e.Start || e.PublicationRevision < 0 || e.ObservationRevision < 0 {
				return ErrInvalidInput
			}
			// Use durable provenance, not array index, to identify a statement. Content
			// changes update the same observation when an observation/assertion ID exists.
			identity := item.DocumentID + ":evidence:" + atriumHash([]any{e.DocumentID, e.ObservationID, e.AssertionID, e.SourceExtractionID, e.SegmentID, e.FieldName, e.ComponentID, e.AlternativeID, e.Start, e.End})
			if e.ObservationID != "" {
				identity = item.DocumentID + ":observation:" + e.ObservationID
			} else if e.AssertionID != "" {
				identity = item.DocumentID + ":assertion:" + e.AssertionID
			}
			locator, _ := json.Marshal(e.Locator)
			confirmed := e.Confirmed
			proof := AtriumEvidence{Tool: s.Tool, Pointer: base + "/evidence/" + strconv.Itoa(j), Value: rawEvidence[j], DocumentID: e.DocumentID, PublicationID: e.PublicationID, PublicationRevision: e.PublicationRevision, ObservationID: e.ObservationID, ObservationRevision: e.ObservationRevision, SegmentID: e.SegmentID, Locator: locator, Confirmed: &confirmed, SourceKind: e.SourceKind, AssertionID: e.AssertionID, SourceExtractionID: e.SourceExtractionID}
			// Report the source's assertion category literally; never convert an excerpt
			// into a medical/financial conclusion, task, deadline, relationship or grant.
			text := fmt.Sprintf("Archive %s segment %s reports source_kind=%s confirmed=%t field=%s excerpt=%s asserted_value=%s.", atriumLiteral(e.DocumentID), atriumLiteral(e.SegmentID), atriumLiteral(e.SourceKind), e.Confirmed, atriumLiteral(e.FieldName), atriumLiteral(e.Excerpt), atriumLiteral(e.AssertedValue))
			group := groups[identity]
			if group == nil {
				group = &citationGroup{seen: map[string]bool{}}
				groups[identity] = group
			}
			fingerprint := atriumHash(json.RawMessage(atriumCanonical(proof.Value)))
			if !group.seen[fingerprint] {
				group.seen[fingerprint] = true
				group.evidence = append(group.evidence, proof)
				group.text = append(group.text, text)
			}
		}
		identities := make([]string, 0, len(groups))
		for identity := range groups {
			identities = append(identities, identity)
		}
		sort.Strings(identities)
		for _, identity := range identities {
			group := groups[identity]
			sort.Strings(group.text)
			sort.Slice(group.evidence, func(i, j int) bool {
				return string(atriumCanonical(group.evidence[i].Value)) < string(atriumCanonical(group.evidence[j].Value))
			})
			if err := atriumFact(s, identity, strings.Join(group.text, "\n"), group.evidence, opts); err != nil {
				return err
			}
		}
		if item.MetadataOnly || item.Truncated || item.ReviewRequired || item.ParseStatus != "parsed" || item.Ownership == "waiting" {
			s.Coverage.Complete = false
			if s.Coverage.Reason == "" {
				s.Coverage.Reason = "partial_or_pending"
			}
		}
	}
	if !s.Coverage.Complete {
		s.Availability = "partial"
		s.Reason = "incomplete_authorized_view"
	}
	return nil
}
