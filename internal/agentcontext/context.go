// Package agentcontext extracts explicitly stated context from selected Markdown.
// It performs no I/O and uses only the supplied clock and source identity.
package agentcontext

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const MaxInputBytes = 64 * 1024
const MaxItems = 200
const MaxEvidence = 16
const MaxSourceIDBytes = 128
const MaxTextBytes = 4096
const MaxOutputBytes = 256 * 1024

var ErrItemTooLarge = errors.New("context_item_too_large")
var ErrOutputTooLarge = errors.New("context_output_too_large")

var ErrInputTooLarge = errors.New("context_input_too_large")
var ErrTooManyItems = errors.New("context_too_many_items")
var ErrTooManyEvidence = errors.New("context_too_many_evidence")
var ErrInvalidOptions = errors.New("context_invalid_options")
var ErrInvalidInput = errors.New("context_invalid_input")
var ErrInvalidAnnotation = errors.New("context_invalid_annotation")
var ErrConflictingAnnotation = errors.New("context_conflicting_annotation")

type Options struct {
	SourceID     string
	BasePriority int
	Now          time.Time
}
type Evidence struct {
	Line int    `json:"line"`
	Text string `json:"text"`
}
type Item struct {
	Key              string     `json:"key"`
	Kind             string     `json:"kind"`
	Text             string     `json:"text"`
	State            string     `json:"state"`
	Evidence         []Evidence `json:"evidence"`
	DueDate          string     `json:"due_date,omitempty"`
	ExplicitPriority string     `json:"explicit_priority,omitempty"`
	Priority         int        `json:"priority"`
	Reasons          []string   `json:"reasons"`
}

var heading = regexp.MustCompile(`^(#{1,6})[ \t]+(.+?)\s*#*\s*$`)
var bullet = regexp.MustCompile(`^(?:[-+*]|[0-9]{1,9}[.)])[ \t]+(.*)$`)
var checkbox = regexp.MustCompile(`^\[([ xX])\][ \t]+(.*)$`)
var todo = regexp.MustCompile(`(?i)^TODO(?:[ \t]*[:：][ \t]*|[ \t]+)(.+)$`)
var annotation = regexp.MustCompile(`(?i)(^|[\s])(?:[\[(])?(due|截止|priority|优先级)[:：][ \t]*([^\s\])},;]*)(?:[\])])?`)

// Extract returns source-order items, or no partial result on error. Repeated
// semantic content in one source represents one item with multiple evidence lines.
func Extract(text string, options Options) ([]Item, error) {
	if len(text) > MaxInputBytes {
		return nil, ErrInputTooLarge
	}
	if !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
		return nil, ErrInvalidInput
	}
	if strings.TrimSpace(options.SourceID) == "" || len(options.SourceID) > MaxSourceIDBytes || !utf8.ValidString(options.SourceID) || strings.ContainsAny(options.SourceID, "\r\n\x00") || options.BasePriority < 0 || options.BasePriority > 100 || options.Now.IsZero() {
		return nil, ErrInvalidOptions
	}
	items := make([]Item, 0)
	byKey := map[string]int{}
	section := ""
	sectionDepth := 0
	occurrences := 0
	fenceByte := byte(0)
	fenceLength := 0
	inComment := false
	for index, raw := range strings.Split(text, "\n") {
		raw = strings.TrimSuffix(raw, "\r")
		line := strings.TrimSpace(raw)
		if fenceByte != 0 {
			if !strings.HasPrefix(raw, "    ") && !strings.HasPrefix(raw, "\t") && len(line) >= fenceLength && strings.Trim(line, string(fenceByte)) == "" {
				fenceByte = 0
				fenceLength = 0
			}
			continue
		}
		// Entire comment-containing lines are excluded rather than partially inferred.
		if inComment {
			if strings.Contains(raw, "-->") {
				inComment = false
			}
			continue
		}
		if start := strings.Index(raw, "<!--"); start >= 0 {
			inComment = !strings.Contains(raw[start+4:], "-->")
			continue
		}
		// Four-space/tab indented lines are code, not source assertions.
		if strings.HasPrefix(raw, "    ") || strings.HasPrefix(raw, "\t") {
			continue
		}
		if len(line) >= 3 && (line[0] == '`' || line[0] == '~') {
			n := 0
			for n < len(line) && line[n] == line[0] {
				n++
			}
			if n >= 3 {
				fenceByte = line[0]
				fenceLength = n
				continue
			}
		}
		if match := heading.FindStringSubmatch(line); match != nil {
			depth := len(match[1])
			kind := headingKind(match[2])
			if kind != "" {
				section = kind
				sectionDepth = depth
			} else if depth <= sectionDepth {
				section = ""
				sectionDepth = 0
			}
			continue
		}
		content := line
		isBullet := false
		if match := bullet.FindStringSubmatch(line); match != nil {
			content = match[1]
			isBullet = true
		}
		kind, state := "", ""
		if match := checkbox.FindStringSubmatch(content); isBullet && match != nil {
			kind = "action"
			state = "open"
			if match[1] != " " {
				state = "completed"
			}
			content = match[2]
		} else if match := todo.FindStringSubmatch(content); match != nil {
			kind = "action"
			state = "open"
			content = match[1]
		} else if isBullet && section != "" {
			kind = section
			state = "observed"
		} else {
			continue
		}
		content = strings.TrimSpace(content)
		if content == "" {
			continue
		}
		occurrences++
		if occurrences > MaxItems {
			return nil, ErrTooManyItems
		}
		if len(raw) > MaxTextBytes {
			return nil, fmt.Errorf("%w: line %d", ErrItemTooLarge, index+1)
		}
		normalized, due, priority, err := annotations(content)
		if err != nil {
			return nil, fmt.Errorf("%w: line %d", err, index+1)
		}
		if len(normalized) > MaxTextBytes {
			return nil, fmt.Errorf("%w: line %d", ErrItemTooLarge, index+1)
		}
		if normalized == "" {
			return nil, fmt.Errorf("%w: line %d", ErrInvalidInput, index+1)
		}
		encoded, _ := json.Marshal([]string{options.SourceID, kind, normalized})
		sum := sha256.Sum256(encoded)
		key := hex.EncodeToString(sum[:])
		evidence := Evidence{Line: index + 1, Text: raw}
		if position, exists := byKey[key]; exists {
			item := &items[position]
			if len(item.Evidence) >= MaxEvidence {
				return nil, ErrTooManyEvidence
			}
			if item.DueDate != "" && due != "" && item.DueDate != due || item.ExplicitPriority != "" && priority != "" && item.ExplicitPriority != priority {
				return nil, fmt.Errorf("%w: line %d", ErrConflictingAnnotation, index+1)
			}
			if due != "" {
				item.DueDate = due
			}
			if priority != "" {
				item.ExplicitPriority = priority
			}
			if item.State != state {
				item.State = "conflict"
			}
			item.Evidence = append(item.Evidence, evidence)
		} else {
			byKey[key] = len(items)
			items = append(items, Item{Key: key, Kind: kind, Text: normalized, State: state, Evidence: []Evidence{evidence}, DueDate: due, ExplicitPriority: priority})
		}
	}
	for i := range items {
		score(&items[i], options)
	}
	encoded, _ := json.Marshal(items)
	if len(encoded) > MaxOutputBytes {
		return nil, ErrOutputTooLarge
	}
	return items, nil
}

