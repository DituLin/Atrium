package agentresearch

import (
	"fmt"
	"html"
	"sort"
	"strings"
)

func markdown(v string) string {
	v = html.EscapeString(v)
	return strings.NewReplacer("\\", "\\\\", "`", "\\`", "*", "\\*", "_", "\\_", "[", "\\[", "]", "\\]", "|", "\\|", "#", "\\#", "\r", " ", "\n", " ").Replace(v)
}

// Render revalidates rather than accepting caller-supplied verification labels.
// A failed verification gets a bounded issues-only report, not verified facts.
func Render(binding Binding, sources []Source, report Report) (string, Validation, error) {
	v, e := Validate(binding, sources, report)
	if e != nil {
		return "", v, e
	}
	var out strings.Builder
	fmt.Fprintf(&out, "# 公开包元数据研究 / Public package metadata research\n\n- Goal / 目标: %s\n- Run / 研究运行: %s\n- Round / 轮次: %d\n- Profile / 范围: %s\n- Verification / 核验: %s\n\n", markdown(binding.GoalID), markdown(binding.RunID), binding.Round, Profile, v.Verification)
	out.WriteString("本报告只核验指定公开 JSON 字段、摘要、引用和覆盖；不验证模型解释或建议的真值，不证明兼容性、安全性、稳定版本、整体目标完成或 L5。未安装更新，未发送外部消息。\n\nThis report checks selected public JSON fields, hashes, citations and coverage only. Model interpretations and recommendations remain unverified; it does not establish compatibility, security, stable releases, overall goal completion or L5 autonomy. No update was installed and no external message was sent.\n\n")
	if v.Verification != "evidence_consistent" {
		out.WriteString("## 证据不一致 / Evidence inconsistent\n\n")
		for _, i := range v.Issues {
			fmt.Fprintf(&out, "- %s · %s · %s\n", i.Code, markdown(i.SourceID), markdown(i.Pointer))
		}
		if out.Len() > MaxRenderedBytes {
			return "", v, ErrLimit
		}
		return out.String(), v, nil
	}
	normalized, _ := NormalizeSources(sources)
	out.WriteString("## 来源 / Sources\n\n")
	for _, s := range normalized {
		fmt.Fprintf(&out, "- %s\n  - Requested / 请求: %s\n  - Final / 实际: %s\n  - SHA-256: %s\n", markdown(s.ID), markdown(s.RequestedURL), markdown(s.FinalURL), s.SHA256)
	}
	out.WriteString("\n## 已核对原值 / Values checked against evidence\n\n| Source / 来源 | JSON pointer | Value / 原值 |\n| --- | --- | --- |\n")
	facts := append([]Fact(nil), report.Facts...)
	sort.Slice(facts, func(i, j int) bool {
		if facts[i].SourceID != facts[j].SourceID {
			return facts[i].SourceID < facts[j].SourceID
		}
		return facts[i].Pointer < facts[j].Pointer
	})
	for _, f := range facts {
		fmt.Fprintf(&out, "| %s | %s | %s |\n", markdown(f.SourceID), markdown(f.Pointer), markdown(f.Value))
	}
	out.WriteString("\n## 未知字段 / Unknown fields\n\n")
	unknowns := append([]UnknownField(nil), report.UnknownFields...)
	sort.Slice(unknowns, func(i, j int) bool {
		if unknowns[i].SourceID != unknowns[j].SourceID {
			return unknowns[i].SourceID < unknowns[j].SourceID
		}
		return unknowns[i].Pointer < unknowns[j].Pointer
	})
	if len(unknowns) == 0 {
		out.WriteString("没有未知的指定字段 / No unknown selected fields.\n")
	}
	for _, u := range unknowns {
		reason := "缺失 / missing"
		if u.Reason == "not_string" {
			reason = "不是字符串 / not a string"
		}
		fmt.Fprintf(&out, "- %s · %s: %s\n", markdown(u.SourceID), markdown(u.Pointer), reason)
	}
	for _, group := range []struct {
		title string
		items []Remark
	}{{"模型解释（未验证） / Model interpretations (unverified)", report.Interpretations}, {"模型建议（未验证） / Model recommendations (unverified)", report.Recommendations}} {
		fmt.Fprintf(&out, "\n## %s\n\n", group.title)
		if len(group.items) == 0 {
			out.WriteString("未提供 / None supplied.\n")
		}
		for _, r := range group.items {
			fmt.Fprintf(&out, "- %s\n  - verification: unverified\n  - Citations / 引用: ", markdown(r.Text))
			for i, c := range r.Citations {
				if i > 0 {
					out.WriteString("; ")
				}
				fmt.Fprintf(&out, "%s %s", markdown(c.SourceID), markdown(c.Pointer))
			}
			out.WriteString("\n")
		}
	}
	out.WriteString("\n引用对应已核对字段，不表示据此得出的推理正确。人工本地交付批准也不证明建议为真。\n\nCitations identify checked fields; their presence does not validate reasoning. Human approval for local delivery does not establish recommendation truth.\n")
	if out.Len() > MaxRenderedBytes {
		return "", v, ErrLimit
	}
	return out.String(), v, nil
}
