package main

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestScanTargetsTestsEverySelectedPort(t *testing.T) {
	scanner := newScanner(4, []int{443, 8443}, 2, 220, 1, 100)
	var progress [3]int
	scanner.OnProgress = func(done, total, found int, _ float64) {
		progress = [3]int{done, total, found}
	}
	ips := []string{"192.0.2.1", "192.0.2.2"}
	var checked443 atomic.Int32
	results := scanner.scanTargets(ips, func(ip string, port int) ScanResult {
		if port == 443 {
			checked443.Add(1)
		}
		return ScanResult{IP: ip, Port: port, Success: port == 8443 || ip == ips[0]}
	})
	if progress != [3]int{4, 4, 3} || checked443.Load() != 2 || len(results) != 3 {
		t.Fatalf("progress = %v, 443 attempts = %d, results = %+v", progress, checked443.Load(), results)
	}
}

func TestScanTargetsStopsBeforeDispatch(t *testing.T) {
	scanner := newScanner(6, []int{443, 8443}, 2, 220, 1, 100)
	scanner.Stop()
	scanner.Stop()
	results := scanner.scanTargets([]string{"2001:db8::1"}, func(ip string, port int) ScanResult {
		t.Errorf("stopped scan probed %s port %d", ip, port)
		return ScanResult{}
	})
	if len(results) != 0 {
		t.Fatalf("stopped scan returned %+v", results)
	}
}

func TestRegionSpeedUsesEachResultPortAndCombinedLimit(t *testing.T) {
	results := []ScanResult{
		{IP: "192.0.2.1", IataCode: "HKG", Port: 443, LatencyMs: 50},
		{IP: "192.0.2.1", IataCode: "HKG", Port: 8443, LatencyMs: 20},
		{IP: "192.0.2.2", IataCode: "SIN", Port: 2053, LatencyMs: 60},
		{IP: "192.0.2.3", IataCode: "NRT", Port: 443, LatencyMs: 10},
	}
	tester := newSpeedTester(results, []string{"HKG", "SIN"}, 2, 0)
	var ports []int
	var measured []SpeedResult
	tester.OnComplete = func(result []SpeedResult) { measured = result }
	tester.run(func(_ string, port, _ int) downloadMeasurement {
		ports = append(ports, port)
		return downloadMeasurement{speed: 10}
	})
	if !reflect.DeepEqual(ports, []int{8443, 2053}) {
		t.Fatalf("measured ports = %v", ports)
	}
	if len(measured) != 2 || measured[0].Port != ports[0] || measured[1].Port != ports[1] {
		t.Fatalf("speed results = %+v", measured)
	}
	if results[0].Port != 443 {
		t.Fatalf("source scan results reordered: %+v", results)
	}
	if got := newSpeedTester(results, []string{"HKG", "SIN"}, 1, 0).targets(); len(got) != 1 || got[0].Port != 8443 {
		t.Fatalf("one regional target = %+v", got)
	}
	if got := newSpeedTester(results, []string{"HKG", "SIN"}, 3, 0).targets(); len(got) != 3 || got[2].Port != 443 {
		t.Fatalf("all selected regional targets = %+v", got)
	}
	app := &App{lastScanResults: results}
	if err := app.StartMultiRegionSpeedTest([]string{"HKG", "SIN"}, 4); err == nil {
		t.Fatal("accepted more than the three results available in the selected regions")
	}
}

func TestFullSpeedTestUsesAllScannedResults(t *testing.T) {
	results := make([]ScanResult, 503)
	for index := range results {
		results[index] = ScanResult{IataCode: "SIN", Port: 443, LatencyMs: float64(len(results) - index)}
	}
	results[len(results)-1].IataCode = "UNKNOWN"
	results[len(results)-1].Port = 8443
	targets := newSpeedTester(results, nil, 10, 0).targets()
	if len(targets) != len(results) || targets[0].IataCode != "UNKNOWN" || targets[0].Port != 8443 {
		t.Fatalf("full speed selected %d of %d scan results", len(targets), len(results))
	}
	if results[0].LatencyMs != float64(len(results)) {
		t.Fatal("full speed changed the original scan order")
	}
}

