package main

import (
	"bytes"
	"encoding/csv"
	"reflect"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"
)

func TestExportFormatsAndLayouts(t *testing.T) {
	results := []SpeedResult{{
		IP: "2001:db8::1", Port: 8443, IataCode: "SIN", ChineseName: "新加坡",
		LatencyMs: 35, DownloadSpeed: 12, TestType: "地区测速",
	}}
	for _, scenario := range []struct {
		name              string
		compact, measured bool
		csvHeader, csvRow []string
		txt               string
	}{
		{"测过默认", false, true,
			[]string{"排名", "IP地址", "地区码", "地区", "延迟(ms)", "下载速度(MB/s)", "端口", "测速类型"},
			[]string{"1", "2001:db8::1", "SIN", "新加坡", "35.00", "12.00", "8443", "地区测速"},
			"[2001:db8::1]:8443#SIN 新加坡 (35ms  12MB/s)\n"},
		{"仅扫描默认", false, false,
			[]string{"排名", "IP地址", "地区码", "地区", "延迟(ms)", "下载速度(MB/s)", "端口", "测速类型"},
			[]string{"1", "2001:db8::1", "SIN", "新加坡", "35.00", "", "8443", "扫描"},
			"[2001:db8::1]:8443#SIN 新加坡 (35ms)\n"},
		{"测过精简", true, true,
			[]string{"排名", "IP地址", "地区码", "地区", "端口"},
			[]string{"1", "2001:db8::1", "SIN", "SG-SIN", "8443"},
			"[2001:db8::1]:8443#SG-SIN\n"},
		{"仅扫描精简", true, false,
			[]string{"排名", "IP地址", "地区码", "地区", "端口"},
			[]string{"1", "2001:db8::1", "SIN", "SG-SIN", "8443"},
			"[2001:db8::1]:8443#SG-SIN\n"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			row := results[0]
			if !scenario.measured {
				row.TestType = "扫描"
			}
			var output bytes.Buffer
			layout := exportOptions{compact: scenario.compact, measured: scenario.measured}
			if err := writeCSVResults(&output, []SpeedResult{row}, layout); err != nil {
				t.Fatal(err)
			}
			decoder := transform.NewReader(&output, simplifiedchinese.GBK.NewDecoder())
			lines, err := csv.NewReader(decoder).ReadAll()
			if err != nil || !reflect.DeepEqual(lines, [][]string{scenario.csvHeader, scenario.csvRow}) {
				t.Fatalf("CSV output = %q, error = %v", lines, err)
			}
			var text strings.Builder
			if err := writeTXTResults(&text, []SpeedResult{row}, layout); err != nil || text.String() != scenario.txt {
				t.Fatalf("TXT output = %q, error = %v", text.String(), err)
			}
		})
	}
}

func TestCompactRegionLabelUsesEachRowsColo(t *testing.T) {
	results := []SpeedResult{
		{IP: "192.0.2.1", Port: 443, IataCode: "HKG"},
		{IP: "192.0.2.2", Port: 2053, IataCode: "SJC"},
		{IP: "192.0.2.3", Port: 8443, IataCode: " nrt "},
		{IP: "192.0.2.4", Port: 443, IataCode: "ZZZ"},
		{IP: "192.0.2.5", Port: 443},
	}
	var output strings.Builder
	if err := writeTXTResults(&output, results, exportOptions{compact: true}); err != nil {
		t.Fatal(err)
	}
	expected := "192.0.2.1:443#HK-HKG\n" +
		"192.0.2.2:2053#US-SJC\n" +
		"192.0.2.3:8443#JP-NRT\n" +
		"192.0.2.4:443#ZZZ\n" +
		"192.0.2.5:443#UNKNOWN\n"
	if output.String() != expected {
		t.Fatalf("compact export = %q", output.String())
	}
	for code := range airportCodes {
		if len(countryByColo[code]) != 2 {
			t.Errorf("missing country code for built-in colo %s", code)
		}
	}
	if compactRegionLabel("CDG") != "FR-CDG" || compactRegionLabel("LHR") != "GB-LHR" {
		t.Fatal("expected canonical country abbreviations for France and the UK")
	}
}

