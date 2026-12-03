package profile

import (
	"strings"
	"testing"
)

func TestRenderSubstitutesKnownPlaceholders(t *testing.T) {
	got, err := Render(`agent --model x --dir {{workdir}} "read {{ prompt_file }}"`, `C:\work\trial`, `C:\logs\prompt.txt`)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if !strings.Contains(got, `C:\work\trial`) || !strings.Contains(got, `C:\logs\prompt.txt`) {
		t.Fatalf("Render = %q", got)
	}
}

func TestRenderRejectsUnknownPlaceholder(t *testing.T) {
	_, err := Render(`agent --prompt {{promt_file}}`, `w`, `p`)
	if err == nil || !strings.Contains(err.Error(), "promt_file") {
		t.Fatalf("Render error = %v, want it to name the typo", err)
	}
}

func TestRenderRejectsEmptyCommand(t *testing.T) {
	if _, err := Render("  ", "w", "p"); err == nil {
		t.Fatal("Render accepted an empty command")
	}
}