func TestCountryLatencyLimitsApplyToBothSpeedModes(t *testing.T) {
	results := []ScanResult{
		{Port: 443, IataCode: "SIN", CountryCode: "SG", LatencyMs: 25},
		{Port: 8443, IataCode: "SIN", CountryCode: "SG", LatencyMs: 35},
		{Port: 2053, IataCode: "KIX", CountryCode: "JP", LatencyMs: 40},
		{Port: 2083, IataCode: "NRT", CountryCode: "JP", LatencyMs: 54},
		{Port: 2087, IataCode: "HKG", CountryCode: "HK", LatencyMs: 22},
		{Port: 2096, LatencyMs: 30},
	}
	limits := map[string]float64{"SG": 25, "JP": 50, "HK": 20, "": 30}
	for _, tc := range []struct {
		name    string
		regions []string
		count   int
		ports   []int
	}{
		{name: "regional", regions: []string{"SIN", "NRT", "KIX"}, count: 3, ports: []int{443, 2053}},
		{name: "full", ports: []int{443, 2096, 2053}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tester := newSpeedTester(results, tc.regions, tc.count, 0)
			tester.countryLatencyLimits = limits
			var ports []int
			for _, result := range tester.targets() {
				ports = append(ports, result.Port)
			}
			if !reflect.DeepEqual(ports, tc.ports) {
				t.Fatalf("selected ports = %v, want %v", ports, tc.ports)
			}
		})
	}
	app := &App{lastScanResults: results}
	if err := app.StartCountryFilteredSpeedTest([]string{"SIN"}, 0, map[string]float64{"SG": 15}); err == nil {
		t.Fatal("started a speed test without eligible targets")
	}
}

func TestFullCountrySpeedTargetsSelectLowestFiftyLatencies(t *testing.T) {
	results := []ScanResult{
		{IataCode: "NRT", CountryCode: "JP", LatencyMs: 0.5},
		{IataCode: "HKG", CountryCode: "HK", LatencyMs: 0.6},
		{IataCode: "KIX", CountryCode: "JP", LatencyMs: 90},
	}
	for latency := 70; latency > 0; latency-- {
		results = append(results, ScanResult{IataCode: "SIN", CountryCode: "SG", LatencyMs: float64(latency)})
	}
	tester := newSpeedTester(results, nil, 0, 0)
	tester.countryLatencyLimits = map[string]float64{"SG": 65, "JP": 100, "HK": 0.4}
	targets := tester.targets()
	if len(targets) != 50 || targets[0].LatencyMs != 0.5 || targets[49].LatencyMs != 49 {
		t.Fatalf("expected 50 targets from 0.5 to 49 ms, got %+v", targets)
	}
}

func TestRegionalCountrySpeedTargetsShareFiftySlots(t *testing.T) {
	var results []ScanResult
	for latency := 60; latency > 0; latency-- {
		results = append(results,
			ScanResult{IataCode: "SIN", CountryCode: "SG", LatencyMs: float64(latency)},
			ScanResult{IataCode: "NRT", CountryCode: "JP", LatencyMs: float64(100 + latency)},
			ScanResult{IataCode: "ICN", CountryCode: "KR", LatencyMs: float64(200 + latency)},
		)
	}
	for _, tc := range []struct {
		name     string
		regions  []string
		jpLimit  float64
		expected map[string]int
	}{
		{name: "equal shares", regions: []string{"SIN", "NRT"}, jpLimit: 160, expected: map[string]int{"SIN": 25, "NRT": 25}},
		{name: "redistribute unused slots", regions: []string{"SIN", "NRT"}, jpLimit: 105, expected: map[string]int{"SIN": 45, "NRT": 5}},
		{name: "remainder", regions: []string{"SIN", "NRT", "ICN"}, jpLimit: 160, expected: map[string]int{"SIN": 17, "NRT": 17, "ICN": 16}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tester := newSpeedTester(results, tc.regions, 0, 0)
			tester.countryLatencyLimits = map[string]float64{"SG": 60, "JP": tc.jpLimit, "KR": 260}
			counts := make(map[string]int)
			latencyOffsets := map[string]float64{"SIN": 0, "NRT": 100, "ICN": 200}
			for _, target := range tester.targets() {
				counts[target.IataCode]++
				wantLatency := latencyOffsets[target.IataCode] + float64(counts[target.IataCode])
				if target.LatencyMs != wantLatency {
					t.Fatalf("target for %s has latency %.1f, want %.1f", target.IataCode, target.LatencyMs, wantLatency)
				}
			}
			if !reflect.DeepEqual(counts, tc.expected) {
				t.Fatalf("targets by region = %v, want %v", counts, tc.expected)
			}
		})
	}
}

