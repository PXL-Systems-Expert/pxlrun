package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)

// at gives the moment of the n-th reading after the start.
func at(n int) time.Time { return t0.Add(time.Duration(n) * ceilingEvery) }

func TestGuardRateNeedsSixReadingsInARow(t *testing.T) {
	g := newGuard(Ceiling{MaxRPS: 20, MaxMinutes: 65}, t0)
	n := 0
	read := func(rate float64) string {
		n++
		why, _ := g.check(at(n), rate, true)
		return why
	}
	// Noise around the maximum: exactly 20/s is not above it.
	for _, r := range []float64{19.6, 20, 20.4, 19.9, 20} {
		if why := read(r); why != "" {
			t.Fatalf("noise around 20/s stopped the run: %s", why)
		}
	}
	// Five readings above, then one under: the count starts again.
	for i := 0; i < 5; i++ {
		if why := read(40); why != "" {
			t.Fatalf("stopped after %d readings above", i+1)
		}
	}
	if why := read(15); why != "" {
		t.Fatalf("a reading under the maximum stopped the run: %s", why)
	}
	for i := 1; i < ceilingOverReadings; i++ {
		if why := read(21); why != "" {
			t.Fatalf("stopped after %d readings above", i)
		}
	}
	if why := read(21); why != tripRate {
		t.Fatalf("six readings above in a row (30 s): %q, want %q", why, tripRate)
	}
}

func TestGuardMissedReadingDoesNotResetTheCount(t *testing.T) {
	g := newGuard(Ceiling{MaxRPS: 20}, t0)
	for i := 1; i <= 5; i++ {
		g.check(at(i), 30, true)
	}
	if why, _ := g.check(at(6), 0, false); why != "" {
		t.Fatalf("one unreadable reading stopped the run: %s", why)
	}
	if why, _ := g.check(at(7), 30, true); why != tripRate {
		t.Fatalf("the sixth reading above, after a missed one: %q", why)
	}
}

func TestGuardDuration(t *testing.T) {
	g := newGuard(Ceiling{MaxRPS: 20, MaxMinutes: 65}, t0)
	if why, _ := g.check(t0.Add(64*time.Minute+59*time.Second), 10, true); why != "" {
		t.Fatalf("stopped before 65 minutes: %s", why)
	}
	why, msg := g.check(t0.Add(65*time.Minute), 10, true)
	if why != tripDuration || !strings.Contains(msg, "65 minutes") {
		t.Fatalf("at 65 minutes: %q %q", why, msg)
	}
	// A duration alone, without a maximum rate.
	g = newGuard(Ceiling{MaxMinutes: 1}, t0)
	if why, _ := g.check(t0.Add(time.Minute), 0, false); why != tripDuration {
		t.Fatalf("duration without a rate: %q", why)
	}
}

func TestGuardNoRate(t *testing.T) {
	g := newGuard(Ceiling{MaxRPS: 20}, t0)
	if why, _ := g.check(t0.Add(55*time.Second), 0, false); why != "" {
		t.Fatalf("stopped within 60 s of the start: %s", why)
	}
	why, msg := g.check(t0.Add(60*time.Second), 0, false)
	if why != tripNoRate || !strings.Contains(msg, "gatling-live-stats") {
		t.Fatalf("no rate for 60 s after the start: %q %q", why, msg)
	}
	// A rate that stops coming during the run.
	g = newGuard(Ceiling{MaxRPS: 20}, t0)
	g.check(t0.Add(10*time.Second), 5, true)
	if why, _ := g.check(t0.Add(65*time.Second), 0, false); why != "" {
		t.Fatalf("stopped 55 s after the last rate: %s", why)
	}
	if why, _ := g.check(t0.Add(70*time.Second), 0, false); why != tripNoRate {
		t.Fatalf("60 s after the last rate: %q", why)
	}
	// Without a maximum rate, a tool without a rate runs on.
	g = newGuard(Ceiling{MaxMinutes: 65}, t0)
	if why, _ := g.check(t0.Add(10*time.Minute), 0, false); why != "" {
		t.Fatalf("no rate stopped a run without a maximum rate: %s", why)
	}
}