func TestCurrentExportResultsCanUseScanOnly(t *testing.T) {
	scanned := make([]ScanResult, 503)
	for index := range scanned {
		scanned[index] = ScanResult{IP: "192.0.2.1", Port: 443, IataCode: "SJC", LatencyMs: float64(len(scanned) - index)}
	}
	scanned = append(scanned, ScanResult{IP: "192.0.2.3", IataCode: "UNKNOWN", LatencyMs: 0.5})
	app := &App{lastScanResults: scanned}
	rows, measured := app.currentExportResults(nil)
	if measured || len(rows) != 503 || rows[0].LatencyMs != 1 || rows[502].LatencyMs != 503 || rows[0].TestType != "扫描" {
		t.Fatal("scan-only export did not retain all recognized results ordered by latency")
	}
	limited, tested, err := app.selectExportResults(map[string]bool{"SJC": true}, 501)
	if err != nil || tested || len(limited) != 501 || limited[500].LatencyMs != 501 {
		t.Fatalf("explicit export count: %d rows, measured=%v, error=%v", len(limited), tested, err)
	}
	app.speedTestCompleted = true
	app.lastSpeedResults = []SpeedResult{
		{IP: "192.0.2.3", Port: 443, IataCode: "UNKNOWN", DownloadSpeed: 20},
		{IP: "192.0.2.2", Port: 8443, IataCode: " sin ", ChineseName: "未知地区", DownloadSpeed: 12},
	}
	rows, measured = app.currentExportResults(nil)
	if !measured || len(rows) != 1 || rows[0].Port != 8443 || rows[0].DownloadSpeed != 12 || rows[0].IataCode != "SIN" || rows[0].ChineseName != "新加坡" {
		t.Fatalf("export did not prefer current speed results: %+v", rows)
	}
	app.lastSpeedResults = app.lastSpeedResults[:1]
	rows, measured = app.currentExportResults(nil)
	if !measured || len(rows) != 0 {
		t.Fatalf("post-test export returned unmeasured scan results: measured=%v count=%d", measured, len(rows))
	}
	app.lastScanResults = scanned[len(scanned)-1:]
	if _, err := app.ExportCurrentResults("txt", "compact"); err == nil || !strings.Contains(err.Error(), "没有识别到地区") {
		t.Fatalf("only unknown regions: error = %v", err)
	}
}

func TestExportRegionSelectionFiltersBeforeLimiting(t *testing.T) {
	const count = 525
	scanned := make([]ScanResult, count+1)
	measured := make([]SpeedResult, count+1)
	for index := 0; index < count; index++ {
		scanned[index] = ScanResult{IataCode: "SJC", LatencyMs: 10}
		measured[index] = SpeedResult{IataCode: "SJC", DownloadSpeed: 20}
	}
	scanned[count] = ScanResult{IP: "192.0.2.1", IataCode: "SIN", LatencyMs: 50}
	measured[count] = SpeedResult{IP: "192.0.2.2", IataCode: "SIN", DownloadSpeed: 5}
	selected := map[string]bool{"SIN": true}
	app := &App{lastScanResults: scanned}
	rows, fromSpeedTest := app.currentExportResults(selected)
	if fromSpeedTest || len(rows) != 1 || rows[0].IP != "192.0.2.1" {
		t.Fatalf("filtered scan results = %+v", rows)
	}
	app.lastSpeedResults = measured
	app.speedTestCompleted = true
	if all, tested := app.currentExportResults(nil); !tested || len(all) != count+1 || all[count].DownloadSpeed != 5 {
		t.Fatalf("unlimited measured results = %d, measured=%v", len(all), tested)
	}
	rows, fromSpeedTest = app.currentExportResults(selected)
	if !fromSpeedTest || len(rows) != 1 || rows[0].IP != "192.0.2.2" {
		t.Fatalf("filtered speed test results = %+v", rows)
	}
	if _, err := app.ExportCurrentRegionResults("csv", "default", nil); err == nil {
		t.Fatal("export accepted an empty region selection")
	}
	if _, err := app.ExportLimitedRegionResults("txt", "compact", []string{"SIN"}, 2); err == nil || !strings.Contains(err.Error(), "1–1") {
		t.Fatalf("out-of-range count = %v", err)
	}
	if _, err := app.ExportLimitedRegionResults("csv", "default", []string{"SIN"}, 0); err == nil {
		t.Fatal("export accepted zero as a requested count")
	}
}