func TestSpeedThresholdDiscardsFailuresWithoutLoggingThem(t *testing.T) {
	results := []ScanResult{
		{IP: "192.0.2.1", Port: 443, IataCode: "SIN"},
		{IP: "192.0.2.1", Port: 8443, IataCode: "SIN"},
		{IP: "192.0.2.2", Port: 443, IataCode: "SIN"},
	}
	tester := newSpeedTester(results, nil, 0, 0)
	tester.minimumSpeedMBps = 1.25
	var saved []SpeedResult
	var streamed []SpeedResult
	var dropped []ScanResult
	var rejectedSpeeds []float64
	var reasons []string
	var logs []string
	var progress int
	tester.OnComplete = func(rows []SpeedResult) {
		saved = rows
		if !reflect.DeepEqual(streamed, rows) {
			t.Errorf("live results before completion = %v, final results = %v", streamed, rows)
		}
	}
	tester.OnResult = func(result SpeedResult) { streamed = append(streamed, result) }
	tester.OnRejected = func(candidate ScanResult, result SpeedResult) {
		dropped = append(dropped, candidate)
		rejectedSpeeds = append(rejectedSpeeds, result.DownloadSpeed)
		reasons = append(reasons, result.FailureReason)
	}
	tester.OnLog = func(line string) { logs = append(logs, line) }
	tester.OnProgress = func(done, _ int) { progress = done }
	var attempt int
	tester.run(func(string, int, int) downloadMeasurement {
		measurement := []downloadMeasurement{{failure: "HTTP 403"}, {speed: 1.25}, {speed: 1.24}}[attempt]
		attempt++
		return measurement
	})
	if len(saved) != 1 || saved[0].Port != 8443 || !reflect.DeepEqual(dropped, []ScanResult{results[0], results[2]}) || progress != 3 {
		t.Fatalf("saved=%v, dropped=%v, progress=%d", saved, dropped, progress)
	}
	if !reflect.DeepEqual(rejectedSpeeds, []float64{0, 1.24}) || !reflect.DeepEqual(reasons, []string{"HTTP 403", ""}) {
		t.Fatalf("rejected preview speeds=%v, reasons=%v", rejectedSpeeds, reasons)
	}
	if len(logs) != 2 || !strings.Contains(logs[1], "192.0.2.1:8443") {
		t.Fatalf("logs=%q", logs)
	}
}

func TestSpeedRateLimitPausesQueueAndResumesAtInterruptedTarget(t *testing.T) {
	results := []ScanResult{{IP: "192.0.2.1"}, {IP: "192.0.2.2"}, {IP: "192.0.2.3"}, {IP: "192.0.2.4"}}
	responses := []downloadMeasurement{
		{speed: 1},
		{failure: speedRateLimitFailure, retryAfterHeader: "3600"},
		{failure: speedRateLimitFailure, retryAfterHeader: "invalid"},
		{speed: 2},
		{failure: speedRateLimitFailure},
		{speed: 3},
		{speed: 4},
	}
	tester := newSpeedTester(results, nil, 0, 0)
	var measured []SpeedResult
	var attempts []string
	var completed []int
	var waits []time.Duration
	var notices []time.Duration
	var logs []string
	tester.OnComplete = func(rows []SpeedResult) { measured = rows }
	tester.OnProgress = func(done, _ int) { completed = append(completed, done) }
	tester.OnRejected = func(candidate ScanResult, result SpeedResult) {
		t.Errorf("unexpected rejection for %s: %+v", candidate.IP, result)
	}
	tester.OnRateLimit = func(delay time.Duration) { notices = append(notices, delay) }
	tester.OnLog = func(line string) { logs = append(logs, line) }
	tester.runWithWait(func(ip string, _, _ int) downloadMeasurement {
		index := len(attempts)
		attempts = append(attempts, ip)
		if index >= len(responses) {
			t.Fatalf("unexpected attempt for %s", ip)
		}
		return responses[index]
	}, func(delay time.Duration) bool {
		waits = append(waits, delay)
		return true
	})
	if !reflect.DeepEqual(attempts, []string{"192.0.2.1", "192.0.2.2", "192.0.2.2", "192.0.2.2", "192.0.2.3", "192.0.2.3", "192.0.2.4"}) || !reflect.DeepEqual(completed, []int{1, 2, 3, 4}) {
		t.Fatalf("attempted=%v, completed=%v", attempts, completed)
	}
	const betweenTargets = 300 * time.Millisecond
	if !reflect.DeepEqual(waits, []time.Duration{betweenTargets, time.Hour, 2 * time.Minute, betweenTargets, time.Minute, betweenTargets}) || !reflect.DeepEqual(notices, []time.Duration{time.Hour, 2 * time.Minute, time.Minute}) {
		t.Fatalf("waits=%v, notices=%v", waits, notices)
	}
	if len(measured) != 4 || measured[0].IP != "192.0.2.4" || measured[3].IP != "192.0.2.1" {
		t.Fatalf("qualified=%v", measured)
	}
	if len(logs) != 8 || !strings.Contains(logs[2], `Retry-After="3600"`) || !strings.Contains(logs[2], "暂停测速队列") {
		t.Fatalf("rate-limit logs = %q", logs)
	}
}

