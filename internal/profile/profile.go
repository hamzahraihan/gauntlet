// Package profile renders a profile's command template.
package profile

import (
	"fmt"
	"regexp"
	"strings"
)

var placeholder = regexp.MustCompile(`\{\{\s*([a-zA-Z0-9_.-]+)\s*\}\}`)

// Render substitutes the known placeholders and rejects any other, so a typo
// like {{promt_file}} fails loudly instead of reaching the shell.
func Render(template, workdir, promptFile string) (string, error) {
	values := map[string]string{
		"workdir":     workdir,
		"prompt_file": promptFile,
	}
	var unknown []string
	out := placeholder.ReplaceAllStringFunc(template, func(m string) string {
		name := strings.TrimSpace(placeholder.FindStringSubmatch(m)[1])
		v, ok := values[name]
		if !ok {
			unknown = append(unknown, name)
			return m
		}
		return v
	})
	if len(unknown) > 0 {
		return "", fmt.Errorf("unknown placeholder(s): %s; known are workdir, prompt_file", strings.Join(unknown, ", "))
	}
	if strings.TrimSpace(out) == "" {
		return "", fmt.Errorf("empty command")
	}
	return out, nil
}