func TestCeilingActive(t *testing.T) {
	var none *Ceiling
	if none.active() || (&Ceiling{}).active() || !(&Ceiling{MaxRPS: 20}).active() || !(&Ceiling{MaxMinutes: 65}).active() {
		t.Fatal("active")
	}
	if s := (&Ceiling{MaxRPS: 20, MaxMinutes: 65}).String(); s != "at most 20 requests/s, at most 65 minutes" {
		t.Fatalf("String: %q", s)
	}
}

func historyRow(ts int, rps float64) string {
	return fmt.Sprintf("%d,20,,Aggregated,%f,0.000000,40,55,60,70,110,150,300,400,800,900,950,7200,72,40,52.1,3,950,512\n", ts, rps)
}

func TestLocustRate(t *testing.T) {
	dir := t.TempDir()
	prefix := filepath.Join(dir, "run")
	if _, err := locustRate(prefix); !errors.Is(err, errNoNumbers) {
		t.Fatalf("no file: %v", err)
	}
	header := historyCSV[:strings.IndexByte(historyCSV, '\n')+1]
	write(t, dir, "run_stats_history.csv", header)
	if _, err := locustRate(prefix); !errors.Is(err, errNoNumbers) {
		t.Fatalf("only the header: %v", err)
	}
	// Before the first request the rate is 0, and readable, even though the percentiles are N/A.
	write(t, dir, "run_stats_history.csv", historyCSV)
	if r, err := locustRate(prefix); err != nil || r != 120 {
		t.Fatalf("last row: %v %v", r, err)
	}
	write(t, dir, "run_stats_history.csv", header+"1764000000,0,,Aggregated,0.000000,0.000000,N/A,N/A,N/A,N/A,N/A,N/A,N/A,N/A,N/A,N/A,N/A,0,0,0,0,0,0,0\n")
	if r, err := locustRate(prefix); err != nil || r != 0 {
		t.Fatalf("no requests yet: %v %v", r, err)
	}
	// A long run with --csv-full-history: more than locustTail, rows per request name, and a last
	// row that Locust is still writing ("12" of "120.000000"), which must not count.
	var b strings.Builder
	b.WriteString(header)
	for ts := 0; b.Len() < 3*locustTail; ts++ {
		fmt.Fprintf(&b, "%d,20,POST,/orders,9.000000,0.000000,40,55,60,70,110,150,300,400,800,900,950,7200,72,40,52.1,3,950,512\n", ts)
		b.WriteString(historyRow(ts, 18.5))
	}
	b.WriteString("1764009999,20,,Aggregated,12")
	write(t, dir, "run_stats_history.csv", b.String())
	if r, err := locustRate(prefix); err != nil || r != 18.5 {
		t.Fatalf("tail of a long file: %v %v", r, err)
	}
}

func TestK6Rate(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "k6.csv")
	if _, err := k6Rate(path); !errors.Is(err, errNoNumbers) {
		t.Fatalf("no file: %v", err)
	}
	var b strings.Builder
	b.WriteString(k6CSVHeader)
	// Seconds 100 to 109 with only vus: no requests ended yet, a rate of 0.
	for ts := 100; ts < 110; ts++ {
		fmt.Fprintf(&b, "vus,%d,5.000000,,,,,,,,,,,,,,\n", ts)
	}
	write(t, dir, "k6.csv", b.String())
	if r, err := k6Rate(path); err != nil || r != 0 {
		t.Fatalf("no requests: %v %v", r, err)
	}
	// Seconds 110 to 129, 25 requests a second; second 130 is still filling.
	for ts := 110; ts < 130; ts++ {
		for i := 0; i < 25; i++ {
			b.WriteString(k6Rows(ts, 20, 0))
		}
	}
	b.WriteString(k6Rows(130, 20, 0))
	write(t, dir, "k6.csv", b.String())
	if r, err := k6Rate(path); err != nil || r != 25 {
		t.Fatalf("25/s: %v %v", r, err)
	}
}

func TestGatlingRate(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "live.json")
	if _, err := gatlingRate(path); !errors.Is(err, errNoNumbers) {
		t.Fatalf("no file: %v", err)
	}
	write(t, dir, "live.json", gatlingLiveJSON(0, 0))
	if r, err := gatlingRate(path); err != nil || r != 0 {
		t.Fatalf("empty window: %v %v", r, err)
	}
	write(t, dir, "live.json", gatlingLiveJSON(150, 30))
	if r, err := gatlingRate(path); err != nil || r != 30 {
		t.Fatalf("30/s: %v %v", r, err)
	}
}