func TestExportFileTimestampIncludesTimeAndAvoidsSameMillisecond(t *testing.T) {
	app := NewApp()
	location := time.FixedZone("UTC+8", 8*60*60)
	now := time.Date(2026, 11, 25, 23, 59, 59, 999_123_000, location)
	if got := app.exportFileTimestamp(now); got != "20261125_235959_999" {
		t.Fatalf("first export timestamp = %q", got)
	}
	if got := app.exportFileTimestamp(now); got != "20261126_000000_000" {
		t.Fatalf("same-millisecond export timestamp = %q", got)
	}
}

func TestPreviewExportUsesSameTextAsFile(t *testing.T) {
	app := &App{lastScanResults: []ScanResult{
		{IP: "192.0.2.1", Port: 443, IataCode: "SIN", LatencyMs: 20},
		{IP: "192.0.2.2", Port: 8443, IataCode: "SIN", LatencyMs: 10},
		{IP: "192.0.2.3", Port: 443, IataCode: "HKG", LatencyMs: 1},
	}}
	text, err := app.PreviewLimitedRegionResults("txt", "compact", []string{"SIN"}, 1)
	if err != nil || text != "192.0.2.2:8443#SG-SIN\n" {
		t.Fatalf("TXT preview = %q, error = %v", text, err)
	}
	text, err = app.PreviewLimitedRegionResults("csv", "default", []string{"SIN"}, 1)
	if err != nil || !strings.Contains(text, "\r\n1,192.0.2.2,SIN,新加坡,10.00,,8443,扫描\r\n") || strings.Count(text, "\r\n") != 2 {
		t.Fatalf("CSV preview = %q, error = %v", text, err)
	}
	if _, err := app.PreviewLimitedRegionResults("txt", "compact", []string{"SIN"}, 3); err == nil {
		t.Fatal("preview accepted a count greater than the exportable rows")
	}
}

func TestOptionalExportAttribution(t *testing.T) {
	app := &App{lastScanResults: []ScanResult{{IP: "2606:4700::1", Port: 443, IataCode: "SIN"}}}
	txt, err := app.PreviewLimitedRegionResultsWithAttribution("txt", "compact", []string{"SIN"}, 1, true)
	if err != nil || txt != "[2606:4700::1]:443#SG-SIN | SIN（新加坡） / Cloudflare\n" {
		t.Fatalf("TXT preview with attribution = %q, error = %v", txt, err)
	}
	csvPreview, err := app.PreviewLimitedRegionResultsWithAttribution("csv", "compact", []string{"SIN"}, 1, true)
	if err != nil || !strings.Contains(csvPreview, "端口,机房 / 商家\r\n") || !strings.Contains(csvPreview, ",SIN（新加坡） / Cloudflare\r\n") {
		t.Fatalf("CSV preview with attribution = %q, error = %v", csvPreview, err)
	}
	rows, _ := app.currentExportResults(nil)
	var csvFile bytes.Buffer
	if err := writeCSVResults(&csvFile, rows, exportOptions{compact: true, includeAttribution: true}); err != nil {
		t.Fatal(err)
	}
	decoded, err := simplifiedchinese.GBK.NewDecoder().Bytes(csvFile.Bytes())
	if err != nil || string(decoded) != csvPreview {
		t.Fatalf("CSV file and preview differ: decoded=%q error=%v", decoded, err)
	}
}

func TestSiteAttributionUnknownAndPublishedRanges(t *testing.T) {
	for _, test := range []struct{ ip, region, want string }{
		{"104.16.0.1", "SIN", "SIN（新加坡） / Cloudflare"},
		{"::ffff:104.16.0.1", "UNKNOWN", "机房未识别 / Cloudflare"},
		{"104.28.0.1", "HKG", "HKG（香港） / 商家未知"},
		{"192.0.2.1", "UNKNOWN", "机房未识别 / 商家未知"},
	} {
		if got := siteAttribution(test.ip, test.region, ""); got != test.want {
			t.Errorf("attribution for %s = %q, want %q", test.ip, got, test.want)
		}
	}
}
