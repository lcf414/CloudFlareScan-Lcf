package main

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"
)

type App struct {
	ctx                context.Context
	mu                 sync.Mutex
	currentScanner     *Scanner
	currentSpeedTester *SpeedTester
	lastScanResults    []ScanResult
	lastSpeedResults   []SpeedResult
	speedTestCompleted bool
	speedRetryAfter    time.Time
	lastExportMillis   int64
}

func NewApp() *App {
	return &App{}
}

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
}

func (a *App) StartScan(version, port, maxWorkers, latencyThreshold, v4Sample, v6Sample int) {
	if err := a.startScan(NewScanner(version, port, maxWorkers, latencyThreshold, v4Sample, v6Sample)); err != nil {
		a.EmitLog(err.Error())
	}
}

func (a *App) StartMultiPortScan(version int, ports []int, maxWorkers, latencyThreshold, v4Sample, v6Sample int) error {
	if version != 4 && version != 6 {
		return fmt.Errorf("请选择 IPv4 或 IPv6")
	}
	selected := make([]int, 0, 6)
	for _, port := range ports {
		if !isCloudflareHTTPSPort(port) {
			return fmt.Errorf("端口 %d 不在可选范围内", port)
		}
		if !slices.Contains(selected, port) {
			selected = append(selected, port)
		}
	}
	if len(selected) == 0 {
		return fmt.Errorf("请至少勾选一个端口")
	}
	return a.startScan(newScanner(version, selected, maxWorkers, latencyThreshold, v4Sample, v6Sample))
}

func (a *App) startScan(scanner *Scanner) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.currentScanner != nil || a.currentSpeedTester != nil {
		return fmt.Errorf("已有任务正在执行，请先停止")
	}
	a.currentScanner = scanner
	a.lastScanResults = nil
	a.lastSpeedResults = nil
	a.speedTestCompleted = false
	a.EmitLog(fmt.Sprintf("开始 IPv%d 扫描，并发 %d，延迟上限 %d ms，V4 采样 %d，V6 采样 %d",
		scanner.Version, scanner.MaxWorkers, scanner.LatencyThreshold, scanner.V4Sample, scanner.V6Sample))
	scanner.OnLog = a.EmitLog
	scanner.OnProgress = func(current, total, found int, speed float64) {
		runtime.EventsEmit(a.ctx, "scan-progress", current, total, found, speed)
	}
	scanner.OnResult = func(result ScanResult) {
		runtime.EventsEmit(a.ctx, "scan-result", result)
	}
	go func() {
		results := scanner.Run()
		a.mu.Lock()
		defer a.mu.Unlock()
		a.lastScanResults = results
		a.currentScanner = nil
		runtime.EventsEmit(a.ctx, "scan-completed", results)
	}()
	return nil
}

func (a *App) StopScan() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.currentScanner != nil {
		a.currentScanner.Stop()
		a.EmitLog("正在停止扫描...")
	}
}

func (a *App) StartFullSpeedTest(_ int, port int) {
	if err := a.startSpeedTest(nil, 0, port, 0); err != nil {
		a.EmitLog(err.Error())
	}
}

func (a *App) StartRegionSpeedTest(regionCode string, maxCount, port int) {
	var regions []string
	if regionCode != "" {
		regions = []string{strings.ToUpper(regionCode)}
	}
	if err := a.startSpeedTest(regions, maxCount, port, 0); err != nil {
		a.EmitLog(err.Error())
	}
}

// StartScannedSpeedTest 保留原有调用入口。
func (a *App) StartScannedSpeedTest(_ int) error {
	return a.StartAllScannedSpeedTest()
}

func (a *App) StartAllScannedSpeedTest() error {
	return a.startSpeedTest(nil, 0, 0, 0)
}

func (a *App) StartMultiRegionSpeedTest(regionCodes []string, maxCount int) error {
	regions := normalizedRegions(regionCodes)
	if len(regions) == 0 {
		return fmt.Errorf("请至少勾选一个地区")
	}
	return a.startSpeedTest(regions, maxCount, 0, 0)
}

// 空地区列表表示完全测速。
func (a *App) StartFilteredSpeedTest(regionCodes []string, maxCount int, minimumSpeedMBps float64) error {
	return a.startFilteredSpeedTest(regionCodes, maxCount, minimumSpeedMBps, nil)
}

func (a *App) StartCountryFilteredSpeedTest(regionCodes []string, minimumSpeedMBps float64, countryLimits map[string]float64) error {
	if len(countryLimits) == 0 {
		return fmt.Errorf("请设置国家延迟上限")
	}
	return a.startFilteredSpeedTest(regionCodes, 0, minimumSpeedMBps, countryLimits)
}

