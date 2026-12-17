package trace

import (
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hamzahraihan/gauntlet/internal/model"
)

// Render draws spans as an indented tree, one line per span with its duration,
// status and attributes. Children follow their parent; spans whose parent was
// not recorded become roots, so a partial trace still prints completely.
func Render(spans []model.Span) string {
	if len(spans) == 0 {
		return ""
	}
	known := make(map[string]bool, len(spans))
	for _, s := range spans {
		known[s.SpanID] = true
	}
	children := make(map[string][]model.Span, len(spans))
	var roots []model.Span
	for _, s := range spans {
		if s.ParentID == "" || !known[s.ParentID] {
			roots = append(roots, s)
			continue
		}
		children[s.ParentID] = append(children[s.ParentID], s)
	}
	byStart := func(list []model.Span) {
		sort.Slice(list, func(i, j int) bool {
			if !list[i].Start.Equal(list[j].Start) {
				return list[i].Start.Before(list[j].Start)
			}
			return list[i].SpanID < list[j].SpanID
		})
	}
	byStart(roots)
	for id := range children {
		byStart(children[id])
	}

	var out strings.Builder
	var walk func(line, prefix string, s model.Span)
	walk = func(line, prefix string, s model.Span) {
		fmt.Fprintln(&out, line)
		kids := children[s.SpanID]
		for i, k := range kids {
			last := i == len(kids)-1
			connector, next := "├─ ", prefix+"│  "
			if last {
				connector, next = "└─ ", prefix+"   "
			}
			walk(prefix+connector+spanLine(k), next, k)
		}
	}
	for _, root := range roots {
		walk(spanLine(root), "", root)
	}
	return out.String()
}

// spanLine is one span as a single line: name, duration, status when it is
// not the default, then attributes in sorted order.
func spanLine(s model.Span) string {
	var b strings.Builder
	b.WriteString(s.Name)
	if d := s.Duration(); d > 0 {
		fmt.Fprintf(&b, "  %s", d.Round(time.Millisecond))
	}
	if s.Status != "" && s.Status != "Unset" {
		fmt.Fprintf(&b, "  [%s]", s.Status)
	}
	keys := make([]string, 0, len(s.Attributes))
	for k := range s.Attributes {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(&b, "  %s=%s", k, s.Attributes[k])
	}
	// Names, statuses and attribute values are agent-controlled (a tampered
	// trial's reason embeds protected file names), so strip terminal control
	// sequences before the line reaches the operator's terminal.
	return sanitizeText(b.String())
}

// sanitizeText strips ANSI escape sequences and C0/C1 control characters
// (except newline and tab) from untrusted span text. It mirrors the TUI's
// sanitizeText so `gauntlet trace` output cannot drive the terminal. Plain
// text passes through unchanged.
func sanitizeText(s string) string {
	s = strings.ToValidUTF8(s, "")
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		c := s[i]
		if c == 0x1b {
			if i+1 >= len(s) {
				break
			}
			switch s[i+1] {
			case '[': // CSI: consume up to and including the final byte.
				j := i + 2
				for j < len(s) && !(s[j] >= 0x40 && s[j] <= 0x7e) {
					j++
				}
				i = j + 1
			case ']': // OSC: consume up to BEL or ESC \.
				j := i + 2
				for j < len(s) {
					if s[j] == 0x07 {
						j++
						break
					}
					if s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\' {
						j += 2
						break
					}
					j++
				}
				i = j
			default: // Two-character escape.
				i += 2
			}
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if (r < 0x20 && r != '\n' && r != '\t') || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			i += size
			continue
		}
		b.WriteString(s[i : i+size])
		i += size
	}
	return b.String()
}
