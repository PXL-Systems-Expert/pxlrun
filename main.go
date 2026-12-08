// Command pxlrun runs a load test and registers it at the run service: a start before the tool
// starts, a beat every 5 minutes while it runs, and a stop with the summary when it ends.
//
//	set PXL_RUN_TOKEN to your personal token (never on the command line), or give -env-file .env
//	(a token in that file wins over the environment), then:
//
//	pxlrun -env-file .env -label soak-2h -kind soak -tool locust -csv out/soak -- locust -f locustfile.py --headless --csv out/soak --csv-full-history ...
//	pxlrun -label breakpoint-1 -kind breakpoint -tool gatling -- mvn gatling:test
//	pxlrun -label breakpoint-2 -kind breakpoint -tool k6 -k6-csv out/breakpoint-2.csv -- k6 run --out csv=out/breakpoint-2.csv script.js
//	pxlrun -label custom -kind other -tool other -summary out/summary.json -- ./my-tool
//
// The tool gets the run ID in the environment variable RUN_ID; your test sends it as the header
// X-Run-Id on every request, so the run shows up in your own traces and logs.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const defaultURL = "https://d3th4whvtjw6me.cloudfront.net/"

type config struct {
	url, token           string
	label, kind, tool    string
	commit               string
	csvPrefix, summary   string
	k6CSV                string
	gatlingLive          string
	beatEvery, stopGrace time.Duration
	command              []string
	// commitFromHead is set when the commit came from git rev-parse HEAD, not from -commit.
	commitFromHead bool
	// ceilingEvery and noRate are ceilingEvery and ceilingNoRate; the tests make them shorter.
	ceilingEvery, noRate time.Duration
}

func main() {
	cfg, err := parseFlags(os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "pxlrun:", err)
		os.Exit(2)
	}
	os.Exit(run(cfg))
}

