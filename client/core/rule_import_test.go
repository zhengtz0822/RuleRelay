package main

import (
	"slices"
	"strings"
	"testing"
)

func TestParseRuleImport(t *testing.T) {
	const entries = `[
		{"host":"*.EXAMPLE.test.","port":443,"action":"relay"},
		{"host":"2001:0db8::1","action":"block"},
		{"host":"login.example.test","port":0,"action":"direct"}
	]`
	want := []rule{
		{Host: "*.example.test", Port: 443, Action: relay},
		{Host: "2001:db8::1", Action: block},
		{Host: "login.example.test", Action: direct},
	}
	for _, text := range []string{entries, "\ufeff \n" + `{"defaultAction":"block","listen":"unused","rules":` + entries + `}`} {
		got, err := parseRuleImport([]byte(text))
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("parseRuleImport = %+v, %v; want %+v", got, err, want)
		}
	}

	for _, test := range []struct {
		input   string
		message string
	}{
		{`{"rules":[]}`, "expected at least one rule"},
		{`[{"host":"ok.test","action":"relay"},{"host":"bad.test","port":65536,"action":"relay"}]`, "rule 2"},
		{`[{"host":"ok.test","ports":80,"action":"relay"}]`, "unknown field"},
		{`[{"host":"*.127.0.0.1","action":"relay"}]`, "wildcard requires a DNS suffix"},
		{`[{"host":"ok.test","action":"unknown"}]`, "action must be relay, direct or block"},
		{`[{"host":"ok.test","action":"relay"}] {}`, "invalid character"},
	} {
		got, err := parseRuleImport([]byte(test.input))
		if got != nil || err == nil || !strings.Contains(err.Error(), test.message) {
			t.Fatalf("invalid input %s returned %+v, %v; want no rules and %q", test.input, got, err, test.message)
		}
	}
}
