package main

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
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
