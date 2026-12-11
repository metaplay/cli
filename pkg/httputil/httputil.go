/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package httputil

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	neturl "net/url"
	"os"
	"time"

	"github.com/go-resty/resty/v2"
	"github.com/rs/zerolog"
)

// isTransientError reports whether a failure may go away if the request is sent
// again: a network error, rate limiting, or a server or proxy error.
func isTransientError(resp *resty.Response, err error) bool {
	if err != nil {
		return true // Network errors are generally transient
	}
	if resp == nil {
		return true
	}
	// Retry on server errors and rate limiting
	statusCode := resp.StatusCode()
	return statusCode == 429 || statusCode == 500 || statusCode == 502 || statusCode == 503 || statusCode == 504
}

// isRequestNotSent reports whether err shows that a request never reached the
// server: the connection could not be opened (refused, unreachable, DNS failure,
// dial timeout), either to the server or to a proxy. Go reports any failure to
// connect to a proxy (dial, or TLS to an https proxy) as "proxyconnect", and only
// while opening the connection, before the request is written.
func isRequestNotSent(err error) bool {
	opErr, ok := errors.AsType[*net.OpError](err)
	return ok && (opErr.Op == "dial" || opErr.Op == "proxyconnect")
}

// isFromOriginalRequest reports whether a failure belongs to the request that was
// sent, not to a redirect the client followed. Go follows a 301, 302 or 303 after
// a POST with a GET, and reports the outcome of the last hop: a dial error or 429
// there says nothing about whether the server acted on the POST.
func isFromOriginalRequest(resp *resty.Response, err error) bool {
	if resp == nil || resp.Request == nil || resp.Request.RawRequest == nil {
		return false
	}
	var failedURL *neturl.URL
	if err != nil {
		urlErr, ok := errors.AsType[*neturl.Error](err)
		if !ok {
			return false
		}
		parsed, parseErr := neturl.Parse(urlErr.URL)
		if parseErr != nil {
			return false
		}
		failedURL = parsed
	} else {
		if resp.RawResponse == nil || resp.RawResponse.Request == nil {
			return false
		}
		failedURL = resp.RawResponse.Request.URL
	}
	return withoutUserinfo(failedURL) == withoutUserinfo(resp.Request.RawRequest.URL)
}

// withoutUserinfo renders u without its user and password, which Go masks in
// the URL of a url.Error.
func withoutUserinfo(u *neturl.URL) string {
	stripped := *u
	stripped.User = nil
	return stripped.String()
}

// isRetryableError is the default retry condition. A request with a safe method
// (GET, HEAD, OPTIONS) is retried on any transient failure. Any other request may
// change something on the server, and after a 5xx or a lost response the server
// may already have done it, so it is retried only when the server cannot have
// acted: the request was never sent, or the server answered 429. Either must
// come from the request itself, not from a redirect it was answered with.
func isRetryableError(resp *resty.Response, err error) bool {
	if !isTransientError(resp, err) {
		return false
	}
	if resp != nil && resp.Request != nil {
		switch resp.Request.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			return true
		}
	}
	if !isFromOriginalRequest(resp, err) {
		return false
	}
	if err != nil {
		return isRequestNotSent(err)
	}
	return resp.StatusCode() == http.StatusTooManyRequests
}

// WithRepeatableRetries returns a copy of client that retries every request on
// any transient failure, whatever its method. Use it only for requests that are
// safe to repeat, such as one that issues fresh credentials.
func WithRepeatableRetries(client *resty.Client) *resty.Client {
	clone := client.Clone()
	clone.RetryConditions = []resty.RetryConditionFunc{isTransientError}
	return clone
}

// NewRetryClient creates a resty client with retry logic but no authentication.
// See isRetryableError for which failed requests are sent again.
func NewRetryClient() *resty.Client {
	return resty.New().
		SetRetryCount(3).
		SetRetryWaitTime(1 * time.Second).
		SetRetryMaxWaitTime(8 * time.Second).
		AddRetryCondition(isRetryableError).
		AddRetryHook(func(resp *resty.Response, err error) {
			// \todo Refactor error logger to a common place available everywhere?
			stderrLogger := zerolog.New(os.Stderr)
			if err != nil {
				if resp != nil {
					stderrLogger.Warn().Msgf("Request to %s failed with error, retrying: %v", resp.Request.URL, err)
				} else {
					stderrLogger.Warn().Msgf("Request failed with error, retrying: %v", err)
				}
			} else if resp != nil {
				stderrLogger.Warn().Msgf("Request to %s failed with status %d, retrying...", resp.Request.URL, resp.StatusCode())
			}
		})
}

// GetBytesWithRetry performs an HTTP GET to the specified URL without authentication.
// Returns the response body as bytes. Includes retry logic for transient errors.
func GetBytesWithRetry(url string) ([]byte, error) {
	client := NewRetryClient()
	resp, err := client.R().Get(url)
	if err != nil {
		return nil, fmt.Errorf("GET request to %s failed: %w", url, err)
	}
	if resp.StatusCode() < http.StatusOK || resp.StatusCode() >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("GET %s failed with status %d: %s", url, resp.StatusCode(), resp.String())
	}
	return resp.Body(), nil
}

// PostForm performs a form-encoded POST of form to url with client, giving up,
// retries and all, once ctx is done. Returns the response body as bytes and the
// HTTP status code.
func PostForm(ctx context.Context, client *resty.Client, url string, form neturl.Values) ([]byte, int, error) {
	resp, err := client.R().
		SetContext(ctx).
		SetFormDataFromValues(form).
		Post(url)
	if err != nil {
		return nil, 0, fmt.Errorf("POST request to %s failed: %w", url, err)
	}
	return resp.Body(), resp.StatusCode(), nil
}
