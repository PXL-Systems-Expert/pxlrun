package main

import (
	"bufio"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Numbers is what a beat or a stop carries. A nil field is left out of the JSON.
type Numbers struct {
	RPS       *float64 `json:"rps,omitempty"`
	P50       *float64 `json:"p50,omitempty"`
	P95       *float64 `json:"p95,omitempty"`
	P99       *float64 `json:"p99,omitempty"`
	ErrorRate *float64 `json:"error_rate,omitempty"`
	Load      *float64 `json:"load,omitempty"`
}

// complete reports whether the five required numbers are present.
func (n *Numbers) complete() bool {
	return n != nil && n.RPS != nil && n.P50 != nil && n.P95 != nil && n.P99 != nil && n.ErrorRate != nil
}

func f(v float64) *float64 { return &v }

// errNoNumbers means the tool has not written numbers (yet): the beat only says "alive".
var errNoNumbers = errors.New("no numbers yet")

// ---- Locust: the CSV files that "locust --csv <prefix>" writes ----------------------------
//
// <prefix>_stats_history.csv gets a row every second during the run (the master writes it when
// Locust runs distributed). Its columns, from locust/stats.py (Locust 2.48): Timestamp, User Count,
// Type, Name, Requests/s, Failures/s, 50%, 66%, ..., 99%, ..., Total Request Count, ...
// The row with Name "Aggregated" holds the numbers over all requests. With --csv-full-history the
// percentiles are those of the last seconds; without it, of the whole run so far.
//
// <prefix>_stats.csv is rewritten during the run and holds the final numbers at the end: Type,
// Name, Request Count, Failure Count, ..., Requests/s, Failures/s, 50%, ..., 99%, ...

func readCSV(path string) ([]string, [][]string, error) {
	fh, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer fh.Close()
	r := csv.NewReader(fh)
	r.FieldsPerRecord = -1
	rows, err := r.ReadAll()
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, nil, err
	}
	if len(rows) < 1 {
		return nil, nil, errNoNumbers
	}
	return rows[0], rows[1:], nil
}

func column(header []string, name string) int {
	for i, h := range header {
		if strings.TrimSpace(h) == name {
			return i
		}
	}
	return -1
}

// number reads a cell; "N/A" or a missing cell gives errNoNumbers.
func number(row []string, i int) (float64, error) {
	if i < 0 || i >= len(row) {
		return 0, errNoNumbers
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(row[i]), 64)
	if err != nil {
		return 0, errNoNumbers
	}
	return v, nil
}

func lastAggregated(header []string, rows [][]string) ([]string, error) {
	name := column(header, "Name")
	for i := len(rows) - 1; i >= 0; i-- {
		if name >= 0 && name < len(rows[i]) && rows[i][name] == "Aggregated" {
			return rows[i], nil
		}
	}
	return nil, errNoNumbers
}

// locustLive reads the last Aggregated row of <prefix>_stats_history.csv.
func locustLive(prefix string) (Numbers, error) {
	header, rows, err := readCSV(prefix + "_stats_history.csv")
	if err != nil {
		return Numbers{}, err
	}
	row, err := lastAggregated(header, rows)
	if err != nil {
		return Numbers{}, err
	}
	var vals [6]float64
	for i, c := range []string{"Requests/s", "Failures/s", "50%", "95%", "99%", "User Count"} {
		if vals[i], err = number(row, column(header, c)); err != nil {
			return Numbers{}, err
		}
	}
	rate := 0.0
	if vals[0] > 0 {
		rate = vals[1] / vals[0]
	}
	return Numbers{RPS: f(vals[0]), ErrorRate: f(rate), P50: f(vals[2]), P95: f(vals[3]), P99: f(vals[4]), Load: f(vals[5])}, nil
}

// locustSummary reads the Aggregated row of <prefix>_stats.csv, the numbers of the whole run.
func locustSummary(prefix string, load *float64) (Numbers, error) {
	header, rows, err := readCSV(prefix + "_stats.csv")
	if err != nil {
		return Numbers{}, err
	}
	row, err := lastAggregated(header, rows)
	if err != nil {
		return Numbers{}, err
	}
	var vals [6]float64
	for i, c := range []string{"Request Count", "Failure Count", "Requests/s", "50%", "95%", "99%"} {
		if vals[i], err = number(row, column(header, c)); err != nil {
			return Numbers{}, err
		}
	}
	rate := 0.0
	if vals[0] > 0 {
		rate = vals[1] / vals[0]
	}
	return Numbers{RPS: f(vals[2]), ErrorRate: f(rate), P50: f(vals[3]), P95: f(vals[4]), P99: f(vals[5]), Load: load}, nil
}

// ---- Gatling: the live statistics file of the gatling-live-stats fork ----------------------
//
// With GATLING_LIVE_STATS_FILE set, the fork replaces that file every console write period (5 s)
// with {"format":1, "active_users":..., "complete":..., "window":{...}, "total":{...}}, where
// window and total hold rps, error_rate, p50, p95, p99 (null without requests).

