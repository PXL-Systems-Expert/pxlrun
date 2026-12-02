package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// The header and rows below follow locust/stats.py of Locust 2.48 (requests_csv_columns and
// stats_history_csv_columns with the default percentiles).
const historyCSV = `Timestamp,User Count,Type,Name,Requests/s,Failures/s,50%,66%,75%,80%,90%,95%,98%,99%,99.9%,99.99%,100%,Total Request Count,Total Failure Count,Total Median Response Time,Total Average Response Time,Total Min Response Time,Total Max Response Time,Total Average Content Size
1764000000,0,,Aggregated,0.000000,0.000000,N/A,N/A,N/A,N/A,N/A,N/A,N/A,N/A,N/A,N/A,N/A,0,0,0,0,0,0,0
1764000060,50,,Aggregated,120.000000,1.200000,40,55,60,70,110,150,300,400,800,900,950,7200,72,40,52.1,3,950,512
`

const statsCSV = `Type,Name,Request Count,Failure Count,Median Response Time,Average Response Time,Min Response Time,Max Response Time,Average Content Size,Requests/s,Failures/s,50%,66%,75%,80%,90%,95%,98%,99%,99.9%,99.99%,100%
GET,/api/items,5000,50,40,50.0,3,900,512,100.0,1.0,40,55,60,70,110,150,300,400,800,900,900
,Aggregated,8000,80,41,51.0,3,950,512,118.0,1.2,41,56,61,71,111,155,310,420,820,930,950
`

func write(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLocust(t *testing.T) {
	dir := t.TempDir()
	prefix := filepath.Join(dir, "soak")
	if _, err := locustLive(prefix); err == nil {
		t.Fatal("live numbers without a file")
	}
	write(t, dir, "soak_stats_history.csv", historyCSV)
	n, err := locustLive(prefix)
	if err != nil || *n.RPS != 120 || *n.P99 != 400 || *n.Load != 50 || *n.ErrorRate != 0.01 {
		t.Fatalf("live: %+v %v", n, err)
	}
	write(t, dir, "soak_stats.csv", statsCSV)
	s, err := locustSummary(prefix, f(50))
	if err != nil || *s.RPS != 118 || *s.P50 != 41 || *s.P95 != 155 || *s.P99 != 420 || *s.ErrorRate != 0.01 || *s.Load != 50 {
		t.Fatalf("summary: %+v %v", s, err)
	}
	// Only the N/A row: no numbers yet.
	write(t, dir, "early_stats_history.csv", historyCSV[:len(historyCSV)-len("1764000060,50,,Aggregated,120.000000,1.200000,40,55,60,70,110,150,300,400,800,900,950,7200,72,40,52.1,3,950,512\n")])
	if _, err := locustLive(filepath.Join(dir, "early")); !errors.Is(err, errNoNumbers) {
		t.Fatalf("N/A row: %v", err)
	}
}

func TestGatling(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "live.json")
	if _, err := gatlingLive(path); !errors.Is(err, errNoNumbers) {
		t.Fatalf("no file: %v", err)
	}
	write(t, dir, "live.json", `{"format":1,"timestamp":11000,"run_start":1000,"active_users":30,"done_users":4,"complete":true,`+
		`"window":{"seconds":5.000,"requests":0,"ok":0,"ko":0,"rps":0.000,"error_rate":0.000,"p50":null,"p95":null,"p99":null},`+
		`"total":{"seconds":10.000,"requests":1000,"ok":990,"ko":10,"rps":100.000,"error_rate":0.010,"p50":40,"p95":150,"p99":400}}`)
	if _, err := gatlingLive(path); !errors.Is(err, errNoNumbers) {
		t.Fatalf("empty window gives an alive beat: %v", err)
	}
	s, err := gatlingSummary(path, f(30))
	if err != nil || *s.RPS != 100 || *s.P99 != 400 || *s.ErrorRate != 0.01 || *s.Load != 30 {
		t.Fatalf("summary: %+v %v", s, err)
	}
	write(t, dir, "live.json", `{"format":2}`)
	if _, err := gatlingLive(path); err == nil || errors.Is(err, errNoNumbers) {
		t.Fatalf("unknown format must be an error: %v", err)
	}
}

func TestOtherSummary(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "s.json", `{"rps":10,"p50":1,"p95":2,"p99":3,"error_rate":0}`)
	if n, err := jsonSummary(filepath.Join(dir, "s.json")); err != nil || *n.P99 != 3 {
		t.Fatalf("summary: %+v %v", n, err)
	}
	write(t, dir, "bad.json", `{"rps":10}`)
	if _, err := jsonSummary(filepath.Join(dir, "bad.json")); err == nil {
		t.Fatal("incomplete summary accepted")
	}
}
