package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const githubRepository = "lcf414/CloudFlareScan-Lcf"
const latestReleaseAPI = "https://api.github.com/repos/" + githubRepository + "/releases/latest"
const releasePage = "https://github.com/" + githubRepository + "/releases/tag/"

//go:embed wails.json
var projectConfig []byte

var releaseVersionPattern = regexp.MustCompile(`(?i)^(?:CloudFlareScan-Lcf)?v?([0-9]+)\.([0-9]+)(?:\.([0-9]+))?$`)

type UpdateCheckResult struct {
	Status         string `json:"status"`
	CurrentVersion string `json:"currentVersion"`
	Version        string `json:"version,omitempty"`
	URL            string `json:"url,omitempty"`
}

func (a *App) CheckForUpdate() UpdateCheckResult {
	var config struct {
		Info struct {
			ProductVersion string `json:"productVersion"`
		} `json:"info"`
	}
	if err := json.Unmarshal(projectConfig, &config); err != nil {
		return UpdateCheckResult{Status: "unavailable"}
	}
	return checkForUpdate(&http.Client{Timeout: 6 * time.Second}, latestReleaseAPI, config.Info.ProductVersion)
}

func parseReleaseVersion(value string) ([3]int, bool) {
	var version [3]int
	parts := releaseVersionPattern.FindStringSubmatch(value)
	if parts == nil {
		return version, false
	}
	for index, part := range parts[1:] {
		if part == "" {
			continue
		}
		number, err := strconv.Atoi(part)
		if err != nil {
			return version, false
		}
		version[index] = number
	}
	return version, true
}

func checkForUpdate(client *http.Client, endpoint, currentVersion string) UpdateCheckResult {
	result := UpdateCheckResult{Status: "unavailable", CurrentVersion: currentVersion}
	current, ok := parseReleaseVersion(currentVersion)
	if !ok {
		return result
	}
	request, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return result
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	request.Header.Set("User-Agent", "CloudFlareScan-Lcf/"+currentVersion)
	response, err := client.Do(request)
	if err != nil {
		return result
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound {
		result.Status = "no-release"
		return result
	}
	if response.StatusCode != http.StatusOK {
		return result
	}
	var release struct {
		TagName    string `json:"tag_name"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&release); err != nil {
		return result
	}
	if release.Draft || release.Prerelease {
		result.Status = "no-release"
		return result
	}
	tag := strings.TrimSpace(release.TagName)
	latest, ok := parseReleaseVersion(tag)
	if !ok {
		return result
	}
	if slices.Compare(latest[:], current[:]) <= 0 {
		result.Status = "current"
		return result
	}
	result.Status = "available"
	result.Version = fmt.Sprintf("%d.%d.%d", latest[0], latest[1], latest[2])
	result.URL = releasePage + tag
	return result
}