func TestRetryAfterDelaySupportsHTTPDate(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	if delay, valid := retryAfterDelay("Wed, 09 Dec 2026 12:02:00 GMT", now); !valid || delay != 2*time.Minute {
		t.Fatalf("HTTP date delay = %s, valid = %t", delay, valid)
	}
}

func TestSpeedRateLimitWaitCanBeStopped(t *testing.T) {
	tester := newSpeedTester([]ScanResult{{IP: "192.0.2.1"}, {IP: "192.0.2.2"}, {IP: "192.0.2.3"}}, nil, 0, 0)
	attempts := 0
	var measured []SpeedResult
	tester.OnComplete = func(rows []SpeedResult) { measured = rows }
	tester.OnRateLimit = func(wait time.Duration) {
		if wait != time.Minute {
			t.Errorf("pause=%v, expected 1m", wait)
		}
		tester.Stop()
	}
	tester.run(func(string, int, int) downloadMeasurement {
		attempts++
		if attempts == 1 {
			return downloadMeasurement{speed: 1}
		}
		return downloadMeasurement{failure: speedRateLimitFailure}
	})
	if attempts != 2 || len(measured) != 1 || measured[0].IP != "192.0.2.1" {
		t.Errorf("attempts=%d, measured=%v", attempts, measured)
	}
	app := &App{speedRetryAfter: time.Now().Add(10 * time.Second)}
	if err := app.StartAllScannedSpeedTest(); err == nil || !strings.Contains(err.Error(), "HTTP 429") {
		t.Fatalf("cooldown must prevent another start: %v", err)
	}
}

func TestRateLimitedDownloadKeepsRetryAfterForLogs(t *testing.T) {
	result := measurePipeDownload(time.Second, func(server net.Conn) {
		io.WriteString(server, "HTTP/1.1 429 Too Many Requests\r\nRetry-After: 3600\r\nContent-Length: 0\r\n\r\n")
	})
	if result.retryAfterHeader != "3600" || result.failure != speedRateLimitFailure || result.speed != 0 {
		t.Fatalf("rate-limited response not propagated: %+v", result)
	}
}

func TestDownloadDistinguishesHTTPRejectionAndEmptyResponse(t *testing.T) {
	for _, tc := range []struct {
		response string
		failure  string
	}{
		{"HTTP/1.1 429 Too Many Requests\r\nContent-Length: 0\r\n\r\n", "HTTP 429"},
		{"HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n", "响应无下载数据"},
	} {
		result := measurePipeDownload(time.Second, func(server net.Conn) {
			io.WriteString(server, tc.response)
		})
		if result.speed != 0 || result.failure != tc.failure {
			t.Errorf("result = %+v, want failure %q", result, tc.failure)
		}
	}
}

func TestSlowResponseHeadersDoNotUseDownloadWindow(t *testing.T) {
	result := measurePipeDownload(500*time.Millisecond, func(server net.Conn) {
		time.Sleep(1250 * time.Millisecond)
		io.WriteString(server, "HTTP/1.1 200 OK\r\nContent-Length: 4\r\n\r\n")
		time.Sleep(350 * time.Millisecond)
		io.WriteString(server, "data")
	})
	if result.speed <= 0 || result.failure != "" {
		t.Fatalf("slow headers prevented a valid download sample: %+v", result)
	}
}

func measurePipeDownload(window time.Duration, serve func(net.Conn)) downloadMeasurement {
	client, server := net.Pipe()
	defer client.Close()
	go func() {
		defer server.Close()
		if _, err := http.ReadRequest(bufio.NewReader(server)); err == nil {
			serve(server)
		}
	}()
	return measureDownload(client, window)
}
