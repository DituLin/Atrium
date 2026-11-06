package agentresearch

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func source(id, body string) Source {
	h := sha256.Sum256([]byte(body))
	return Source{ID: id, RequestedURL: "https://example.com/" + id + ".json", FinalURL: "https://example.com/" + id + ".json", SHA256: hex.EncodeToString(h[:]), Content: []byte(body)}
}
func binding() Binding { return Binding{GoalID: "packages", RunID: "run-synthetic", Round: 0} }
func reportFor(s Source) Report {
	return Report{Schema: 1, GoalID: "packages", RunID: "run-synthetic", Facts: []Fact{{s.ID, s.SHA256, "/name", "demo"}, {s.ID, s.SHA256, "/version", "1.0.0-rc1"}}, UnknownFields: []UnknownField{{s.ID, "/license", "missing"}, {s.ID, "/engines/node", "not_string"}}, Interpretations: []Remark{}, Recommendations: []Remark{{"Consider testing this prerelease.", []Citation{{s.ID, "/version"}}, "unverified"}}}
}
func jsonBytes(t *testing.T, v any) []byte {
	t.Helper()
	b, e := json.Marshal(v)
	if e != nil {
		t.Fatal(e)
	}
	return b
}
func TestSourcesExactBytesBoundsAndIndependentCopy(t *testing.T) {
	a := source("alpha", `{"name":"demo","version":"1.0.0-rc1","engines":{"node":22},"custom":null}`)
	b := source("beta", `{"name":"other","version":"2","license":"MIT"}`)
	normalized, e := NormalizeSources([]Source{b, a})
	if e != nil {
		t.Fatal(e)
	}
	if normalized[0].ID != "alpha" {
		t.Fatal("not canonical")
	}
	normalized[0].Content[0] = 'x'
	if a.Content[0] != '{' {
		t.Fatal("borrowed source bytes")
	}
	for _, tc := range []struct {
		name string
		s    []Source
	}{
		{"missing required", []Source{source("alpha", `{"name":"demo"}`)}},
		{"nonstring required", []Source{source("alpha", `{"name":"demo","version":3}`)}},
		{"duplicate source JSON", []Source{source("alpha", `{"name":"demo","name":"fake","version":"1"}`)}},
		{"nonobject", []Source{source("alpha", `[]`)}},
		{"invalid unicode escape", []Source{source("alpha", `{"name":"\ud800","version":"1"}`)}},
		{"trailing data", []Source{source("alpha", `{"name":"demo","version":"1"}{}`)}},
		{"duplicate ID", []Source{a, a}}, {"too many", []Source{a, b, source("gamma", `{}`)}},
		{"combined bytes", []Source{source("alpha", `{"name":"demo","version":"1","extra":"`+strings.Repeat("x", 9000)+`"}`), source("beta", `{"name":"demo","version":"1","extra":"`+strings.Repeat("x", 9000)+`"}`)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, e := NormalizeSources(tc.s); e == nil {
				t.Fatal("accepted invalid sources")
			}
		})
	}
	bad := a
	bad.SHA256 = strings.Repeat("0", 64)
	if _, e := NormalizeSources([]Source{bad}); e == nil {
		t.Fatal("hash mismatch accepted")
	}
}
func validPlan() Plan {
	return Plan{1, []Step{{"analyze-a", "analyze", "alpha", "Check package fields", []string{}}, {"analyze-b", "analyze", "beta", "Check prerequisites", []string{}}, {"combine", "synthesize", "", "Compare evidence", []string{"analyze-b", "analyze-a"}}}}
}
func TestPlanEnforcesExactSourceFanIn(t *testing.T) {
	p := validPlan()
	if _, e := DecodePlan(jsonBytes(t, p), []string{"alpha", "beta"}); e != nil {
		t.Fatal(e)
	}
	mutations := map[string]func(*Plan){"foreign source": func(p *Plan) { p.Steps[0].SourceID = "other" }, "duplicate source": func(p *Plan) { p.Steps[1].SourceID = "alpha" }, "analyze dependency": func(p *Plan) { p.Steps[0].Dependencies = []string{"analyze-b"} }, "missing fanin": func(p *Plan) { p.Steps[2].Dependencies = []string{"analyze-a"} }, "duplicate fanin": func(p *Plan) { p.Steps[2].Dependencies = []string{"analyze-a", "analyze-a"} }, "arbitrary kind": func(p *Plan) { p.Steps[0].Kind = "shell" }, "synth source": func(p *Plan) { p.Steps[2].SourceID = "alpha" }, "too long focus": func(p *Plan) { p.Steps[0].Focus = strings.Repeat("x", 401) }}
	for n, m := range mutations {
		t.Run(n, func(t *testing.T) {
			p := validPlan()
			m(&p)
			if _, e := DecodePlan(jsonBytes(t, p), []string{"alpha", "beta"}); e == nil {
				t.Fatal("invalid plan accepted")
			}
		})
	}
	raw := jsonBytes(t, validPlan())
	for _, bad := range [][]byte{bytes.Replace(raw, []byte(`"schema":1`), []byte(`"schema":1,"schema":1`), 1), bytes.Replace(raw, []byte(`"dependencies":[]`), []byte(`"dependencies":null`), 1), bytes.Replace(raw, []byte(`"schema":1`), []byte(`"schema":1,"command":"curl"`), 1)} {
		if _, e := DecodePlan(bad, []string{"alpha", "beta"}); e == nil {
			t.Fatal("ambiguous JSON accepted")
		}
	}
}
func TestReportDecodeStrictRequiredFields(t *testing.T) {
	a := source("alpha", `{"name":"demo","version":"1.0.0-rc1","engines":{"node":22}}`)
	raw := jsonBytes(t, reportFor(a))
	if _, e := DecodeReport(raw); e != nil {
		t.Fatal(e)
	}
	for _, bad := range [][]byte{bytes.Replace(raw, []byte(`"round":0,`), nil, 1), bytes.Replace(raw, []byte(`"facts":[`), []byte(`"facts":null,"facts":[`), 1), bytes.Replace(raw, []byte(`"interpretations":[]`), []byte(`"interpretations":null`), 1), bytes.Replace(raw, []byte(`"schema":1`), []byte(`"schema":1,"url":"https://example.com"`), 1), append(append([]byte{}, raw...), []byte(` {}`)...)} {
		if _, e := DecodeReport(bad); e == nil {
			t.Fatal("invalid report JSON accepted")
		}
	}
}
func TestValidationChecksOriginalValuesCoverageAndCitations(t *testing.T) {
	a := source("alpha", `{"name":"demo","version":"1.0.0-rc1","engines":{"node":22}}`)
	r := reportFor(a)
	v, e := Validate(binding(), []Source{a}, r)
	if e != nil || v.Verification != "evidence_consistent" || len(v.Issues) != 0 {
		t.Fatalf("valid evidence rejected: %v %+v", e, v)
	}
	mutations := map[string]func(*Report){"value_mismatch": func(r *Report) { r.Facts[1].Value = "1.0.0" }, "hash_mismatch": func(r *Report) { r.Facts[0].ArtifactSHA256 = strings.Repeat("0", 64) }, "field_missing": func(r *Report) { r.Facts = r.Facts[:1] }, "source_unknown": func(r *Report) { r.Facts[0].SourceID = "other" }, "pointer_invalid": func(r *Report) { r.Facts[0].Pointer = "/scripts/build" }, "fact_duplicate": func(r *Report) { r.Facts = append(r.Facts, r.Facts[0]) }, "unknown_reason_mismatch": func(r *Report) { r.UnknownFields[0].Reason = "not_string" }, "unknown_field_missing": func(r *Report) { r.UnknownFields = r.UnknownFields[:1] }, "citation_not_verified": func(r *Report) { r.Recommendations[0].Citations[0].Pointer = "/license" }, "binding_mismatch": func(r *Report) { r.Round = 1 }}
	for name, mutate := range mutations {
		t.Run(name, func(t *testing.T) {
			r := reportFor(a)
			mutate(&r)
			v, e := Validate(binding(), []Source{a}, r)
			if e != nil {
				t.Fatal(e)
			}
			if v.Verification != "evidence_inconsistent" {
				t.Fatal("false consistency")
			}
			found := false
			for _, i := range v.Issues {
				if i.Code == name {
					found = true
				}
			}
			if !found {
				t.Fatalf("missing expected fixed issue %s: %+v", name, v.Issues)
			}
		})
	}
}
func TestOptionalFieldsUseExactMissingAndTypeSemantics(t *testing.T) {
	for _, node := range []string{`null`, `"not-object"`, `[]`, `22`} {
		a := source("alpha", `{"name":"demo","version":"1.0.0-rc1","engines":`+node+`}`)
		r := reportFor(a)
		r.UnknownFields[1].Reason = "not_string"
		v, e := Validate(binding(), []Source{a}, r)
		if e != nil || v.Verification != "evidence_consistent" {
			t.Fatalf("parent type lost: %+v %v", v, e)
		}
	}
	a := source("alpha", `{"name":"demo","version":"1.0.0-rc1","engines":{}}`)
	r := reportFor(a)
	r.UnknownFields[1].Reason = "missing"
	v, e := Validate(binding(), []Source{a}, r)
	if e != nil || v.Verification != "evidence_consistent" {
		t.Fatal("missing child not recognized")
	}
}
func TestRenderDeterministicEscapesAndNeverVerifiesAdvice(t *testing.T) {
	a := source("alpha", `{"name":"demo","version":"1.0.0-rc1","engines":{"node":22}}`)
	r := reportFor(a)
	r.Recommendations[0].Text = "<script>alert(1)</script> | install now"
	text, v, e := Render(binding(), []Source{a}, r)
	if e != nil || v.Verification != "evidence_consistent" {
		t.Fatal(e)
	}
	if strings.Contains(text, "<script>") || !strings.Contains(text, "unverified") || !strings.Contains(text, "未验证") || !strings.Contains(text, a.SHA256) {
		t.Fatal("unsafe or overstated rendering")
	}
	before := jsonBytes(t, r)
	again, _, e := Render(binding(), []Source{a}, r)
	if e != nil || text != again || !reflect.DeepEqual(before, jsonBytes(t, r)) {
		t.Fatal("nondeterministic or mutating renderer")
	}
	r.Facts[0].Value = "wrong"
	text, v, e = Render(binding(), []Source{a}, r)
	if e != nil || v.Verification != "evidence_inconsistent" || strings.Contains(text, "## 已核对原值") {
		t.Fatal("invalid report rendered as verified")
	}
}
func TestModelBoundAndInvalidSourceAreExplicitErrors(t *testing.T) {
	if _, e := DecodeReport([]byte(strings.Repeat(" ", MaxModelBytes+1))); !errors.Is(e, ErrLimit) {
		t.Fatal("missing explicit byte limit")
	}
	a := source("alpha", `{"name":"demo","version":"1"}`)
	a.Content[0] = '!'
	if _, e := Validate(binding(), []Source{a}, reportFor(a)); !errors.Is(e, ErrSource) {
		t.Fatal("bad evidence sent to repair")
	}
}

