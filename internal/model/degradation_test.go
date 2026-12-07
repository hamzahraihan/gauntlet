package model

import "testing"

func TestParseBytes(t *testing.T) {
	cases := map[string]int64{
		"1048576":  1048576,
		"1048576B": 1048576,
		"512KiB":   512 << 10,
		"48GiB":    48 << 30,
		"48GiB ":   48 << 30,
		" 48 gib":  48 << 30,
		"2GiB":     2 << 30,
		"1500MB":   1500 * 1000 * 1000,
		"1024KB":   1024 * 1000,
		"10KiB":    10 << 10,
	}
	for in, want := range cases {
		got, err := ParseBytes(in)
		if err != nil {
			t.Errorf("ParseBytes(%q): %v", in, err)
			continue
		}
		if got != want {
			t.Errorf("ParseBytes(%q) = %d, want %d", in, got, want)
		}
	}
}

// Anything ambiguous or unrepresentable is an error, never a silent zero: a
// budget that quietly becomes "unlimited" is the failure this guards against.
func TestParseBytesRejectsBadSizes(t *testing.T) {
	for _, in := range []string{"", "  ", "48.5GiB", "GiB", "-1GiB", "abc", "12XiB", "9999999999999999999GB"} {
		if got, err := ParseBytes(in); err == nil {
			t.Errorf("ParseBytes(%q) = %d, want error", in, got)
		}
	}
}

func TestFormatBytes(t *testing.T) {
	cases := map[int64]string{
		48 << 30:   "48GiB",
		2 << 30:    "2GiB",
		512 << 20:  "512MiB",
		1536 << 20: "1.5GiB",
		1024:       "1KiB",
		999:        "999B",
		0:          "0B",
	}
	for in, want := range cases {
		if got := FormatBytes(in); got != want {
			t.Errorf("FormatBytes(%d) = %q, want %q", in, got, want)
		}
	}
}

// Round-tripping is the property that matters: a budget written as a flag, then
// shown in a report, must mean the same number of bytes.
func TestParseBytesRoundTripsThroughFormat(t *testing.T) {
	for _, in := range []string{"48GiB", "2GiB", "512MiB", "1KiB"} {
		n, err := ParseBytes(in)
		if err != nil {
			t.Fatalf("ParseBytes(%q): %v", in, err)
		}
		if got := FormatBytes(n); got != in {
			t.Errorf("round trip %q -> %d -> %q", in, n, got)
		}
	}
}
