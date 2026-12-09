package trace

import (
	"fmt"
	"sort"
	"strings"
	"time"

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
	return b.String()
}
