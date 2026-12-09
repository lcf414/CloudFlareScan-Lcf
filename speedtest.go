package main

import (
	"bufio"
	"cmp"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// SpeedResult 测速结果
type SpeedResult struct {
	IP            string  `json:"ip"`
	Port          int     `json:"port"`
	LatencyMs     float64 `json:"latencyMs"`
	DownloadSpeed float64 `json:"downloadSpeed"`
	IataCode      string  `json:"iataCode"`
	CountryCode   string  `json:"countryCode"`
	ChineseName   string  `json:"chineseName"`
	Attribution   string  `json:"attribution"`
	TestType      string  `json:"testType"`
	FailureReason string  `json:"failureReason,omitempty"`
}

type downloadMeasurement struct {
	speed            float64
	failure          string
	retryAfterHeader string
}

const (
	speedRateLimitFailure   = "HTTP 429"
	initialSpeedRetryDelay  = time.Minute
	maximumSpeedRetryDelay  = 15 * time.Minute
	countrySpeedTargetLimit = 50
)

// SpeedTester 测速器（串行版本）
type SpeedTester struct {
	AllResults           []ScanResult
	Regions              []string
	MaxCount             int
	Port                 int
	minimumSpeedMBps     float64
	countryLatencyLimits map[string]float64
	stopped              chan struct{}
	stopOnce             sync.Once
	OnLog                func(msg string)
	OnResult             func(result SpeedResult)
	OnRejected           func(candidate ScanResult, result SpeedResult)
	OnProgress           func(current, total int)
	OnRateLimit          func(delay time.Duration)
	OnComplete           func(results []SpeedResult)
}

// NewSpeedTester 创建测速器
func NewSpeedTester(allResults []ScanResult, regionCode string, maxCount, port int) *SpeedTester {
	var regions []string
	if regionCode != "" {
		regions = []string{strings.ToUpper(regionCode)}
	}
	return newSpeedTester(allResults, regions, maxCount, port)
}

func newSpeedTester(allResults []ScanResult, regions []string, maxCount, port int) *SpeedTester {
	return &SpeedTester{
		AllResults: allResults,
		Regions:    regions,
		MaxCount:   maxCount,
		Port:       port,
		stopped:    make(chan struct{}),
	}
}

// Stop 停止测速
func (st *SpeedTester) Stop() {
	st.stopOnce.Do(func() { close(st.stopped) })
}

func (st *SpeedTester) targets() []ScanResult {
	sorted := slices.Clone(st.AllResults)
	limit := st.MaxCount
	if st.countryLatencyLimits != nil {
		limit = countrySpeedTargetLimit
		sorted = slices.DeleteFunc(sorted, func(result ScanResult) bool {
			country := strings.ToUpper(strings.TrimSpace(result.CountryCode))
			limit, ok := st.countryLatencyLimits[country]
			return !ok || result.LatencyMs > limit
		})
	}
	sortResultsByLatency(sorted)
	if len(st.Regions) == 0 {
		if st.countryLatencyLimits != nil {
			return sorted[:min(len(sorted), limit)]
		}
		return sorted
	}
	byRegion := make(map[string][]ScanResult, len(st.Regions))
	for _, region := range st.Regions {
		byRegion[region] = nil
	}
	for _, result := range sorted {
		region := strings.ToUpper(strings.TrimSpace(result.IataCode))
		if queue, selected := byRegion[region]; selected {
			byRegion[region] = append(queue, result)
		}
	}
	// 轮流从各地区取延迟最低的剩余条目，使较小的总数也能覆盖多个地区。
	limit = min(limit, len(sorted))
	targets := make([]ScanResult, 0, limit)
	active := slices.Clone(st.Regions)
	for len(active) > 0 {
		next := active[:0]
		for _, region := range active {
			queue := byRegion[region]
			if len(queue) == 0 {
				continue
			}
			if len(targets) == limit {
				return targets
			}
			targets = append(targets, queue[0])
			if len(queue) > 1 {
				byRegion[region] = queue[1:]
				next = append(next, region)
			}
		}
		active = next
	}
	return targets
}

// Run 执行测速（串行，一个一个测）
func (st *SpeedTester) Run() {
	st.run(st.downloadSpeedSocket)
}

func (st *SpeedTester) run(download func(ip string, port, timeoutSec int) downloadMeasurement) {
	st.runWithWait(download, st.wait)
}

func (st *SpeedTester) runWithWait(download func(ip string, port, timeoutSec int) downloadMeasurement, wait func(time.Duration) bool) {
	targets := st.targets()
	testType := "完全测速"
	if len(st.Regions) > 0 {
		testType = "地区测速"
		st.log(fmt.Sprintf("地区测速 %s", strings.Join(st.Regions, "、")))
	}

	total := len(targets)
	st.log(fmt.Sprintf("将对 %d 个地址与端口组合进行测速", total))

	speedResults := make([]SpeedResult, 0)
targetLoop:
	for idx, target := range targets {
		if st.isStopped() {
			break
		}
		port := target.Port
		if st.Port != 0 {
			port = st.Port
		}
		// 测速：下载 50MB，超时 3 秒
		measurement := download(target.IP, port, 3)
		fallback := initialSpeedRetryDelay
		for measurement.failure == speedRateLimitFailure {
			delay, valid := retryAfterDelay(measurement.retryAfterHeader, time.Now())
			retryHint := fmt.Sprintf("服务器 Retry-After=%.96q", measurement.retryAfterHeader)
			if !valid {
				delay = fallback
				retryHint = "服务器未提供有效的 Retry-After"
			}
			delay = max(time.Second, delay)
			st.log(fmt.Sprintf("第 %d/%d 条收到 HTTP 429，%s。暂停测速队列，等待 %s 后从本条继续。",
				idx+1, total, retryHint, delay.Round(time.Second)))
			if st.OnRateLimit != nil {
				st.OnRateLimit(delay)
			}
			if !wait(delay) || st.isStopped() {
				break targetLoop
			}
			fallback = min(2*fallback, maximumSpeedRetryDelay)
			measurement = download(target.IP, port, 3)
		}
		speed := measurement.speed
		if speed < 0 || math.IsNaN(speed) || math.IsInf(speed, 0) {
			speed = 0
		}
		iata := target.IataCode
		if iata == "" {
			iata = "UNKNOWN"
		}
		chName := GetChineseName(iata)
		result := SpeedResult{
			IP: target.IP, Port: port, LatencyMs: target.LatencyMs, DownloadSpeed: speed,
			IataCode: iata, CountryCode: countryByColo[strings.ToUpper(iata)], ChineseName: chName, TestType: testType,
			Attribution:   siteAttribution(target.IP, iata, chName),
			FailureReason: measurement.failure,
		}
		if speed > 0 && speed >= st.minimumSpeedMBps {
			speedResults = append(speedResults, result)
			if st.OnResult != nil {
				st.OnResult(result)
			}
			if iata == "UNKNOWN" {
				chName = "未识别"
			}
			st.log(fmt.Sprintf("[%d/%d] %s · %.2f MB/s · 地区 %s", idx+1, total,
				net.JoinHostPort(target.IP, strconv.Itoa(port)), speed, chName))
		} else if st.OnRejected != nil {
			st.OnRejected(target, result)
		}
		if st.OnProgress != nil {
			st.OnProgress(idx+1, total)
		}
		// 测完一个稍作等待，避免服务端限流
		if idx+1 < total && !wait(300*time.Millisecond) {
			break
		}
	}

	sortResultsBySpeedDesc(speedResults)
	if st.OnComplete != nil {
		st.OnComplete(speedResults)
	}
}

func retryAfterDelay(value string, now time.Time) (time.Duration, bool) {
	value = strings.TrimSpace(value)
	if seconds, err := strconv.ParseUint(value, 10, 64); err == nil {
		return time.Duration(min(seconds, uint64(math.MaxInt64/int64(time.Second)))) * time.Second, true
	}
	when, err := http.ParseTime(value)
	if err != nil {
		return 0, false
	}
	return max(0, when.Sub(now)), true
}

func (st *SpeedTester) isStopped() bool {
	select {
	case <-st.stopped:
		return true
	default:
		return false
	}
}

func (st *SpeedTester) wait(delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-st.stopped:
		return false
	case <-timer.C:
		return true
	}
}

