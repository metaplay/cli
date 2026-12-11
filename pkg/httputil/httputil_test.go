/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package httputil

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-resty/resty/v2"
)

func TestIsRetryableError(t *testing.T) {
	dialErr := &url.Error{Op: "Post", URL: "https://x", Err: &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}}
	proxyErr := &url.Error{Op: "Post", URL: "https://x", Err: &net.OpError{Op: "proxyconnect", Net: "tcp", Err: &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}}}
	resetErr := &url.Error{Op: "Post", URL: "https://x", Err: &net.OpError{Op: "read", Net: "tcp", Err: errors.New("connection reset by peer")}}
	response := func(method string, status int) *resty.Response {
		return &resty.Response{Request: &resty.Request{Method: method}, RawResponse: &http.Response{StatusCode: status}}
	}
	failed := func(method string) *resty.Response {
		return &resty.Response{Request: &resty.Request{Method: method}}
	}

	cases := []struct {
		name string
		resp *resty.Response
		err  error
		want bool
	}{
		{"GET 503", response(http.MethodGet, http.StatusServiceUnavailable), nil, true},
		{"GET connection reset", failed(http.MethodGet), resetErr, true},
		{"GET 404", response(http.MethodGet, http.StatusNotFound), nil, false},
		{"POST 504 may have been processed", response(http.MethodPost, http.StatusGatewayTimeout), nil, false},
		{"POST 500 may have been processed", response(http.MethodPost, http.StatusInternalServerError), nil, false},
		{"POST connection reset after sending", failed(http.MethodPost), resetErr, false},
		{"POST connection could not be opened", failed(http.MethodPost), dialErr, true},
		{"POST proxy connection could not be opened", failed(http.MethodPost), proxyErr, true},
		{"POST 429 was refused", response(http.MethodPost, http.StatusTooManyRequests), nil, true},
		{"PUT 503", response(http.MethodPut, http.StatusServiceUnavailable), nil, false},
		{"DELETE 502", response(http.MethodDelete, http.StatusBadGateway), nil, false},
		{"POST 201", response(http.MethodPost, http.StatusCreated), nil, false},
	}
	for _, tc := range cases {
		if got := isRetryableError(tc.resp, tc.err); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

// newFastRetryClient is NewRetryClient without the wait between attempts.
func newFastRetryClient() *resty.Client {
	return NewRetryClient().SetRetryWaitTime(time.Millisecond).SetRetryMaxWaitTime(time.Millisecond)
}

// countingServer answers the first request with status and later ones with 200.
func countingServer(t *testing.T, status int) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if requests.Add(1) == 1 {
			w.WriteHeader(status)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)
	return server, &requests
}

func TestRetryClient_ResendsOnlyWhatIsSafe(t *testing.T) {
	cases := []struct {
		name         string
		client       func() *resty.Client
		method       string
		firstStatus  int
		wantStatus   int
		wantRequests int32
	}{
		{"POST is not resent after a 504", newFastRetryClient, http.MethodPost, http.StatusGatewayTimeout, http.StatusGatewayTimeout, 1},
		{"GET is retried after a 503", newFastRetryClient, http.MethodGet, http.StatusServiceUnavailable, http.StatusOK, 2},
		{"repeatable POST is retried after a 503", func() *resty.Client { return WithRepeatableRetries(newFastRetryClient()) }, http.MethodPost, http.StatusServiceUnavailable, http.StatusOK, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server, requests := countingServer(t, tc.firstStatus)
			resp, err := tc.client().R().Execute(tc.method, server.URL)
			if err != nil || resp.StatusCode() != tc.wantStatus {
				t.Fatalf("got status %v, error %v, want status %d", resp.StatusCode(), err, tc.wantStatus)
			}
			if got := requests.Load(); got != tc.wantRequests {
				t.Fatalf("sent %d requests, want %d", got, tc.wantRequests)
			}
		})
	}
}

func TestWithRepeatableRetries_LeavesOriginalClientUnchanged(t *testing.T) {
	client := NewRetryClient()
	_ = WithRepeatableRetries(client)
	if len(client.RetryConditions) != 1 {
		t.Fatalf("original client has %d retry conditions, want 1", len(client.RetryConditions))
	}
}