func parseFlags(args []string) (config, error) {
	fs := flag.NewFlagSet("pxlrun", flag.ContinueOnError)
	var c config
	fs.StringVar(&c.label, "label", "", "name of the run, 1-64 of A-Z a-z 0-9 . _ : - (required)")
	fs.StringVar(&c.kind, "kind", "", "the kind of run, see the list below (required)")
	fs.StringVar(&c.tool, "tool", "", "locust, gatling, k6 or other (required)")
	fs.StringVar(&c.commit, "commit", "", "git commit of the system under test (default: git rev-parse HEAD here)")
	fs.StringVar(&c.csvPrefix, "csv", "", "locust: the prefix you pass to locust --csv (required for -tool locust)")
	fs.StringVar(&c.k6CSV, "k6-csv", "", "k6: the file you pass to k6 run --out csv=<file> (required for -tool k6)")
	fs.StringVar(&c.summary, "summary", "", "other: a JSON file with rps, p50, p95, p99, error_rate (and load) that your tool writes")
	fs.StringVar(&c.gatlingLive, "gatling-live", "", "gatling: where the gatling-live-stats fork writes its live statistics (default: a temporary file)")
	fs.DurationVar(&c.beatEvery, "beat", 5*time.Minute, "time between beats")
	fs.DurationVar(&c.stopGrace, "stop-grace", 60*time.Second, "after Ctrl-C, how long the tool gets to finish before it is killed")
	envFile := fs.String("env-file", "", "a .env file to read PXL_RUN_TOKEN and PXL_RUN_URL from; a value in that file wins over the environment")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "Usage: pxlrun [flags] -- <load tool command>")
		fs.PrintDefaults()
		fmt.Fprint(fs.Output(), "\nKinds:\n"+kindList())
	}
	if err := fs.Parse(args); err != nil {
		return c, err
	}
	c.command = fs.Args()
	c.ceilingEvery, c.noRate = ceilingEvery, ceilingNoRate
	fileEnv := map[string]string{}
	if *envFile != "" {
		var err error
		if fileEnv, err = readEnvFile(*envFile, "PXL_RUN_TOKEN", "PXL_RUN_URL"); err != nil {
			return c, fmt.Errorf("-env-file: %w", err)
		}
	}
	// A value in the -env-file wins: each course has its own token, and a token of another course
	// left in the shell must not register this run in that course.
	setting := func(k string) string {
		if v := fileEnv[k]; v != "" {
			return v
		}
		return strings.TrimSpace(os.Getenv(k))
	}
	rawURL := setting("PXL_RUN_URL")
	if rawURL == "" {
		rawURL = defaultURL
	}
	u, err := serviceURL(rawURL)
	if err != nil {
		return c, err
	}
	c.url = u
	c.token = setting("PXL_RUN_TOKEN")
	switch {
	case c.token == "" && *envFile != "":
		return c, fmt.Errorf("PXL_RUN_TOKEN is neither in the environment nor in %s", *envFile)
	case c.token == "":
		return c, errors.New("set PXL_RUN_TOKEN to your personal token, or give -env-file .env")
	case c.label == "" || c.kind == "" || c.tool == "":
		return c, errors.New("-label, -kind and -tool are required")
	case !reLabel.MatchString(c.label):
		return c, errors.New("-label is 1 to 64 of A-Z a-z 0-9 . _ : -")
	case !knownKind(c.kind):
		return c, fmt.Errorf("-kind %q is not a kind; the kinds:\n%s", c.kind, kindList())
	case len(c.command) == 0:
		return c, errors.New("give the load tool command after --")
	case c.tool == "locust" && c.csvPrefix == "":
		return c, errors.New("-tool locust needs -csv <prefix>, the same prefix as locust --csv")
	case c.tool == "k6" && c.k6CSV == "":
		return c, errors.New("-tool k6 needs -k6-csv <file>, the same file as k6 run --out csv=<file>")
	case c.tool == "k6" && strings.HasSuffix(c.k6CSV, ".gz"):
		return c, errors.New("-k6-csv needs a plain CSV file, not .gz: pxlrun reads it while k6 writes it")
	case c.tool == "other" && c.summary == "":
		return c, errors.New("-tool other needs -summary <file>")
	case c.tool != "locust" && c.tool != "gatling" && c.tool != "k6" && c.tool != "other":
		return c, errors.New("-tool is locust, gatling, k6 or other")
	case c.beatEvery < time.Minute:
		return c, errors.New("-beat is at least 1m (the service refuses faster beats)")
	}
	if c.commit == "" {
		out, err := exec.Command("git", "rev-parse", "HEAD").Output()
		if err != nil {
			return c, errors.New("no -commit given and git rev-parse HEAD failed here")
		}
		c.commit = strings.TrimSpace(string(out))
		c.commitFromHead = true
	}
	if !reCommit.MatchString(c.commit) {
		return c, errors.New("-commit is 7 to 40 lower-case hex characters, such as the output of git rev-parse HEAD")
	}
	if err := checkCommand(c); err != nil {
		return c, err
	}
	return c, nil
}

// serviceURL checks PXL_RUN_URL: the token travels with every call, so only https, or plain http
// to this computer itself (a run service started locally for a test).
func serviceURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("PXL_RUN_URL %q is not a URL like https://host/", raw)
	}
	switch {
	case u.Scheme == "https":
	case u.Scheme == "http" && isLoopback(u.Hostname()):
	default:
		return "", fmt.Errorf("PXL_RUN_URL %q: pxlrun sends your token only over https (plain http only to localhost)", raw)
	}
	return strings.TrimRight(u.String(), "/"), nil
}

func isLoopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// newHTTPClient follows no redirect: Go would send X-Run-Token along to wherever it points. A
// redirect comes back as an answer of its own, which post reports and does not retry.
func newHTTPClient() *http.Client {
	return &http.Client{Timeout: 20 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// toolEnv is pxlrun's environment for the load tool, without PXL_RUN_TOKEN: the tool, its
// scripts and their packages never need the token. Windows ignores case in variable names.
func toolEnv(environ []string, id string) []string {
	env := make([]string, 0, len(environ)+2)
	for _, kv := range environ {
		name, _, _ := strings.Cut(kv, "=")
		if strings.EqualFold(name, "PXL_RUN_TOKEN") {
			continue
		}
		env = append(env, kv)
	}
	return append(env, "RUN_ID="+id, "PXL_RUN_ID="+id)
}

// readEnvFile reads the given keys from a .env file: lines KEY=VALUE, optionally after "export ",
// with the value optionally in single or double quotes. Other keys, comments and lines that are
// no assignment (such as the lines of a multi-line private key) are skipped. The values stay in
// pxlrun: they never enter the environment, so the load tool does not get them.
func readEnvFile(path string, keys ...string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	want := map[string]bool{}
	for _, k := range keys {
		want[k] = true
	}
	found := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		line = strings.TrimPrefix(line, "export ")
		name, value, ok := strings.Cut(line, "=")
		if !ok || !want[strings.TrimSpace(name)] {
			continue
		}
		value = strings.TrimSpace(value)
		if len(value) >= 2 && (value[0] == '"' || value[0] == '\'') && value[len(value)-1] == value[0] {
			value = value[1 : len(value)-1]
		}
		found[strings.TrimSpace(name)] = strings.TrimSpace(value)
	}
	return found, nil
}

// client talks to the run service.
type client struct {
	base, token string
	http        *http.Client
	backoff     time.Duration // the first wait before a retry
}

// post sends a request to the run service. It retries network errors, 5xx answers and 429 (the
// service, or AWS in front of it, is busy), with a growing wait that honours Retry-After.
func (cl *client) post(path string, body any, out any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(b)
	bodyHash := hex.EncodeToString(sum[:])
	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if attempt > 0 {
			time.Sleep(cl.wait(attempt, lastErr))
		}
		req, _ := http.NewRequest(http.MethodPost, cl.base+path, bytes.NewReader(b))
		// The service runs behind CloudFront, which signs each call to the service with its own
		// Authorization header and needs the SHA-256 of the body for that: the token goes in X-Run-Token.
		req.Header.Set("X-Run-Token", cl.token)
		req.Header.Set("X-Amz-Content-Sha256", bodyHash)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(CeilingHeader, "1")
		resp, err := cl.http.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
		resp.Body.Close()
		if resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests {
			lastErr = &retryError{status: resp.StatusCode, retryAfter: retryAfter(resp.Header.Get("Retry-After")),
				msg: fmt.Sprintf("%s: HTTP %d %s", path, resp.StatusCode, strings.TrimSpace(string(data)))}
			continue
		}
		if resp.StatusCode >= 300 {
			if resp.StatusCode < 400 {
				return fmt.Errorf("%s: HTTP %d redirect to %q; pxlrun follows no redirect, check PXL_RUN_URL",
					path, resp.StatusCode, resp.Header.Get("Location"))
			}
			return fmt.Errorf("%s: HTTP %d %s", path, resp.StatusCode, strings.TrimSpace(string(data)))
		}
		if out != nil {
			return json.Unmarshal(data, out)
		}
		return nil
	}
	return lastErr
}

// maxAttempts is how often a request is tried: with the waits below, about 2 minutes in all.
const maxAttempts = 6

type retryError struct {
	status     int
	retryAfter time.Duration
	msg        string
}

func (e *retryError) Error() string { return e.msg }

// wait gives the pause before an attempt: 3, 6, 12, 24, 48 seconds, or Retry-After when the
// service asks for longer, at most 60 seconds.
func (cl *client) wait(attempt int, lastErr error) time.Duration {
	d := cl.backoff << (attempt - 1)
	var re *retryError
	if errors.As(lastErr, &re) && re.retryAfter > d {
		d = re.retryAfter
	}
	return min(d, 60*time.Second)
}

func retryAfter(v string) time.Duration {
	if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n > 0 {
		return time.Duration(n) * time.Second
	}
	return 0
}

// source gives the live numbers, the send rate and the summary of the chosen tool.
type source struct {
	live    func() (Numbers, error)
	rate    func() (float64, error)
	summary func(load *float64) (Numbers, error)
}

