package main

import (
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// kindHelp lists the kinds with their meaning: the load test types of the k6 docs, the runs before
// and after a change, and the continuous traffic. limit and other stay for PXL Relay and older runs.
var kindHelp = [][2]string{
	{"smoke", "a first short run: do your system and your test script work"},
	{"average", "the normal load"},
	{"stress", "a load above the normal load"},
	{"spike", "a sudden, short peak, and the recovery after it"},
	{"soak", "hours at a steady load"},
	{"breakpoint", "raise the load until the system stops meeting its targets: the limit"},
	{"compare", "the runs before and after a change, at the same load"},
	{"continuous", "the continuous synthetic traffic"},
	{"limit", "the older name of breakpoint"},
	{"other", "any other run"},
}

func knownKind(k string) bool {
	for _, h := range kindHelp {
		if h[0] == k {
			return true
		}
	}
	return false
}

func kindList() string {
	var b strings.Builder
	for _, h := range kindHelp {
		fmt.Fprintf(&b, "  %-11s %s\n", h[0], h[1])
	}
	return b.String()
}

// The same rules as the run service, checked before anything starts.
var (
	reLabel  = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,64}$`)
	reCommit = regexp.MustCompile(`^[0-9a-f]{7,40}$`)
)

// fullHistoryKinds need Locust's --csv-full-history: without it the percentiles of the history are
// those of the whole run so far. A continuous run must not have it: the history grows without end.
var fullHistoryKinds = map[string]bool{"breakpoint": true, "soak": true, "compare": true}

// soakMinimum is how long a soak test lasts at least in Systems Expert.
const soakMinimum = 2 * time.Hour

// argValue finds a flag in the command, as "--flag value" or "--flag=value", under any of names.
func argValue(cmd []string, names ...string) (string, bool) {
	for i, a := range cmd {
		for _, n := range names {
			if a == n && i+1 < len(cmd) {
				return cmd[i+1], true
			}
			if v, ok := strings.CutPrefix(a, n+"="); ok {
				return v, true
			}
		}
	}
	return "", false
}

func hasArg(cmd []string, name string) bool {
	for _, a := range cmd {
		if a == name {
			return true
		}
	}
	return false
}

// runsTool says whether the command starts the tool itself, so its flags are on the command line
// (and not in a script, a Makefile or a config file that pxlrun cannot see).
func runsTool(cmd []string, tool string) bool {
	if len(cmd) == 0 {
		return false
	}
	base := strings.TrimSuffix(strings.ToLower(filepath.Base(cmd[0])), ".exe")
	if base == tool {
		return true
	}
	// python -m locust
	for i, a := range cmd[:len(cmd)-1] {
		if a == "-m" && cmd[i+1] == tool {
			return true
		}
	}
	return false
}

// k6CSVOut gives the file of k6's CSV output in the command: --out csv=FILE, -o csv=FILE, or
// csv=file_name=FILE,save_interval=... (fileName in older k6).
func k6CSVOut(cmd []string) (string, bool) {
	for i, a := range cmd {
		var v string
		switch {
		case (a == "--out" || a == "-o") && i+1 < len(cmd):
			v = cmd[i+1]
		case strings.HasPrefix(a, "--out="):
			v = strings.TrimPrefix(a, "--out=")
		case strings.HasPrefix(a, "-o="):
			v = strings.TrimPrefix(a, "-o=")
		default:
			continue
		}
		rest, ok := strings.CutPrefix(v, "csv=")
		if !ok {
			continue
		}
		for _, opt := range strings.Split(rest, ",") {
			if f, ok := strings.CutPrefix(opt, "file_name="); ok {
				return f, true
			}
			if f, ok := strings.CutPrefix(opt, "fileName="); ok {
				return f, true
			}
		}
		return strings.Split(rest, ",")[0], true
	}
	return "", false
}

func samePath(a, b string) bool { return filepath.Clean(a) == filepath.Clean(b) }

// checkCommand refuses a run whose flags do not match the load tool's command: such a run would
// start and register, and end without numbers or a summary.
func checkCommand(c config) error {
	switch c.tool {
	case "locust":
		prefix, found := argValue(c.command, "--csv")
		switch {
		case found && !samePath(prefix, c.csvPrefix):
			return fmt.Errorf("-csv %s and locust --csv %s differ: give both the same prefix", c.csvPrefix, prefix)
		case !found && runsTool(c.command, "locust"):
			return fmt.Errorf("the locust command has no --csv %s: pxlrun reads its numbers from those files", c.csvPrefix)
		case !found:
			return nil // a script or a config file: pxlrun cannot see the flags
		}
		full := hasArg(c.command, "--csv-full-history")
		if fullHistoryKinds[c.kind] && !full {
			return fmt.Errorf("-kind %s with locust needs --csv-full-history: without it the percentiles of the history are those of the whole run so far", c.kind)
		}
		if c.kind == "continuous" && full {
			return errors.New("-kind continuous with locust must not have --csv-full-history: that history grows without end")
		}
	case "k6":
		file, found := k6CSVOut(c.command)
		switch {
		case found && !samePath(file, c.k6CSV):
			return fmt.Errorf("-k6-csv %s and k6 --out csv=%s differ: give both the same file", c.k6CSV, file)
		case !found && runsTool(c.command, "k6"):
			return fmt.Errorf("the k6 command has no --out csv=%s: pxlrun reads its numbers from that file", c.k6CSV)
		}
	}
	return nil
}

// dirtyTree says whether the working tree has changes that are not committed, so the registered
// commit is not exactly what runs. Outside a git repository it says nothing.
func dirtyTree() bool {
	out, err := exec.Command("git", "status", "--porcelain").Output()
	return err == nil && len(strings.TrimSpace(string(out))) > 0
}
