package agentcontext

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func options() Options {
	return Options{SourceID: "selected-source", BasePriority: 40, Now: time.Date(2026, 11, 7, 9, 0, 0, 0, time.FixedZone("SGT", 8*3600))}
}
func extract(t *testing.T, text string) []Item {
	t.Helper()
	items, err := Extract(text, options())
	if err != nil {
		t.Fatal(err)
	}
	return items
}

func TestExplicitActionsAndContextWithEvidence(t *testing.T) {
	text := "Ordinary prose about relationships is not a fact.\n- [ ] Write report due:2026-11-09 priority:high\n- [x] Archive receipt\nTODO: Review proposal\n# Goals\n- Learn Go\n## This month\n* Read a book\n# Other\n- not a fact\n# 偏好\n- Prefer concise messages\n# 事实\n1. Synthetic household has two rooms\n"
	items := extract(t, text)
	if len(items) != 7 {
		t.Fatalf("got %d items: %#v", len(items), items)
	}
	if items[0].Kind != "action" || items[0].Text != "Write report" || items[0].Priority != 70 || items[0].DueDate != "2026-11-09" || items[0].ExplicitPriority != "high" {
		t.Fatalf("action %#v", items[0])
	}
	if items[0].Evidence[0] != (Evidence{Line: 2, Text: "- [ ] Write report due:2026-11-09 priority:high"}) {
		t.Fatal(items[0].Evidence)
	}
	if items[1].State != "completed" || items[2].State != "open" || items[3].Kind != "goal" || items[4].Kind != "goal" || items[5].Kind != "preference" || items[6].Kind != "fact" {
		t.Fatalf("classification %#v", items)
	}
}
func TestStableIdentityAcrossCheckboxLinesAndMetadata(t *testing.T) {
	a := extract(t, "- [ ] Write   report due:2026-11-09 priority:high")[0]
	b := extract(t, "\n\n- [X] Write report due:2026-12-01 priority:low")[0]
	c := extract(t, "TODO: Write report")[0]
	if a.Key != b.Key || a.Key != c.Key {
		t.Fatal("state, metadata or line affected identity")
	}
	opts := options()
	opts.SourceID = "other-source"
	other, err := Extract("TODO: Write report", opts)
	if err != nil || other[0].Key == a.Key {
		t.Fatal("source identity missing")
	}
	goal := extract(t, "# Goal\n- Write report")[0]
	if goal.Key == a.Key {
		t.Fatal("kind identity missing")
	}
}
func TestDuplicateMergeAndConflict(t *testing.T) {
	a := extract(t, "- [ ] Task\nTODO: Task\n- [x] Task")
	if len(a) != 1 || len(a[0].Evidence) != 3 || a[0].State != "conflict" {
		t.Fatalf("%#v", a)
	}
	b := extract(t, "- [x] Task\n- [X] Task")
	if len(b) != 1 || b[0].State != "completed" {
		t.Fatal(b)
	}
}
func TestIgnoreExamplesQuotesCommentsAndUnsupportedProse(t *testing.T) {
	text := "```md\n- [ ] example\n```\n~~~\nTODO: example\n~~~\n> - [ ] quoted\n    - [ ] indented code\n<!--\n- [ ] comment\n-->\nI mention TODO: in prose.\n# Other\n- prose\n- [ ] Real task"
	a := extract(t, text)
	if len(a) != 1 || a[0].Text != "Real task" {
		t.Fatalf("%#v", a)
	}
}
func TestCalendarPriorityAndReasons(t *testing.T) {
	cases := []struct {
		due    string
		want   int
		reason string
	}{{"2026-11-06", 70, "overdue"}, {"2026-11-07", 60, "due_today"}, {"2026-11-10", 50, "due_soon"}, {"2026-11-11", 40, "due_later"}}
	for _, tc := range cases {
		t.Run(tc.due, func(t *testing.T) {
			a := extract(t, "- [ ] Task due:"+tc.due)[0]
			if a.Priority != tc.want || !strings.Contains(strings.Join(a.Reasons, " "), tc.reason) {
				t.Fatalf("%#v", a)
			}
		})
	}
	a := extract(t, "- [ ] Task 截止:2026-11-06 优先级:低")[0]
	if a.Priority != 50 || a.ExplicitPriority != "low" {
		t.Fatal(a)
	}
	opts := options()
	opts.Now = time.Date(2026, 11, 7, 0, 30, 0, 0, time.FixedZone("UTC+14", 14*3600))
	a1, err := Extract("- [ ] Task due:2026-11-07", opts)
	if err != nil || a1[0].Priority != 60 {
		t.Fatal(a1, err)
	}
}
func TestPriorityIsBoundedAndDoesNotGuessDomains(t *testing.T) {
	opts := options()
	opts.BasePriority = 99
	a, err := Extract("TODO: Write report priority:high due:2026-11-06", opts)
	if err != nil || a[0].Priority != 100 || !strings.Contains(strings.Join(a[0].Reasons, " "), "clamped") {
		t.Fatal(a, err)
	}
	opts.BasePriority = 0
	a, err = Extract("TODO: Call doctor priority:low", opts)
	if err != nil || a[0].Priority != 0 {
		t.Fatal(a, err)
	}
	a = extract(t, "TODO: Medical emergency\nTODO: Relationship advice\nTODO: Write report")
	for _, item := range a {
		if item.Priority != 40 {
			t.Fatal(item)
		}
	}
}
func TestCompletedAndObservedItemsDoNotReceiveDueUrgency(t *testing.T) {
	a := extract(t, "- [x] Done due:2020-01-01\n# Goal\n- Learn Go due:2020-01-01")
	if a[0].Priority != 40 || a[1].Priority != 40 {
		t.Fatal(a)
	}
}
func TestInvalidOrConflictingAnnotationsFail(t *testing.T) {
	cases := []string{"TODO: Task due:2026-02-30", "TODO: Task due:tomorrow", "TODO: Task due:", "TODO: Task priority:urgent", "TODO: Task due:2026-11-07 due:2026-11-08", "TODO: Task priority:high 优先级:低", "TODO: Task due:2026-11-07\nTODO: Task due:2026-11-08"}
	for _, input := range cases {
		t.Run(input, func(t *testing.T) {
			items, err := Extract(input, options())
			if err == nil || items != nil {
				t.Fatalf("accepted invalid annotation: %#v %v", items, err)
			}
		})
	}
}
func TestLimitsAndInvalidOptionsReturnNoPartialItems(t *testing.T) {
	for _, tc := range []struct {
		input string
		want  error
	}{{strings.Repeat("a", MaxInputBytes+1), ErrInputTooLarge}, {uniqueTasks(MaxItems + 1), ErrTooManyItems}, {string([]byte{0xff}), ErrInvalidInput}} {
		items, err := Extract(tc.input, options())
		if !errors.Is(err, tc.want) || items != nil {
			t.Fatalf("got %#v %v want %v", items, err, tc.want)
		}
	}
	for _, opts := range []Options{{SourceID: "x", BasePriority: -1, Now: time.Now()}, {SourceID: "x", BasePriority: 101, Now: time.Now()}, {SourceID: "", Now: time.Now()}, {SourceID: "x"}} {
		if _, err := Extract("TODO: Task", opts); !errors.Is(err, ErrInvalidOptions) {
			t.Fatal(err)
		}
	}
	if a := extract(t, strings.Repeat("TODO: duplicate\n", MaxEvidence)); len(a) != 1 || len(a[0].Evidence) != MaxEvidence {
		t.Fatal(len(a))
	}
	if a := extract(t, strings.Repeat("a", MaxInputBytes)); len(a) != 0 {
		t.Fatal(a)
	}
}
func TestDeterministicAndNonMutating(t *testing.T) {
	input := "# 目标\r\n- Synthetic goal\r\n- [ ] Task 截止：2026-11-08 优先级：中\r\n"
	a := extract(t, input)
	b := extract(t, input)
	if !reflect.DeepEqual(a, b) || len(a) != 2 || a[1].ExplicitPriority != "medium" {
		t.Fatal(a, b)
	}
}

