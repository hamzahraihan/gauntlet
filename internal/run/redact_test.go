package run

import "testing"

func TestRedactRepoStripsCredentials(t *testing.T) {
	cases := map[string]string{
		"https://token@github.com/owner/repo":   "https://github.com/owner/repo",
		"https://user:pass@example.com/o/r.git": "https://example.com/o/r.git",
		"https://github.com/owner/repo":         "https://github.com/owner/repo",
		`C:\repos\local`:                        `C:\repos\local`,
	}
	for in, want := range cases {
		if got := redactRepo(in); got != want {
			t.Errorf("redactRepo(%q) = %q, want %q", in, got, want)
		}
	}
}