func sourceFor(c *config) source {
	switch c.tool {
	case "locust":
		return source{live: func() (Numbers, error) { return locustLive(c.csvPrefix) },
			rate:    func() (float64, error) { return locustRate(c.csvPrefix) },
			summary: func(load *float64) (Numbers, error) { return locustSummary(c.csvPrefix, load) }}
	case "gatling":
		return source{live: func() (Numbers, error) { return gatlingLive(c.gatlingLive) },
			rate:    func() (float64, error) { return gatlingRate(c.gatlingLive) },
			summary: func(load *float64) (Numbers, error) { return gatlingSummary(c.gatlingLive, load) }}
	case "k6":
		return source{live: func() (Numbers, error) { return k6Live(c.k6CSV) },
			rate:    func() (float64, error) { return k6Rate(c.k6CSV) },
			summary: func(*float64) (Numbers, error) { return k6Summary(c.k6CSV) }}
	}
	return source{live: func() (Numbers, error) { return Numbers{}, errNoNumbers },
		rate:    func() (float64, error) { return 0, errNoNumbers },
		summary: func(*float64) (Numbers, error) { return jsonSummary(c.summary) }}
}

// tokenProject gives the course of a run token, "rt_<project>_<32 characters>", or "" for another form.
func tokenProject(token string) string {
	const random = 32
	if !strings.HasPrefix(token, "rt_") || len(token) < len("rt_")+2+random || token[len(token)-random-1] != '_' {
		return ""
	}
	return token[len("rt_") : len(token)-random-1]
}

