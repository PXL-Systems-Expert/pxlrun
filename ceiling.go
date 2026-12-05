package main

import (
	"bufio"
	"encoding/csv"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

// Ceiling is the guard rail of a project: the run service sends it in its answer to the start,
// from the rules of the student's project. pxlrun stops the load tool when the send rate stays
// above MaxRPS or when the run lasts MaxMinutes. Zero is no limit; a project without a ceiling
// gets none (the service sends none), and the run goes as before.
//
// The ceiling keeps an honest run from tripping the brake of the student's AWS account. It is
// not security: pxlrun runs on the student's own computer.
type Ceiling struct {
	MaxRPS     float64 `json:"max_rps"`
	MaxMinutes float64 `json:"max_minutes"`
}

func (c *Ceiling) active() bool { return c != nil && (c.MaxRPS > 0 || c.MaxMinutes > 0) }

func (c *Ceiling) String() string {
	var parts []string
	if c.MaxRPS > 0 {
		parts = append(parts, fmt.Sprintf("at most %g requests/s", c.MaxRPS))
	}
	if c.MaxMinutes > 0 {
		parts = append(parts, fmt.Sprintf("at most %g minutes", c.MaxMinutes))
	}
	return strings.Join(parts, ", ")
}

// CeilingHeader tells the service that this pxlrun enforces the ceiling of its answer. The
// service refuses to start a run of a project with a ceiling without it, so an old pxlrun cannot
// start one. A header, not a field of the body: a service from before the ceiling ignores it.
const CeilingHeader = "X-Run-Ceiling"

// The checks of the ceiling.
const (
	// ceilingEvery is the time between two readings of the send rate.
	ceilingEvery = 5 * time.Second
	// ceilingOverReadings readings in a row above the maximum (30 seconds) stop the tool: noise
	// around the maximum, or a short peak, does not.
	ceilingOverReadings = 6
	// ceilingNoRate without a readable send rate stops the tool when the project has a maximum
	// rate: at the start, and later.
	ceilingNoRate = 60 * time.Second
)

// Why the ceiling stopped the tool; the stop tells the service.
const (
	tripDuration = "duration"
	tripRate     = "rate"
	tripNoRate   = "no-rate"
)

// guard applies a ceiling to the readings of one run.
type guard struct {
	c        Ceiling
	start    time.Time
	lastRate time.Time // the last readable rate, or the start
	over     int       // readings in a row above the maximum
	noRate   time.Duration
}

func newGuard(c Ceiling, start time.Time) *guard {
	return &guard{c: c, start: start, lastRate: start, noRate: ceilingNoRate}
}

// check takes one reading: the send rate, or ok false when none could be read. It gives why the
// tool must stop, and a message for the student, or "" while the run stays under the ceiling.
func (g *guard) check(now time.Time, rate float64, ok bool) (string, string) {
	if g.c.MaxMinutes > 0 && now.Sub(g.start) >= time.Duration(g.c.MaxMinutes*float64(time.Minute)) {
		return tripDuration, fmt.Sprintf("the run reached the maximum of %g minutes", g.c.MaxMinutes)
	}
	if g.c.MaxRPS <= 0 {
		return "", ""
	}
	if !ok {
		if now.Sub(g.lastRate) >= g.noRate {
			return tripNoRate, fmt.Sprintf("no send rate from the tool for %s, and this project has a maximum of %g requests/s "+
				"(locust needs --csv with the same prefix as -csv, k6 needs --out csv=<the -k6-csv file>, gatling needs the gatling-live-stats fork)",
				g.noRate, g.c.MaxRPS)
		}
		return "", ""
	}
	g.lastRate = now
	if rate <= g.c.MaxRPS {
		g.over = 0
		return "", ""
	}
	g.over++
	if g.over >= ceilingOverReadings {
		return tripRate, fmt.Sprintf("the send rate stayed above the maximum of %g requests/s for %s (last %.1f/s)",
			g.c.MaxRPS, time.Duration(ceilingOverReadings)*ceilingEvery, rate)
	}
	return "", ""
}

// ---- the send rate of each tool, as the tool measures it during the run -------------------
//
// Each counts the requests that ended (a response, an error or a timeout) per second: Locust
// over its last 10 seconds, k6 over the last k6Window seconds of the CSV file, the Gatling fork
// over its last window of 5 seconds.

// locustTail is how much of the end of <prefix>_stats_history.csv a reading reads.
const locustTail = 256 << 10

// locustRate gives the Requests/s of the last Aggregated row of <prefix>_stats_history.csv. It
// reads the header and the end of the file only: the file grows by a row a second, or a row a
// second per request name with --csv-full-history.
func locustRate(prefix string) (float64, error) {
	fh, err := os.Open(prefix + "_stats_history.csv")
	if err != nil {
		return 0, errNoNumbers
	}
	defer fh.Close()
	first, err := bufio.NewReader(fh).ReadString('\n')
	if err != nil {
		return 0, errNoNumbers
	}
	header, err := csv.NewReader(strings.NewReader(first)).Read()
	if err != nil {
		return 0, errNoNumbers
	}
	info, err := fh.Stat()
	if err != nil {
		return 0, err
	}
	start := max(info.Size()-locustTail, int64(len(first)))
	buf := make([]byte, info.Size()-start)
	if _, err := fh.ReadAt(buf, start); err != nil && err != io.EOF {
		return 0, err
	}
	text := string(buf)
	if start > int64(len(first)) {
		_, text, _ = strings.Cut(text, "\n") // the first line is cut off
	}
	// Only whole lines: a row Locust is still writing could cut a number short.
	text = text[:strings.LastIndexByte(text, '\n')+1]
	lines := strings.Split(text, "\n")
	name, rps := column(header, "Name"), column(header, "Requests/s")
	for i := len(lines) - 1; i >= 0; i-- {
		row, err := csv.NewReader(strings.NewReader(lines[i])).Read()
		if err != nil || len(row) != len(header) || name < 0 || row[name] != "Aggregated" {
			continue
		}
		return number(row, rps)
	}
	return 0, errNoNumbers
}

// k6Rate gives the requests per second of the last k6Window seconds of the CSV file.
func k6Rate(path string) (float64, error) {
	s, span, err := k6Last(path)
	if err != nil {
		return 0, err
	}
	if span <= 0 {
		return 0, errNoNumbers
	}
	return s.reqs / span, nil
}

// gatlingRate gives the requests per second of the last window of the live statistics file.
func gatlingRate(path string) (float64, error) {
	g, err := readGatling(path)
	if err != nil {
		return 0, err
	}
	return g.Window.RPS, nil
}
