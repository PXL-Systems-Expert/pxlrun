package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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

// k6CSVHeader is the header of k6's CSV output (k6 2.4).
const k6CSVHeader = "metric_name,timestamp,metric_value,check,error,error_code,expected_response,group,method,name,proto,scenario,service,status,subproto,tls_version,url,extra_tags,metadata\n"

// k6Rows gives the rows of one request per call: http_reqs, http_req_duration, http_req_failed
// and an unrelated metric.
func k6Rows(ts int, ms float64, failed int) string {
	return fmt.Sprintf("http_reqs,%d,1.000000,,,,,GET,https://x/,HTTP/1.1,default,200,,,https://x/,,\n", ts) +
		fmt.Sprintf("http_req_duration,%d,%f,,,,,GET,https://x/,HTTP/1.1,default,200,,,https://x/,,\n", ts, ms) +
		fmt.Sprintf("http_req_failed,%d,%d.000000,,,,,GET,https://x/,HTTP/1.1,default,200,,,https://x/,,\n", ts, failed) +
		fmt.Sprintf("data_received,%d,1234.000000,,,,,,,,default,,,,,,\n", ts)
}

func TestK6(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "k6.csv")
	if _, err := k6Live(path); !errors.Is(err, errNoNumbers) {
		t.Fatalf("no file: %v", err)
	}
	// Seconds 100 to 120: 4 requests a second, one in four failed in seconds 111 to 119,
	// durations 10, 20, 30 and 40 ms; 5 virtual users, then 8 from second 110. Second 120 is
	// still filling (one request), so a beat leaves it out.
	var b strings.Builder
	b.WriteString(k6CSVHeader)
	for ts := 100; ts < 120; ts++ {
		vus := 5
		if ts >= 110 {
			vus = 8
		}
		fmt.Fprintf(&b, "vus,%d,%d.000000,,,,,,,,,,,,,,\n", ts, vus)
		for i := 1; i <= 4; i++ {
			failed := 0
			if ts > 110 && i == 4 {
				failed = 1
			}
			b.WriteString(k6Rows(ts, float64(10*i), failed))
		}
	}
	b.WriteString(k6Rows(120, 5000, 1))
	b.WriteString("http_reqs,12") // a row k6 is still writing
	write(t, dir, "k6.csv", b.String())

	n, err := k6Live(path)
	// The window is seconds 110 to 119: 40 requests, 9 failed, the last vus 8.
	if err != nil || *n.RPS != 4 || *n.P50 != 20 || *n.P95 != 40 || *n.P99 != 40 || *n.ErrorRate != 9.0/40 || *n.Load != 8 {
		t.Fatalf("live: %+v %v", n, err)
	}
	s, err := k6Summary(path)
	// The whole file: seconds 100 to 120, 81 requests in 21 seconds, 10 failed, at most 8 users;
	// the median is the 41st of the 81 durations, the first of 30 ms.
	if err != nil || *s.RPS != 81.0/21 || *s.P50 != 30 || *s.P99 != 5000 || *s.ErrorRate != 10.0/81 || *s.Load != 8 {
		t.Fatalf("summary: %+v %v", s, err)
	}

	write(t, dir, "empty.csv", k6CSVHeader)
	if _, err := k6Live(filepath.Join(dir, "empty.csv")); !errors.Is(err, errNoNumbers) {
		t.Fatalf("header only: %v", err)
	}
	write(t, dir, "other.csv", "Timestamp,User Count\n1,2\n")
	if _, err := k6Live(filepath.Join(dir, "other.csv")); err == nil || errors.Is(err, errNoNumbers) {
		t.Fatalf("a file that is not k6 output must be an error: %v", err)
	}
}

// TestK6Tail checks a file larger than the first part a beat reads.
func TestK6Tail(t *testing.T) {
	dir := t.TempDir()
	var b strings.Builder
	b.WriteString(k6CSVHeader)
	// 400 requests a second for 60 seconds: about 7 MB, more than k6TailStart.
	for ts := 1000; ts < 1060; ts++ {
		for i := 0; i < 400; i++ {
			b.WriteString(k6Rows(ts, 7, 0))
		}
	}
	if b.Len() < 4*k6TailStart {
		t.Fatalf("test file too small: %d bytes", b.Len())
	}
	write(t, dir, "big.csv", b.String())
	n, err := k6Live(filepath.Join(dir, "big.csv"))
	if err != nil || *n.RPS != 400 || *n.P99 != 7 || *n.ErrorRate != 0 || n.Load != nil {
		t.Fatalf("live: %+v %v", n, err)
	}
}

func TestK6Time(t *testing.T) {
	for _, s := range []string{"1764000000", "1764000000000", "1764000000000000", "1764000000000000000", "2025-11-24T16:00:00Z", "2025-11-24T16:00:00.000000000Z"} {
		if v, err := k6Time(s); err != nil || v != 1764000000 {
			t.Errorf("%s: %v %v", s, v, err)
		}
	}
}