func uniqueTasks(count int) string {
	var text strings.Builder
	for i := 0; i < count; i++ {
		fmt.Fprintf(&text, "TODO: Task %d\n", i)
	}
	return text.String()
}
func TestEvidenceLimitFailsExplicitly(t *testing.T) {
	items, err := Extract(strings.Repeat("TODO: duplicate\n", MaxEvidence+1), options())
	if !errors.Is(err, ErrTooManyEvidence) || items != nil {
		t.Fatal(items, err)
	}
}

func TestStorageCompatibleItemAndOutputBounds(t *testing.T) {
	for _, input := range []string{"TODO: " + strings.Repeat("a", MaxTextBytes+1), "TODO: " + strings.Repeat(" ", MaxTextBytes) + "Task"} {
		items, err := Extract(input, options())
		if !errors.Is(err, ErrItemTooLarge) || items != nil {
			t.Fatalf("items=%d error=%v", len(items), err)
		}
	}
	opts := options()
	opts.SourceID = strings.Repeat("a", MaxSourceIDBytes+1)
	if _, err := Extract("TODO: Task", opts); !errors.Is(err, ErrInvalidOptions) {
		t.Fatal(err)
	}
	var input strings.Builder
	for i := 0; i < 24; i++ {
		fmt.Fprintf(&input, "TODO: %d %s\n", i, strings.Repeat("\x01", 1000))
	}
	items, err := Extract(input.String(), options())
	if !errors.Is(err, ErrOutputTooLarge) || items != nil {
		t.Fatal(err)
	}
}
func TestBracketAnnotationsAndDuplicateMetadataAreStable(t *testing.T) {
	a := extract(t, "TODO: Task (due:2026-11-08) [priority:high]\nTODO: Task")
	b := extract(t, "TODO: Task priority:high due:2026-11-08")
	if len(a) != 1 || a[0].Key != b[0].Key || a[0].Priority != b[0].Priority {
		t.Fatal(a, b)
	}
}
func TestDaylightSavingUsesCalendarDays(t *testing.T) {
	location, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	opts := options()
	opts.Now = time.Date(2026, 10, 31, 23, 59, 0, 0, location)
	items, err := Extract("TODO: Task due:2026-11-03", opts)
	if err != nil || items[0].Priority != 50 {
		t.Fatal(items, err)
	}
}

func TestCommentTokensInsideFencedCodeDoNotAffectFollowingText(t *testing.T) {
	items := extract(t, "```html\n<!-- intentionally unclosed example\n```\nTODO: Real task")
	if len(items) != 1 || items[0].Text != "Real task" {
		t.Fatalf("items=%d", len(items))
	}
}
