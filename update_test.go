package main

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type releaseTransport func(*http.Request) (*http.Response, error)

func (transport releaseTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

func TestCheckForUpdate(t *testing.T) {
	for _, test := range []struct {
		name, response, want, wantStatus string
		status                           int
	}{
		{"newer", `{"tag_name":"v1.0.10","html_url":"https://example.com"}`, "1.0.10", "available", http.StatusOK},
		{"equal", `{"tag_name":"v1.0.1"}`, "", "current", http.StatusOK},
		{"older legacy tag", `{"tag_name":"CloudFlareScan-LcfV1.0"}`, "", "current", http.StatusOK},
		{"prerelease", `{"tag_name":"v2.0.0","prerelease":true}`, "", "no-release", http.StatusOK},
		{"malformed", `{"tag_name":"v2.0.0/unknown"}`, "", "unavailable", http.StatusOK},
		{"missing public release", `{"message":"Not Found"}`, "", "no-release", http.StatusNotFound},
		{"rate limited", `{"message":"rate limit exceeded"}`, "", "unavailable", http.StatusTooManyRequests},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := &http.Client{Transport: releaseTransport(func(request *http.Request) (*http.Response, error) {
				if request.URL.String() != latestReleaseAPI || request.Method != http.MethodGet || request.Header.Get("Authorization") != "" {
					t.Fatalf("unexpected request: %s %s", request.Method, request.URL)
				}
				return &http.Response{StatusCode: test.status, Body: io.NopCloser(strings.NewReader(test.response))}, nil
			})}
			got := checkForUpdate(client, latestReleaseAPI, "1.0.1")
			if got.Status != test.wantStatus || got.CurrentVersion != "1.0.1" {
				t.Fatalf("update status = %+v, want %s for 1.0.1", got, test.wantStatus)
			}
			if test.want == "" {
				if got.Version != "" || got.URL != "" {
					t.Fatalf("unexpected update: %+v", got)
				}
			} else if got.Version != test.want || got.URL != releasePage+"v"+test.want {
				t.Fatalf("update = %+v, want %s on the project's release page", got, test.want)
			}
		})
	}
	client := &http.Client{Transport: releaseTransport(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("offline")
	})}
	if got := checkForUpdate(client, latestReleaseAPI, "1.0.1"); got.Status != "unavailable" || got.URL != "" {
		t.Fatalf("offline check returned an unexpected result: %+v", got)
	}
}