func run(c config) int {
	if p := tokenProject(c.token); p != "" {
		fmt.Fprintf(os.Stderr, "pxlrun: this run registers in the course of your token: %s\n", p)
	}
	cl := &client{base: c.url, token: c.token, http: newHTTPClient(), backoff: 3 * time.Second}
	if c.tool == "gatling" && c.gatlingLive == "" {
		dir, err := os.MkdirTemp("", "pxlrun-gatling-")
		if err != nil {
			fmt.Fprintln(os.Stderr, "pxlrun:", err)
			return 1
		}
		c.gatlingLive = filepath.Join(dir, "live.json")
	}
	src := sourceFor(&c)
	if c.commitFromHead && dirtyTree() {
		fmt.Fprintf(os.Stderr, "pxlrun: warning: the run registers commit %s, but your working tree has changes that are not committed\n", c.commit[:min(10, len(c.commit))])
	}

	var started struct {
		RunID   string   `json:"run_id"`
		Ceiling *Ceiling `json:"ceiling"`
	}
	if err := cl.post("/runs", map[string]string{"label": c.label, "tool": c.tool, "kind": c.kind, "commit": c.commit}, &started); err != nil {
		fmt.Fprintln(os.Stderr, "pxlrun: could not register the start, the tool does not run:", err)
		return 1
	}
	id := started.RunID
	fmt.Fprintf(os.Stderr, "pxlrun: run %s registered; RUN_ID=%s, send it as the header X-Run-Id\n", id, id)
	ceiling := started.Ceiling
	if !ceiling.active() {
		ceiling = nil
	} else {
		fmt.Fprintf(os.Stderr, "pxlrun: the ceiling of this project: %s; pxlrun stops the tool above it\n", ceiling)
	}

	cmd := exec.Command(c.command[0], c.command[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Env = toolEnv(os.Environ(), id)
	if c.tool == "gatling" {
		cmd.Env = append(cmd.Env, "GATLING_LIVE_STATS_FILE="+c.gatlingLive)
	}
	if ceiling != nil {
		prepareTree(cmd)
	}
	if err := cmd.Start(); err != nil {
		fmt.Fprintln(os.Stderr, "pxlrun: could not start the tool:", err)
		return 1 // the run gets no stop and ends as aborted after the grace time
	}
	start := time.Now()
	var tr *tree
	if ceiling != nil {
		var err error
		if tr, err = newTree(cmd); err != nil {
			_ = cmd.Process.Kill()
			fmt.Fprintln(os.Stderr, "pxlrun: could not watch the tool for the ceiling, so it does not run:", err)
			return 1
		}
		defer tr.close()
	}

	// Ctrl-C reaches the tool directly (same console), or through pxlrun when the tool runs in a
	// process group of its own; pxlrun stays alive to send the stop.
	interrupts := make(chan os.Signal, 2)
	signal.Notify(interrupts, os.Interrupt)
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	ticker := time.NewTicker(c.beatEvery)
	defer ticker.Stop()
	var checks <-chan time.Time
	var g *guard
	if ceiling != nil {
		g = newGuard(*ceiling, start)
		g.noRate = c.noRate
		t := time.NewTicker(c.ceilingEvery)
		defer t.Stop()
		checks = t.C
	}
	var maxLoad *float64
	var waitErr error
	var tripped string
loop:
	for {
		select {
		case waitErr = <-done:
			break loop
		case <-interrupts:
			if tr != nil {
				tr.interrupt()
			}
			fmt.Fprintf(os.Stderr, "pxlrun: interrupted; waiting up to %s for the tool to finish its report\n", c.stopGrace)
			select {
			case waitErr = <-done:
			case <-time.After(c.stopGrace):
				if tr != nil {
					_ = tr.kill()
				} else {
					_ = cmd.Process.Kill()
				}
				waitErr = <-done
			}
			break loop
		case now := <-checks:
			rate, err := src.rate()
			why, msg := g.check(now, rate, err == nil)
			if why == "" {
				continue
			}
			fmt.Fprintf(os.Stderr, "pxlrun: ceiling: %s; pxlrun stops the tool\n", msg)
			tripped = why
			if err := tr.kill(); err != nil {
				fmt.Fprintln(os.Stderr, "pxlrun: could not stop the tool, stop it yourself:", err)
			}
			waitErr = <-done
			break loop
		case <-ticker.C:
			n, err := src.live()
			body := any(map[string]any{})
			if err == nil && n.complete() {
				body = n
				if n.Load != nil && (maxLoad == nil || *n.Load > *maxLoad) {
					maxLoad = f(*n.Load)
				}
			} else if err != nil && !errors.Is(err, errNoNumbers) {
				fmt.Fprintln(os.Stderr, "pxlrun: live numbers:", err)
			}
			if err := cl.post("/runs/"+id+"/beat", body, nil); err != nil {
				fmt.Fprintln(os.Stderr, "pxlrun: beat not registered:", err)
			}
		}
	}

	code := exitCode(waitErr)
	// What pxlrun itself returns: the tool's exit code, or ceilingExit when the ceiling stopped it
	// (a killed tool has no exit code of its own worth passing on).
	ret := code
	if tripped != "" {
		ret = ceilingExit
	}
	sum, err := src.summary(maxLoad)
	if err != nil {
		fmt.Fprintln(os.Stderr, "pxlrun: no summary from the tool, so no stop; the run ends as aborted:", err)
		return ret
	}
	stop := struct {
		Numbers
		ExitCode int `json:"exit_code"`
		// Ceiling says why the ceiling stopped the tool; only a service that sent a ceiling gets it.
		Ceiling string `json:"ceiling,omitempty"`
	}{sum, code, tripped}
	if err := cl.post("/runs/"+id+"/stop", stop, nil); err != nil {
		fmt.Fprintln(os.Stderr, "pxlrun: stop not registered:", err)
		return ret
	}
	if tripped != "" {
		fmt.Fprintf(os.Stderr, "pxlrun: run %s stopped by the ceiling (%s) and registered\n", id, tripped)
		return ret
	}
	fmt.Fprintf(os.Stderr, "pxlrun: run %s stopped and registered (exit code %d)\n", id, code)
	if took := time.Since(start); c.kind == "soak" && took < soakMinimum {
		fmt.Fprintf(os.Stderr, "pxlrun: warning: this soak run took %s; a soak test in Systems Expert lasts at least %s\n", took.Round(time.Second), soakMinimum)
	}
	return ret
}

// ceilingExit is pxlrun's exit code when the ceiling stopped the tool.
const ceilingExit = 3

func exitCode(err error) int {
	if err == nil {
		return 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	return 1
}