// downloadSpeedSocket 使用原始 socket 测速（硬编码 Cloudflare 默认地址）
func (st *SpeedTester) downloadSpeedSocket(ip string, port int, timeoutSec int) downloadMeasurement {
	const connectTimeout = 3 * time.Second
	deadline := time.Now().Add(connectTimeout)
	addr := net.JoinHostPort(ip, strconv.Itoa(port))
	conn, err := net.DialTimeout("tcp", addr, connectTimeout)
	if err != nil {
		return downloadError("TCP 连接", err)
	}
	defer conn.Close()
	if isCloudflareHTTPSPort(port) {
		secure := tls.Client(conn, &tls.Config{
			InsecureSkipVerify: true,
			ServerName:         "speed.cloudflare.com",
		})
		secure.SetDeadline(deadline)
		if err := secure.Handshake(); err != nil {
			return downloadError("TLS 握手", err)
		}
		conn = secure
	}
	return measureDownload(conn, time.Duration(timeoutSec)*time.Second)
}

func measureDownload(conn net.Conn, window time.Duration) downloadMeasurement {
	const request = "GET /__down?bytes=50000000 HTTP/1.1\r\nHost: speed.cloudflare.com\r\nUser-Agent: Mozilla/5.0\r\nAccept: */*\r\nConnection: close\r\n\r\n"
	conn.SetDeadline(time.Now().Add(window + time.Second))
	if _, err := io.WriteString(conn, request); err != nil {
		return downloadError("发送下载请求", err)
	}

	response, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		return downloadError("等待下载响应", err)
	}
	if response.StatusCode == http.StatusTooManyRequests {
		return downloadMeasurement{
			failure:          speedRateLimitFailure,
			retryAfterHeader: strings.TrimSpace(response.Header.Get("Retry-After")),
		}
	}
	if response.StatusCode != http.StatusOK {
		return downloadMeasurement{failure: fmt.Sprintf("HTTP %d", response.StatusCode)}
	}

	start := time.Now()
	conn.SetReadDeadline(start.Add(window))
	var downloaded int64
	var readErr error
	buf := make([]byte, 8192)
	for time.Since(start) < window {
		n, err := response.Body.Read(buf)
		downloaded += int64(n)
		if err != nil {
			readErr = err
			break
		}
	}
	if downloaded == 0 {
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return downloadError("读取下载数据", readErr)
		}
		return downloadMeasurement{failure: "响应无下载数据"}
	}
	elapsed := max(time.Since(start).Seconds(), 0.1)
	return downloadMeasurement{speed: float64(downloaded) / (1024 * 1024) / elapsed}
}

func downloadError(stage string, err error) downloadMeasurement {
	var networkError net.Error
	if errors.As(err, &networkError) && networkError.Timeout() {
		return downloadMeasurement{failure: stage + "超时"}
	}
	return downloadMeasurement{failure: stage + "失败"}
}

func (st *SpeedTester) log(msg string) {
	if st.OnLog != nil {
		st.OnLog(msg)
	}
}

// 辅助排序函数
func sortResultsByLatency(results []ScanResult) {
	slices.SortStableFunc(results, func(a, b ScanResult) int { return cmp.Compare(a.LatencyMs, b.LatencyMs) })
}

func sortResultsBySpeedDesc(results []SpeedResult) {
	slices.SortStableFunc(results, func(a, b SpeedResult) int { return cmp.Compare(b.DownloadSpeed, a.DownloadSpeed) })
}