// gatlingLiveJSON is a live statistics file of the fork with a window of 5 s.
func gatlingLiveJSON(requests int, rps float64) string {
	pct := "null"
	if requests > 0 {
		pct = "40"
	}
	return fmt.Sprintf(`{"format":1,"active_users":10,"complete":false,`+
		`"window":{"seconds":5,"requests":%d,"rps":%g,"error_rate":0,"p50":%s,"p95":%s,"p99":%s},`+
		`"total":{"seconds":60,"requests":600,"rps":10,"error_rate":0.01,"p50":40,"p95":150,"p99":400}}`, requests, rps, pct, pct, pct)
}

// ---- helper processes: the test binary started again as a load tool ----------------------

const helperEnv = "PXLRUN_TEST_HELPER"

// TestHelperProcess is not a test: it is the load tool of the tests below, chosen by helperEnv.
func TestHelperProcess(t *testing.T) {
	mode := os.Getenv(helperEnv)
	if mode == "" {
		t.Skip("only a helper process")
	}
	switch {
	case mode == "exit0":
		os.Exit(0)
	case mode == "env":
		// Exit 0 only when the token stayed with pxlrun and the run ID arrived.
		if _, ok := os.LookupEnv("PXL_RUN_TOKEN"); ok || os.Getenv("RUN_ID") == "" {
			os.Exit(7)
		}
		os.Exit(0)
	case mode == "sleep":
		time.Sleep(time.Minute)
		os.Exit(0)
	case strings.HasPrefix(mode, "tree:"):
		// Start a child that keeps counting in a file, then wait: a tool with a process of its own.
		child := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$")
		child.Env = append(os.Environ(), helperEnv+"=count:"+strings.TrimPrefix(mode, "tree:"))
		if err := child.Start(); err != nil {
			os.Exit(1)
		}
		time.Sleep(time.Minute)
		os.Exit(0)
	case strings.HasPrefix(mode, "count:"):
		path := strings.TrimPrefix(mode, "count:")
		for i := 0; i < 1200; i++ {
			_ = os.WriteFile(path, []byte(strconv.Itoa(i)), 0o644)
			time.Sleep(50 * time.Millisecond)
		}
		os.Exit(0)
	}
	os.Exit(2)
}

func helperCommand() []string { return []string{os.Args[0], "-test.run=^TestHelperProcess$"} }

func readCount(t *testing.T, path string) string {
	t.Helper()
	b, _ := os.ReadFile(path)
	return string(b)
}

