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
	// The request was sent to https://x. A redirect it was answered with went to
	// https://elsewhere, where the failure or the 429 happened.
	redirectDialErr := &url.Error{Op: "Post", URL: "https://elsewhere/next", Err: &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}}
	sent := func(method string) *resty.Request {
		return &resty.Request{Method: method, RawRequest: httptest.NewRequest(method, "https://x", nil)}
	}
	respondedFrom := func(method string, status int, target string) *resty.Response {
		return &resty.Response{Request: sent(method), RawResponse: &http.Response{StatusCode: status, Request: httptest.NewRequest(http.MethodGet, target, nil)}}
	}
	response := func(method string, status int) *resty.Response {
		return respondedFrom(method, status, "https://x")
	}
	failed := func(method string) *resty.Response {
		return &resty.Response{Request: sent(method)}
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
		{"POST redirected to a host that cannot be reached", failed(http.MethodPost), redirectDialErr, false},
		{"POST redirected to a target that answers 429", respondedFrom(http.MethodPost, http.StatusTooManyRequests, "https://elsewhere/next"), nil, false},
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

// A POST the server answered with a redirect has been processed. The client
// follows the redirect with a GET, and a failure there must not resend the POST.
func TestRetryClient_DoesNotResendPostAfterARedirectFails(t *testing.T) {
	closed := httptest.NewServer(http.NotFoundHandler())
	closedURL := closed.URL
	closed.Close() // Connections to it are now refused.

	tooMany := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	t.Cleanup(tooMany.Close)

	for name, target := range map[string]string{
		"redirect target refuses connections": closedURL + "/next",
		"redirect target answers 429":         tooMany.URL + "/next",
	} {
		t.Run(name, func(t *testing.T) {
			var posts atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost {
					posts.Add(1)
				}
				http.Redirect(w, r, target, http.StatusSeeOther)
			}))
			t.Cleanup(server.Close)

			_, _ = newFastRetryClient().R().Post(server.URL)
			if got := posts.Load(); got != 1 {
				t.Fatalf("POST sent %d times, want 1", got)
			}
		})
	}
}

func TestMayHaveBeenProcessed(t *testing.T) {
	dialErr := &url.Error{Op: "Post", URL: "https://x", Err: &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}}
	resetErr := &url.Error{Op: "Post", URL: "https://x", Err: &net.OpError{Op: "read", Net: "tcp", Err: errors.New("connection reset by peer")}}
	redirectDialErr := &url.Error{Op: "Post", URL: "https://elsewhere/next", Err: &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}}
	sent := &resty.Request{Method: http.MethodPost, RawRequest: httptest.NewRequest(http.MethodPost, "https://x", nil)}
	answered := func(status int, from string) *resty.Response {
		return &resty.Response{Request: sent, RawResponse: &http.Response{StatusCode: status, Request: httptest.NewRequest(http.MethodGet, from, nil)}}
	}

	cases := []struct {
		name string
		resp *resty.Response
		err  error
		want bool
	}{
		{"never built", nil, errors.New("invalid body"), false},
		{"connection could not be opened", &resty.Response{Request: sent}, dialErr, false},
		{"connection reset after sending", &resty.Response{Request: sent}, resetErr, true},
		{"redirect target could not be reached", &resty.Response{Request: sent}, redirectDialErr, true},
		{"409", answered(http.StatusConflict, "https://x"), nil, false},
		{"429", answered(http.StatusTooManyRequests, "https://x"), nil, false},
		{"500", answered(http.StatusInternalServerError, "https://x"), nil, true},
		{"504", answered(http.StatusGatewayTimeout, "https://x"), nil, true},
		{"429 from a redirect target", answered(http.StatusTooManyRequests, "https://elsewhere/next"), nil, true},
	}
	for _, tc := range cases {
		if got := MayHaveBeenProcessed(tc.resp, tc.err); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}