func headingKind(text string) string {
	switch strings.ToLower(strings.TrimSpace(strings.TrimRight(text, ":："))) {
	case "goal", "goals", "目标":
		return "goal"
	case "preference", "preferences", "偏好":
		return "preference"
	case "fact", "facts", "事实":
		return "fact"
	default:
		return ""
	}
}

func annotations(content string) (normalized, due, priority string, err error) {
	matches := annotation.FindAllStringSubmatchIndex(content, -1)
	var output strings.Builder
	previous := 0
	for _, match := range matches {
		output.WriteString(content[previous:match[0]])
		output.WriteByte(' ')
		previous = match[1]
		name := strings.ToLower(content[match[4]:match[5]])
		value := content[match[6]:match[7]]
		switch name {
		case "due", "截止":
			parsed, e := time.Parse("2006-01-02", value)
			if e != nil || parsed.Format("2006-01-02") != value {
				return "", "", "", ErrInvalidAnnotation
			}
			if due != "" && due != value {
				return "", "", "", ErrConflictingAnnotation
			}
			due = value
		case "priority", "优先级":
			switch strings.ToLower(value) {
			case "high", "高":
				value = "high"
			case "medium", "中":
				value = "medium"
			case "low", "低":
				value = "low"
			default:
				return "", "", "", ErrInvalidAnnotation
			}
			if priority != "" && priority != value {
				return "", "", "", ErrConflictingAnnotation
			}
			priority = value
		}
	}
	output.WriteString(content[previous:])
	normalized = strings.Join(strings.Fields(output.String()), " ")
	return
}

func score(item *Item, options Options) {
	value := options.BasePriority
	item.Reasons = []string{fmt.Sprintf("base_priority=%d", value)}
	if item.ExplicitPriority != "" {
		delta := map[string]int{"high": 20, "medium": 0, "low": -20}[item.ExplicitPriority]
		value += delta
		item.Reasons = append(item.Reasons, fmt.Sprintf("explicit_priority=%s (%+d)", item.ExplicitPriority, delta))
	}
	if item.DueDate != "" {
		if item.Kind != "action" || item.State != "open" {
			item.Reasons = append(item.Reasons, "due_not_scored: requires open action")
		} else {
			// Compare civil dates in the injected clock's location; UTC construction
			// makes the day difference independent of DST/23-hour days.
			year, month, day := options.Now.Date()
			today := time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
			due, _ := time.Parse("2006-01-02", item.DueDate)
			days := int(due.Sub(today) / (24 * time.Hour))
			label, delta := "due_later", 0
			switch {
			case days < 0:
				label, delta = "overdue", 30
			case days == 0:
				label, delta = "due_today", 20
			case days <= 3:
				label, delta = "due_soon", 10
			}
			// Category/date is stable within a band; no daily changing reason strings.
			item.Reasons = append(item.Reasons, fmt.Sprintf("%s=%s (%+d)", label, item.DueDate, delta))
			value += delta
		}
	}
	item.Priority = max(0, min(100, value))
	if item.Priority != value {
		item.Reasons = append(item.Reasons, fmt.Sprintf("clamped=%d", item.Priority))
	}
}