type gatlingPart struct {
	Requests  int64    `json:"requests"`
	RPS       float64  `json:"rps"`
	ErrorRate float64  `json:"error_rate"`
	P50       *float64 `json:"p50"`
	P95       *float64 `json:"p95"`
	P99       *float64 `json:"p99"`
}

type gatlingLiveFile struct {
	Format      int         `json:"format"`
	ActiveUsers float64     `json:"active_users"`
	Complete    bool        `json:"complete"`
	Window      gatlingPart `json:"window"`
	Total       gatlingPart `json:"total"`
}

func readGatling(path string) (gatlingLiveFile, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return gatlingLiveFile{}, errNoNumbers
	}
	var g gatlingLiveFile
	if err := json.Unmarshal(b, &g); err != nil {
		return gatlingLiveFile{}, errNoNumbers
	}
	if g.Format != 1 {
		return gatlingLiveFile{}, fmt.Errorf("unknown live statistics format %d in %s", g.Format, path)
	}
	return g, nil
}

func gatlingNumbers(p gatlingPart, users float64) (Numbers, error) {
	if p.Requests == 0 || p.P50 == nil || p.P95 == nil || p.P99 == nil {
		return Numbers{}, errNoNumbers
	}
	return Numbers{RPS: f(p.RPS), ErrorRate: f(p.ErrorRate), P50: p.P50, P95: p.P95, P99: p.P99, Load: f(users)}, nil
}

// gatlingLive gives the numbers of the last window (about 5 seconds).
func gatlingLive(path string) (Numbers, error) {
	g, err := readGatling(path)
	if err != nil {
		return Numbers{}, err
	}
	return gatlingNumbers(g.Window, g.ActiveUsers)
}

// gatlingSummary gives the numbers of the whole run, from the last write of the file.
func gatlingSummary(path string, load *float64) (Numbers, error) {
	g, err := readGatling(path)
	if err != nil {
		return Numbers{}, err
	}
	n, err := gatlingNumbers(g.Total, 0)
	n.Load = load
	return n, err
}

// ---- Any other tool: a JSON file with the neutral fields --------------------------------

func jsonSummary(path string) (Numbers, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Numbers{}, errNoNumbers
	}
	var n Numbers
	if err := json.Unmarshal(b, &n); err != nil {
		return Numbers{}, fmt.Errorf("%s: %w", path, err)
	}
	if !n.complete() {
		return Numbers{}, fmt.Errorf("%s needs rps, p50, p95, p99 and error_rate", path)
	}
	return n, nil
}

// ---- k6: the CSV output of "k6 run --out csv=<file>" -------------------------------------
//
// k6 adds a row per data point to the file, every second by default (K6_CSV_SAVE_INTERVAL). The
// first three columns are metric_name, timestamp and metric_value. The timestamp is in seconds
// by default (K6_CSV_TIME_FORMAT=unix); unix_milli, unix_micro, unix_nano, rfc3339 and
// rfc3339_nano work too. pxlrun uses four metrics: http_reqs (1 per request), http_req_duration
// (milliseconds), http_req_failed (0 or 1) and vus (the active virtual users).

// k6Window is the time span of the live numbers in a beat, in seconds.
const k6Window = 10.0

// k6TailStart is how much of the end of the file a beat reads first; it doubles until the
// window fits.
const k6TailStart = 1 << 20

type k6Stats struct {
	seen            bool
	first, last     float64
	reqs            float64
	failed, checked float64
	durations       []float64
	vus, maxVus     *float64
}

func (s *k6Stats) add(metric string, ts, v float64) {
	if !s.seen || ts < s.first {
		s.first = ts
	}
	if !s.seen || ts > s.last {
		s.last = ts
	}
	s.seen = true
	switch metric {
	case "http_reqs":
		s.reqs += v
	case "http_req_duration":
		s.durations = append(s.durations, v)
	case "http_req_failed":
		s.failed += v
		s.checked++
	case "vus":
		s.vus = f(v)
		if s.maxVus == nil || v > *s.maxVus {
			s.maxVus = f(v)
		}
	}
}

// numbers gives the numbers over a span of seconds; load is the users to report.
func (s *k6Stats) numbers(span float64, load *float64) (Numbers, error) {
	if s.reqs == 0 || len(s.durations) == 0 || span <= 0 {
		return Numbers{}, errNoNumbers
	}
	sort.Float64s(s.durations)
	rate := 0.0
	if s.checked > 0 {
		rate = s.failed / s.checked
	}
	return Numbers{RPS: f(s.reqs / span), ErrorRate: f(rate), P50: f(percentile(s.durations, 50)),
		P95: f(percentile(s.durations, 95)), P99: f(percentile(s.durations, 99)), Load: load}, nil
}

