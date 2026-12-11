package httpapi

import (
	"net/http"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/DituLin/Atrium/internal/auth"
	"github.com/DituLin/Atrium/internal/domain"
)

func (a *API) assistantMembers(w http.ResponseWriter, r *http.Request) {
	p := auth.FromContext(r.Context()).Integration
	if !p.Policy.Allows("feedings.read") && !p.Policy.Allows("archive.member.search") && !p.Policy.Allows("archive.member.evidence") {
		WriteError(w, r, domain.Errorf(domain.CodeForbidden, "member discovery permission denied"))
		return
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	query := strings.TrimSpace(q.Get("query"))
	if err != nil || len(q) > 1 || len(q) == 1 && len(q["query"]) != 1 || len(query) > 128 || !utf8.ValidString(query) || strings.IndexFunc(query, unicode.IsControl) >= 0 {
		WriteError(w, r, domain.Errorf(domain.CodeInvalidRequest, "invalid member query"))
		return
	}
	members, err := a.deps.DB.FamilyRecords().Members(r.Context())
	if err != nil {
		WriteError(w, r, err)
		return
	}
	out := []domain.FamilyMember{}
	for _, member := range members {
		if p.Policy.AllowsMember(member.ID) && (query == "" || strings.EqualFold(member.ID, query) || strings.EqualFold(strings.TrimSpace(member.Name), query)) {
			out = append(out, member)
		}
	}
	integrationReply(a, w, map[string]any{"members": out})
}

func (a *API) assistantArchive(w http.ResponseWriter, r *http.Request, evidence bool) {
	if a.deps.Config == nil || !a.deps.Config.Archives.Enabled || a.deps.Archives == nil {
		WriteError(w, r, domain.ErrNotFound)
		return
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(q["member_id"]) != 1 {
		WriteError(w, r, domain.Errorf(domain.CodeInvalidRequest, "one member_id is required"))
		return
	}
	member := q.Get("member_id")
	id := auth.FromContext(r.Context())
	if !id.Integration.Policy.AllowsMember(member) {
		WriteError(w, r, domain.ErrNotFound)
		return
	}
	q.Del("member_id")
	// These scopes always use the server's canonical member link.
	if q.Has("entity_id") || q.Has("ownership") {
		WriteError(w, r, domain.Errorf(domain.CodeInvalidRequest, "archive subject filters are set by Core"))
		return
	}
	r.URL.RawQuery = q.Encode()
	kind := "search"
	if evidence {
		kind = "evidence"
	}
	filter, err := archiveFilter(r, kind)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	if a.deps.Home != nil {
		filter.Timezone = a.deps.Home.Location().String()
	}
	household, err := a.deps.DB.LocalHousehold(r.Context())
	if err != nil {
		WriteError(w, r, err)
		return
	}
	page, err := a.deps.DB.ArchiveTasks().MemberArchivePage(r.Context(), id.IntegrationActor(), household.ID, member, r.PathValue("id"), filter, a.integrationCursorKey)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	integrationReply(a, w, page)
}