func TestTreeKillStopsTheToolAndWhatItStarted(t *testing.T) {
	count := filepath.Join(t.TempDir(), "count")
	args := helperCommand()
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Env = append(os.Environ(), helperEnv+"=tree:"+count)
	prepareTree(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	tr, err := newTree(cmd)
	if err != nil {
		_ = cmd.Process.Kill()
		t.Fatal(err)
	}
	defer tr.close()
	// Wait until the grandchild counts.
	deadline := time.Now().Add(20 * time.Second)
	for readCount(t, count) == "" {
		if time.Now().After(deadline) {
			_ = tr.kill()
			t.Fatal("the grandchild never started")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := tr.kill(); err != nil {
		t.Fatalf("kill: %v", err)
	}
	_ = cmd.Wait()
	time.Sleep(200 * time.Millisecond)
	before := readCount(t, count)
	time.Sleep(500 * time.Millisecond)
	if after := readCount(t, count); after != before {
		t.Fatalf("the grandchild still runs after the kill: %s, then %s", before, after)
	}
}

func TestRunKeepsTheTokenFromTheTool(t *testing.T) {
	fs := newFakeService(t, `{"max_rps":20,"max_minutes":65}`)
	dir := t.TempDir()
	write(t, dir, "live.json", gatlingLiveJSON(50, 10))
	t.Setenv("PXL_RUN_TOKEN", "rt_secret")
	if code := run(testConfig(fs.srv.URL, filepath.Join(dir, "live.json"), "env", t)); code != 0 {
		t.Fatalf("the tool saw PXL_RUN_TOKEN, or no RUN_ID: exit code %d", code)
	}
}

// ---- run with a fake run service --------------------------------------------------------

type fakeService struct {
	srv     *httptest.Server
	mu      sync.Mutex
	stops   []map[string]any
	headers []string
}

func newFakeService(t *testing.T, ceiling string) *fakeService {
	fs := &fakeService{}
	fs.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fs.mu.Lock()
		defer fs.mu.Unlock()
		fs.headers = append(fs.headers, r.Header.Get(CeilingHeader))
		b, _ := io.ReadAll(r.Body)
		switch r.URL.Path {
		case "/runs":
			extra := ""
			if ceiling != "" {
				extra = `,"ceiling":` + ceiling
			}
			_, _ = w.Write([]byte(`{"run_id":"abcdefghijkl"` + extra + `}`))
		case "/runs/abcdefghijkl/stop":
			var m map[string]any
			_ = json.Unmarshal(b, &m)
			fs.stops = append(fs.stops, m)
			_, _ = w.Write([]byte(`{}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(fs.srv.Close)
	return fs
}

func testConfig(url, live, mode string, t *testing.T) config {
	t.Setenv(helperEnv, mode)
	return config{url: url, token: "rt_x", label: "t", kind: "limit", tool: "gatling", commit: "abcdef0",
		gatlingLive: live, beatEvery: time.Hour, stopGrace: time.Second, command: helperCommand(),
		ceilingEvery: 10 * time.Millisecond, noRate: 200 * time.Millisecond}
}

func TestRunStopsAboveTheMaximumRate(t *testing.T) {
	fs := newFakeService(t, `{"max_rps":20,"max_minutes":65}`)
	dir := t.TempDir()
	write(t, dir, "live.json", gatlingLiveJSON(250, 50))
	began := time.Now()
	if code := run(testConfig(fs.srv.URL, filepath.Join(dir, "live.json"), "sleep", t)); code != ceilingExit {
		t.Fatalf("exit code %d, want %d", code, ceilingExit)
	}
	if took := time.Since(began); took > 20*time.Second {
		t.Fatalf("the tool was not stopped: %s", took)
	}
	if len(fs.stops) != 1 || fs.stops[0]["ceiling"] != tripRate || fs.stops[0]["rps"] != 10.0 {
		t.Fatalf("stop: %v", fs.stops)
	}
	for _, h := range fs.headers {
		if h != "1" {
			t.Fatalf("a call without %s: %q", CeilingHeader, fs.headers)
		}
	}
}

func TestRunStopsAtTheMaximumDuration(t *testing.T) {
	fs := newFakeService(t, `{"max_rps":20,"max_minutes":0.005}`) // 300 ms
	dir := t.TempDir()
	write(t, dir, "live.json", gatlingLiveJSON(50, 10))
	if code := run(testConfig(fs.srv.URL, filepath.Join(dir, "live.json"), "sleep", t)); code != ceilingExit {
		t.Fatalf("exit code %d", code)
	}
	if len(fs.stops) != 1 || fs.stops[0]["ceiling"] != tripDuration {
		t.Fatalf("stop: %v", fs.stops)
	}
}

func TestRunStopsWithoutARate(t *testing.T) {
	// Official Gatling without the fork: no live statistics file, so no rate and no summary.
	fs := newFakeService(t, `{"max_rps":20,"max_minutes":65}`)
	if code := run(testConfig(fs.srv.URL, filepath.Join(t.TempDir(), "live.json"), "sleep", t)); code != ceilingExit {
		t.Fatalf("exit code %d", code)
	}
	if len(fs.stops) != 0 {
		t.Fatalf("a stop without a summary: %v", fs.stops)
	}
}

func TestRunWithoutCeilingAsBefore(t *testing.T) {
	fs := newFakeService(t, "")
	dir := t.TempDir()
	write(t, dir, "live.json", gatlingLiveJSON(250, 50))
	if code := run(testConfig(fs.srv.URL, filepath.Join(dir, "live.json"), "exit0", t)); code != 0 {
		t.Fatalf("exit code %d", code)
	}
	if len(fs.stops) != 1 {
		t.Fatalf("stops: %v", fs.stops)
	}
	if _, ok := fs.stops[0]["ceiling"]; ok {
		t.Fatalf("a ceiling field for a service without a ceiling: %v", fs.stops[0])
	}
}