// percentile uses the nearest rank on sorted values.
func percentile(sorted []float64, p float64) float64 {
	i := int(math.Ceil(p/100*float64(len(sorted)))) - 1
	if i < 0 {
		i = 0
	}
	return sorted[i]
}

// k6Time reads a timestamp in any of k6's formats and gives seconds.
func k6Time(s string) (float64, error) {
	if v, err := strconv.ParseFloat(s, 64); err == nil {
		switch {
		case v > 1e17:
			return v / 1e9, nil
		case v > 1e14:
			return v / 1e6, nil
		case v > 1e11:
			return v / 1e3, nil
		}
		return v, nil
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return 0, err
	}
	return float64(t.UnixNano()) / 1e9, nil
}

// k6Line reads the first three columns of a row. A row that k6 is still writing, or the header,
// gives ok false.
func k6Line(line string) (metric string, ts, v float64, ok bool) {
	parts := strings.SplitN(line, ",", 4)
	if len(parts) < 4 {
		return "", 0, 0, false
	}
	ts, err1 := k6Time(parts[1])
	v, err2 := strconv.ParseFloat(parts[2], 64)
	if err1 != nil || err2 != nil {
		return "", 0, 0, false
	}
	return parts[0], ts, v, true
}

func k6Header(fh *os.File) error {
	line, err := bufio.NewReader(fh).ReadString('\n')
	if err != nil {
		return errNoNumbers
	}
	if !strings.HasPrefix(line, "metric_name,timestamp,metric_value,") {
		return fmt.Errorf("%s does not look like k6 CSV output (k6 run --out csv=<file>)", fh.Name())
	}
	return nil
}

// k6Live gives the numbers of the last k6Window seconds.
func k6Live(path string) (Numbers, error) {
	s, span, err := k6Last(path)
	if err != nil {
		return Numbers{}, err
	}
	return s.numbers(span, s.vus)
}

// k6Last gives the data points of the last k6Window seconds and the span they cover. The last
// second may still be filling, so the window ends at the start of the last timestamp in the file.
func k6Last(path string) (k6Stats, float64, error) {
	fh, err := os.Open(path)
	if err != nil {
		return k6Stats{}, 0, errNoNumbers
	}
	defer fh.Close()
	if err := k6Header(fh); err != nil {
		return k6Stats{}, 0, err
	}
	info, err := fh.Stat()
	if err != nil {
		return k6Stats{}, 0, err
	}
	for size := int64(k6TailStart); ; size *= 2 {
		start := max(info.Size()-size, 0)
		buf := make([]byte, info.Size()-start)
		if _, err := fh.ReadAt(buf, start); err != nil && !errors.Is(err, io.EOF) {
			return k6Stats{}, 0, err
		}
		lines := strings.Split(string(buf), "\n")
		if start > 0 {
			lines = lines[1:] // the first line is cut off
		}
		type point struct {
			metric string
			ts, v  float64
		}
		var points []point
		first, last := math.Inf(1), math.Inf(-1)
		for _, l := range lines {
			if m, ts, v, ok := k6Line(l); ok {
				points = append(points, point{m, ts, v})
				first, last = math.Min(first, ts), math.Max(last, ts)
			}
		}
		if len(points) == 0 {
			if start == 0 {
				return k6Stats{}, 0, errNoNumbers
			}
			continue
		}
		if start > 0 && first > last-k6Window {
			continue // the window reaches back before this part of the file
		}
		span := math.Min(k6Window, last-first)
		var s k6Stats
		for _, p := range points {
			if p.ts >= last-span && p.ts < last {
				s.add(p.metric, p.ts, p.v)
			}
		}
		return s, span, nil
	}
}

// k6Summary reads the whole file: the numbers of the whole run, with the most virtual users.
func k6Summary(path string) (Numbers, error) {
	fh, err := os.Open(path)
	if err != nil {
		return Numbers{}, errNoNumbers
	}
	defer fh.Close()
	sc := bufio.NewScanner(fh)
	sc.Buffer(make([]byte, 1<<16), 1<<20)
	var s k6Stats
	header := true
	for sc.Scan() {
		if header {
			if !strings.HasPrefix(sc.Text(), "metric_name,timestamp,metric_value,") {
				return Numbers{}, fmt.Errorf("%s does not look like k6 CSV output (k6 run --out csv=<file>)", path)
			}
			header = false
			continue
		}
		if m, ts, v, ok := k6Line(sc.Text()); ok {
			s.add(m, ts, v)
		}
	}
	if err := sc.Err(); err != nil {
		return Numbers{}, err
	}
	// With timestamps in whole seconds, a run from second 100 to second 159 lasted 60 seconds.
	span := s.last - s.first
	if span == math.Trunc(span) {
		span++
	}
	return s.numbers(span, s.maxVus)
}
