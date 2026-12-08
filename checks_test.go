package main

import (
	"strings"
	"testing"
)

func TestCheckCommand(t *testing.T) {
	cases := []struct {
		name, tool, kind, csv, k6 string
		cmd                       []string
		want                      string // a part of the error, or "" for no error
	}{
		{"locust ok", "locust", "breakpoint", "out/b1", "", []string{"locust", "-f", "l.py", "--csv", "out/b1", "--csv-full-history"}, ""},
		{"locust csv= form", "locust", "soak", "out/s", "", []string{"locust", "--csv=out/s", "--csv-full-history"}, ""},
		{"locust other prefix", "locust", "breakpoint", "out/b1", "", []string{"locust", "--csv", "out/b2", "--csv-full-history"}, "differ"},
		{"locust no csv", "locust", "smoke", "out/x", "", []string{"locust", "-f", "l.py"}, "has no --csv"},
		{"python -m locust no csv", "locust", "smoke", "out/x", "", []string{"python", "-m", "locust", "-f", "l.py"}, "has no --csv"},
		{"locust in a script", "locust", "breakpoint", "out/x", "", []string{"./run.sh"}, ""},
		{"breakpoint without full history", "locust", "breakpoint", "out/b", "", []string{"locust", "--csv", "out/b"}, "--csv-full-history"},
		{"compare without full history", "locust", "compare", "out/c", "", []string{"locust", "--csv", "out/c"}, "--csv-full-history"},
		{"smoke without full history", "locust", "smoke", "out/s", "", []string{"locust", "--csv", "out/s"}, ""},
		{"limit without full history (PXL Relay)", "locust", "limit", "out/l", "", []string{"locust", "--csv", "out/l"}, ""},
		{"continuous with full history", "locust", "continuous", "out/c", "", []string{"locust", "--csv", "out/c", "--csv-full-history"}, "grows without end"},
		{"continuous ok", "locust", "continuous", "out/c", "", []string{"locust", "--csv", "out/c"}, ""},
		{"k6 ok", "k6", "breakpoint", "", "out/b.csv", []string{"k6", "run", "--out", "csv=out/b.csv", "s.js"}, ""},
		{"k6 -o", "k6", "breakpoint", "", "out/b.csv", []string{"k6", "run", "-o", "csv=out/b.csv", "s.js"}, ""},
		{"k6 file_name option", "k6", "breakpoint", "", "out/b.csv", []string{"k6", "run", "--out", "csv=file_name=out/b.csv,save_interval=4s", "s.js"}, ""},
		{"k6 other file", "k6", "breakpoint", "", "out/b.csv", []string{"k6", "run", "--out", "csv=out/c.csv", "s.js"}, "differ"},
		{"k6 no out", "k6", "breakpoint", "", "out/b.csv", []string{"k6", "run", "s.js"}, "has no --out csv="},
		{"k6 in docker", "k6", "breakpoint", "", "out/b.csv", []string{"docker", "run", "grafana/k6", "run", "s.js"}, ""},
		{"gatling", "gatling", "breakpoint", "", "", []string{"mvn", "gatling:test"}, ""},
	}
	for _, tc := range cases {
		err := checkCommand(config{tool: tc.tool, kind: tc.kind, csvPrefix: tc.csv, k6CSV: tc.k6, command: tc.cmd})
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("%s: %v", tc.name, err)
		case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
			t.Errorf("%s: %v, want an error with %q", tc.name, err, tc.want)
		}
	}
}

func TestParseFlagsKindLabelCommit(t *testing.T) {
	t.Setenv("PXL_RUN_TOKEN", "rt_x")
	base := func(label, kind, commit string) []string {
		return []string{"-label", label, "-kind", kind, "-tool", "gatling", "-commit", commit, "--", "mvn", "gatling:test"}
	}
	for _, k := range []string{"smoke", "average", "stress", "spike", "soak", "breakpoint", "compare", "continuous", "limit", "other"} {
		if _, err := parseFlags(base("a", k, "abcdef0")); err != nil {
			t.Fatalf("kind %s: %v", k, err)
		}
	}
	for _, tc := range []struct{ label, kind, commit, want string }{
		{"a", "load", "abcdef0", "is not a kind"},
		{"with space", "smoke", "abcdef0", "-label"},
		{"a", "smoke", "ABCDEF0", "-commit"},
		{"a", "smoke", "abc", "-commit"},
	} {
		if _, err := parseFlags(base(tc.label, tc.kind, tc.commit)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%v: %v, want %q", tc, err, tc.want)
		}
	}
}
