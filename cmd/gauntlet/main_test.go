package main

import (
	"flag"
	"reflect"
	"testing"
)

func TestReorderFlagsAcceptsSuiteBeforeFlags(t *testing.T) {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.String("config", "gauntlet.yaml", "")
	fs.Int("trials", 0, "")
	fs.Bool("strict", false, "")

	cases := []struct {
		in   []string
		want []string
	}{
		{[]string{"smoke", "--trials", "1"}, []string{"--trials", "1", "smoke"}},
		{[]string{"--trials", "1", "smoke"}, []string{"--trials", "1", "smoke"}},
		{[]string{"smoke", "--strict"}, []string{"--strict", "smoke"}},
		{[]string{"smoke", "--config", "x.yaml", "--strict", "--trials", "2"}, []string{"--config", "x.yaml", "--strict", "--trials", "2", "smoke"}},
	}
	for _, c := range cases {
		if got := reorderFlags(fs, c.in); !reflect.DeepEqual(got, c.want) {
			t.Errorf("reorderFlags(%v) = %v, want %v", c.in, got, c.want)
		}
	}
}

func TestReorderFlagsLetsParseSucceedInDocumentedOrder(t *testing.T) {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	trials := fs.Int("trials", 0, "")
	if err := fs.Parse(reorderFlags(fs, []string{"smoke", "--trials", "3"})); err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if fs.NArg() != 1 || fs.Arg(0) != "smoke" || *trials != 3 {
		t.Fatalf("NArg=%d arg0=%q trials=%d", fs.NArg(), fs.Arg(0), *trials)
	}
}
