package store

import (
	"encoding/json"
	"testing"

	"github.com/DituLin/Atrium/internal/archive"
)

func TestMemberArchiveObservationScope(t *testing.T) {
	one := []string{"child-a"}
	local := ArchiveCurrentObservation{SourceDocumentID: "document-a"}
	for _, test := range []struct {
		name, doc string
		owner     []string
		assertion *ArchiveAssertionProvenance
		allowed   bool
	}{
		{"local confirmed fact", "document-a", one, nil, true},
		{"cross-document fact", "document-b", one, nil, false},
		{"unattributed fact", "document-a", nil, nil, false},
		{"multi-person fact", "document-a", []string{"child-a", "child-b"}, nil, false},
		{"cross-document assertion", "document-a", one, &ArchiveAssertionProvenance{DocumentID: "document-b"}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			o := local
			o.SourceDocumentID = test.doc
			if got := memberArchiveObservationAllowed(o, "document-a", "child-a", test.owner, test.assertion, nil); got != test.allowed {
				t.Errorf("observation permission = %v, want %v", got, test.allowed)
			}
		})
	}
	// A scoped match with a valid local observation is distinct from matching
	// the same term found only in the unscoped search projection.
	item := archive.SearchItem{Ownership: "confirmed", EntityIDs: []string{"child-a"}}
	if !searchMatches(item, "local evidence", archive.SearchFilter{Query: "evidence"}) || searchMatches(item, "local evidence", archive.SearchFilter{Query: "external"}) {
		t.Fatal("literal scoped content match changed")
	}
	if _, err := json.Marshal(item); err != nil {
		t.Fatal(err)
	}
}