func (a *App) startFilteredSpeedTest(regionCodes []string, maxCount int, minimumSpeedMBps float64, countryLimits map[string]float64) error {
	if minimumSpeedMBps < 0 || math.IsNaN(minimumSpeedMBps) || math.IsInf(minimumSpeedMBps, 0) {
		return fmt.Errorf("最低下载速度必须为大于或等于 0 的数字")
	}
	for _, limit := range countryLimits {
		if limit <= 0 || math.IsNaN(limit) || math.IsInf(limit, 0) {
			return fmt.Errorf("国家延迟上限必须为大于 0 的数字")
		}
	}
	regions := normalizedRegions(regionCodes)
	if len(regionCodes) > 0 && len(regions) == 0 {
		return fmt.Errorf("请至少勾选一个地区")
	}
	return a.startSpeedTestWithCountryLimits(regions, maxCount, 0, minimumSpeedMBps, countryLimits)
}

func normalizedRegions(regionCodes []string) []string {
	regions := make([]string, 0, len(regionCodes))
	for _, raw := range regionCodes {
		if code := recognizedRegionCode(raw); code != "" && !slices.Contains(regions, code) {
			regions = append(regions, code)
		}
	}
	return regions
}

func (a *App) startSpeedTest(regions []string, maxCount, port int, minimumSpeedMBps float64) error {
	return a.startSpeedTestWithCountryLimits(regions, maxCount, port, minimumSpeedMBps, nil)
}

func (a *App) startSpeedTestWithCountryLimits(regions []string, maxCount, port int, minimumSpeedMBps float64, countryLimits map[string]float64) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.currentScanner != nil || a.currentSpeedTester != nil {
		return fmt.Errorf("请先停止当前任务")
	}
	if delay := time.Until(a.speedRetryAfter); delay > 0 {
		return fmt.Errorf("Cloudflare 测速服务限流（HTTP 429），请等待 %s 后再试", max(time.Second, delay.Round(time.Second)))
	}
	if len(a.lastScanResults) == 0 {
		return fmt.Errorf("没有可用的 IP，请先进行扫描")
	}
	if len(regions) > 0 && countryLimits == nil {
		limit := 0
		for _, result := range a.lastScanResults {
			if slices.Contains(regions, strings.ToUpper(result.IataCode)) {
				limit++
			}
		}
		if limit == 0 {
			return fmt.Errorf("所选地区没有可用结果")
		}
		if maxCount < 1 || maxCount > limit {
			return fmt.Errorf("测速数量必须在 1–%d 之间", limit)
		}
	}

	tester := newSpeedTester(a.lastScanResults, regions, maxCount, port)
	tester.countryLatencyLimits = countryLimits
	if countryLimits != nil && len(tester.targets()) == 0 {
		return fmt.Errorf("没有符合国家延迟上限的线路，请调高上限后重试")
	}
	tester.minimumSpeedMBps = minimumSpeedMBps
	a.currentSpeedTester = tester
	// 测速结束后删除不合格候选，尚未测完的候选继续保留。
	type address struct {
		ip   string
		port int
	}
	rejected := make(map[address]struct{})
	tester.OnRejected = func(candidate ScanResult, result SpeedResult) {
		rejected[address{candidate.IP, candidate.Port}] = struct{}{}
		runtime.EventsEmit(a.ctx, "speed-rejected", result)
	}
	tester.OnLog = a.EmitLog
	tester.OnResult = func(result SpeedResult) {
		runtime.EventsEmit(a.ctx, "speed-result", result)
	}
	tester.OnProgress = func(current, total int) {
		runtime.EventsEmit(a.ctx, "speed-progress", current, total)
	}
	tester.OnRateLimit = func(delay time.Duration) {
		retryAt := time.Now().Add(delay)
		a.mu.Lock()
		a.speedRetryAfter = retryAt
		a.mu.Unlock()
		runtime.EventsEmit(a.ctx, "speed-rate-limit", retryAt.UnixMilli())
	}
	tester.OnComplete = func(results []SpeedResult) {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.currentSpeedTester = nil
		a.lastSpeedResults = results
		a.speedTestCompleted = true
		if len(rejected) > 0 {
			a.lastScanResults = slices.DeleteFunc(slices.Clone(a.lastScanResults), func(result ScanResult) bool {
				_, discard := rejected[address{result.IP, result.Port}]
				return discard
			})
		}
		runtime.EventsEmit(a.ctx, "speed-completed", results, a.lastScanResults)
	}
	go tester.Run()
	return nil
}

func (a *App) StopSpeedTest() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.currentSpeedTester != nil {
		a.currentSpeedTester.Stop()
		a.EmitLog("正在停止测速...")
	}
}

func (a *App) EmitLog(msg string) {
	runtime.EventsEmit(a.ctx, "log-message", msg)
}

func (a *App) GetChineseName(iataCode string) string {
	return GetChineseName(iataCode)
}
