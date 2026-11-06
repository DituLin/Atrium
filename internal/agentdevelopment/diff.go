package agentdevelopment

import (
	"crypto/sha1" // Git blob identity for interoperable empty-file creation headers; authorization uses SHA-256.
	"fmt"
	"strings"
)

func blobID(content string) string {
	sum := sha1.Sum([]byte(fmt.Sprintf("blob %d\x00%s", len(content), content)))
	return fmt.Sprintf("%x", sum)
}
func lines(content string) []string {
	if content == "" {
		return nil
	}
	result := strings.SplitAfter(content, "\n")
	if result[len(result)-1] == "" {
		result = result[:len(result)-1]
	}
	return result
}
func hunkRange(count int) string {
	if count == 0 {
		return "0,0"
	}
	return fmt.Sprintf("1,%d", count)
}
func unified(path, old, next string, create bool) string {
	var out strings.Builder
	fmt.Fprintf(&out, "diff --git a/%s b/%s\n", path, path)
	if create {
		out.WriteString("new file mode 100644\n")
		fmt.Fprintf(&out, "index %s..%s\n", strings.Repeat("0", 40), blobID(next))
	}
	if create && next == "" {
		return out.String()
	}
	if create {
		out.WriteString("--- /dev/null\n")
	} else {
		fmt.Fprintf(&out, "--- a/%s\n", path)
	}
	fmt.Fprintf(&out, "+++ b/%s\n", path)
	oldLines, newLines := lines(old), lines(next)
	fmt.Fprintf(&out, "@@ -%s +%s @@\n", hunkRange(len(oldLines)), hunkRange(len(newLines)))
	write := func(prefix string, rows []string) {
		for _, line := range rows {
			out.WriteString(prefix)
			out.WriteString(line)
			if !strings.HasSuffix(line, "\n") {
				out.WriteString("\n\\ No newline at end of file\n")
			}
		}
	}
	write("-", oldLines)
	write("+", newLines)
	return out.String()
}