func TestTwoSourceCoverageAndCanonicalRendering(t *testing.T) {
	a := source("alpha", `{"name":"demo","version":"1.0.0-rc1","engines":{"node":22}}`)
	b := source("beta", `{"name":"other","version":"2.0.0","license":"MIT","engines":{"node":">=22"}}`)
	r := reportFor(a)
	v, e := Validate(binding(), []Source{a, b}, r)
	if e != nil || v.Verification != "evidence_inconsistent" {
		t.Fatal("missing second source accepted")
	}
	for _, f := range []Fact{{b.ID, b.SHA256, "/name", "other"}, {b.ID, b.SHA256, "/version", "2.0.0"}, {b.ID, b.SHA256, "/license", "MIT"}, {b.ID, b.SHA256, "/engines/node", ">=22"}} {
		r.Facts = append(r.Facts, f)
	}
	first, v, e := Render(binding(), []Source{b, a}, r)
	if e != nil || v.Verification != "evidence_consistent" {
		t.Fatalf("two sources failed: %v %+v", e, v)
	}
	for i, j := 0, len(r.Facts)-1; i < j; i, j = i+1, j-1 {
		r.Facts[i], r.Facts[j] = r.Facts[j], r.Facts[i]
	}
	r.UnknownFields[0], r.UnknownFields[1] = r.UnknownFields[1], r.UnknownFields[0]
	second, _, e := Render(binding(), []Source{a, b}, r)
	if e != nil || first != second {
		t.Fatal("source/fact ordering changes evidence report")
	}
}
func TestReportRejectsClaimedVerificationAndUnboundedDirectValues(t *testing.T) {
	a := source("alpha", `{"name":"demo","version":"1.0.0-rc1","engines":{"node":22}}`)
	for _, tc := range []struct {
		name   string
		change func(*Report)
	}{
		{"self verified recommendation", func(r *Report) { r.Recommendations[0].Verification = "verified" }},
		{"no citations", func(r *Report) { r.Recommendations[0].Citations = []Citation{} }},
		{"duplicate citations", func(r *Report) {
			r.Recommendations[0].Citations = append(r.Recommendations[0].Citations, r.Recommendations[0].Citations[0])
		}},
		{"unknown null arrays", func(r *Report) { r.UnknownFields = nil }},
		{"large text", func(r *Report) { r.Recommendations[0].Text = strings.Repeat("字", 683) }},
		{"large complete report", func(r *Report) {
			r.Recommendations = []Remark{}
			r.Interpretations = []Remark{}
			for i := 0; i < 8; i++ {
				remark := Remark{strings.Repeat("x", 2048), []Citation{{a.ID, "/version"}}, "unverified"}
				r.Recommendations = append(r.Recommendations, remark)
				r.Interpretations = append(r.Interpretations, remark)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := reportFor(a)
			tc.change(&r)
			if _, e := Validate(binding(), []Source{a}, r); e == nil {
				t.Fatal("direct typed report bypassed schema bounds")
			}
		})
	}
}
func TestJSONUnicodeDepthAndDuplicateNestedKeys(t *testing.T) {
	for _, raw := range []string{`{"name":"\udc00","version":"1"}`, `{"name":"\ud800x","version":"1"}`, `{"name":"\ud800\u0041","version":"1"}`, `{"name":"n","version":"1","extra":{"dup":1,"dup":2}}`, `{"name":"n","version":"1","extra":` + strings.Repeat("[", 17) + `1` + strings.Repeat("]", 17) + `}`} {
		if _, e := NormalizeSources([]Source{source("alpha", raw)}); e == nil {
			t.Fatal("invalid unicode/depth/duplicate accepted")
		}
	}
	good := source("alpha", `{"name":"\ud83d\ude00","version":"1","engines":{"node":9007199254740993}}`)
	if _, e := NormalizeSources([]Source{good}); e != nil {
		t.Fatal("valid pair or exact JSON number rejected")
	}
	a := source("alpha", `{"name":"demo","version":"1.0.0-rc1","engines":{"node":22}}`)
	raw := jsonBytes(t, reportFor(a))
	raw = bytes.Replace(raw, []byte(`"source_id":"alpha"`), []byte(`"source_id":"alpha","source_id":"alpha"`), 1)
	if _, e := DecodeReport(raw); e == nil {
		t.Fatal("nested duplicate reportkey accepted")
	}
}
func TestUnsafeSourceURLsAndExplicitStringValues(t *testing.T) {
	for _, target := range []string{"http://example.com/a", "https://user:secret@example.com/a", "https://example.com:8443/a", "https://example.com/a#fragment", "https://example.com/a\n"} {
		s := source("alpha", `{"name":"demo","version":"1"}`)
		s.FinalURL = target
		if _, e := NormalizeSources([]Source{s}); e == nil {
			t.Fatal("unsafe evidence destination accepted")
		}
	}
	s := source("alpha", `{"name":"demo","version":"1.0.0-rc1","license":null}`)
	r := reportFor(s)
	r.UnknownFields = []UnknownField{{s.ID, "/license", "not_string"}, {s.ID, "/engines/node", "missing"}}
	if v, e := Validate(binding(), []Source{s}, r); e != nil || v.Verification != "evidence_consistent" {
		t.Fatal("optional JSON null did not stay unknown")
	}
}
