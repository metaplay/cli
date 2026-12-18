/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package metahttp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-resty/resty/v2"
	"github.com/metaplay/cli/internal/version"
	"github.com/metaplay/cli/pkg/auth"
	"github.com/metaplay/cli/pkg/httputil"
	"github.com/rs/zerolog/log"
)

// Wrapper object for accessing an environment within a target stack.
type Client struct {
	sensitiveResponse bool
	TokenSet          *auth.TokenSet // Tokens to use to access the environment.
	BaseURL           string         // Base URL of the target API (e.g. 'https://api.metaplay.io')
	Resty             *resty.Client  // Resty client with authorization header configured.
}

// HTTPError is returned by Request (and its Get/Post/Put/Delete helpers) when
// the server responds with a non-2xx status code. Callers can use errors.As to
// detect HTTP errors and inspect the status code and parsed message for
// discrimination and user-friendly messaging.
type HTTPError struct {
	StatusCode int    // HTTP status code returned by the server (e.g., 400, 404, 409, 500)
	Method     string // HTTP method used for the request (e.g., "GET", "POST")
	URL        string // Full request URL (base URL + path)
	Body       []byte // Raw response body
	Message    string // Parsed error message from the response body, or empty if none could be parsed

	// Whether the server may have acted on the request (see MayHaveBeenProcessed).
	MayHaveBeenProcessed bool
}

// Error implements the error interface.
func (e *HTTPError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("%s %s failed with status %d: %s", e.Method, e.URL, e.StatusCode, e.Message)
	}
	return fmt.Sprintf("%s %s failed with status %d", e.Method, e.URL, e.StatusCode)
}

// requestError is returned by Request when the request got no HTTP answer, such
// as when the connection could not be opened or was lost.
type requestError struct {
	err                  error
	mayHaveBeenProcessed bool
}

func (e *requestError) Error() string { return e.err.Error() }
func (e *requestError) Unwrap() error { return e.err }

// MayHaveBeenProcessed reports whether the server may have acted on the request
// that failed with err, so that sending it again could repeat its effect (see
// httputil.MayHaveBeenProcessed). An error that does not come from Request counts
// as processed, since nothing shows that the server did not act.
func MayHaveBeenProcessed(err error) bool {
	if httpErr, ok := errors.AsType[*HTTPError](err); ok {
		return httpErr.MayHaveBeenProcessed
	}
	if reqErr, ok := errors.AsType[*requestError](err); ok {
		return reqErr.mayHaveBeenProcessed
	}
	return true
}

// parseHTTPErrorMessage extracts a user-readable error message from an HTTP
// error response body. Returns the message plus a boolean indicating whether
// the body parsed cleanly as the expected structured error shape
// {"error": "..."} with a non-empty error field.
//
// Structured responses are produced by handlers that opt into the shared
// error-response contract used by the Metaplay backend APIs. Opaque
// responses (different JSON shape, plain text, HTML from a proxy, empty,
// ...) fall back to the trimmed raw body so callers still have something
// human-readable to display. The structured flag lets callers (in
// particular metahttp.Request) decide whether the raw error body is
// redundant with the typed error or whether it carries information the
// user still needs to see in the default output.
func parseHTTPErrorMessage(body []byte) (string, bool) {
	if len(body) == 0 {
		return "", false
	}
	var parsed struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(body, &parsed); err == nil && parsed.Error != "" {
		return parsed.Error, true
	}
	return strings.TrimSpace(string(body)), false
}

// NewJSONClient creates a new HTTP client with the given auth token set and base URL.
// Failed requests are retried as httputil.NewRetryClient decides.
func NewJSONClient(tokenSet *auth.TokenSet, baseURL string) *Client {
	restyClient := httputil.NewRetryClient().
		SetAuthToken(tokenSet.AccessToken).
		SetBaseURL(baseURL).
		SetHeader("accept", "application/json").
		SetHeader("X-Application-Name", fmt.Sprintf("MetaplayCLI/%s", version.AppVersion))
	return &Client{
		TokenSet: tokenSet,
		BaseURL:  baseURL,
		Resty:    restyClient,
	}
}

// WithSensitiveResponse prevents response bodies from reaching logs or errors.
func (c *Client) WithSensitiveResponse() *Client {
	clone := *c
	clone.sensitiveResponse = true
	return &clone
}

// WithRepeatableRetries returns a copy of the client that uses
// httputil.WithRepeatableRetries: only for requests that are safe to repeat.
func (c *Client) WithRepeatableRetries() *Client {
	clone := *c
	clone.Resty = httputil.WithRepeatableRetries(c.Resty)
	return &clone
}

// Download a file from the specified URL to the specified file path. If
// onProgress is non-nil it is called periodically with the number of bytes
// downloaded so far and the total size (0 if unknown).
//
// Retries transient failures (connection errors before the first byte, or
// stream interruptions mid-body such as unexpected EOF) with exponential
// backoff. Local I/O failures and HTTP error statuses are not retried.
func Download(c *Client, url string, filePath string, onProgress func(downloaded, total int64)) (*resty.Response, error) {
	const maxAttempts = 4
	backoff := 1 * time.Second

	var resp *resty.Response
	var lastErr error

	for attempt := 1; attempt <= maxAttempts; attempt++ {
		var streamErr error
		resp, streamErr, lastErr = downloadOnce(c, url, filePath, onProgress)

		// Non-retryable: success, HTTP error status, or local I/O failure.
		if streamErr == nil {
			return resp, lastErr
		}

		// Transient streaming/network error — retry unless we're out of attempts.
		if attempt == maxAttempts {
			return resp, fmt.Errorf("download from %s%s failed after %d attempts: %w", c.BaseURL, url, maxAttempts, streamErr)
		}

		log.Warn().Msgf("Download from %s%s interrupted (attempt %d/%d), retrying in %v: %v", c.BaseURL, url, attempt, maxAttempts, backoff, streamErr)
		time.Sleep(backoff)
		backoff *= 2
	}

	return resp, lastErr
}

// downloadOnce performs a single download attempt. Returns
// (resp, streamErr, terminalErr):
//   - streamErr != nil indicates a transient network/streaming failure the
//     caller should retry. resp may be nil.
//   - terminalErr is the final error to return to the caller and is never
//     retried (covers local I/O failures; nil on success and on HTTP error
//     statuses, where the caller inspects resp.StatusCode()).
func downloadOnce(c *Client, url string, filePath string, onProgress func(downloaded, total int64)) (*resty.Response, error, error) {
	// Use SetDoNotParseResponse to get raw response body for streaming.
	resp, err := c.Resty.R().SetHeader("Accept", "*/*").SetDoNotParseResponse(true).Get(url)
	if err != nil {
		return nil, fmt.Errorf("failed to reach %s%s: %w", c.BaseURL, url, err), nil
	}

	rawBody := resp.RawBody()
	defer func() { _ = rawBody.Close() }()

	// Streaming bypasses Resty's decoder. Retain small error envelopes for
	// the caller without buffering arbitrary proxy responses or partial JSON.
	if resp.StatusCode() != http.StatusOK {
		const limit = 64 << 10
		if body, err := io.ReadAll(io.LimitReader(rawBody, limit+1)); err == nil && len(body) <= limit {
			resp.SetBody(body)
		}
		return resp, nil, nil
	}

	// Create the output file (local error — not retryable).
	outFile, err := os.Create(filePath)
	if err != nil {
		return resp, nil, fmt.Errorf("failed to create output file %s: %w", filePath, err)
	}

	// Determine total size from Content-Length header.
	var total int64
	if cl := resp.Header().Get("Content-Length"); cl != "" {
		total, _ = strconv.ParseInt(cl, 10, 64)
	}

	// Stream response body to file with progress tracking.
	pr := &progressReader{
		reader:     rawBody,
		total:      total,
		onProgress: onProgress,
	}

	_, copyErr := io.Copy(outFile, pr)
	_ = outFile.Close()
	if copyErr != nil {
		// Partial file is unusable; remove so the next attempt starts fresh.
		_ = os.Remove(filePath)
		return resp, fmt.Errorf("failed to write downloaded file %s: %w", filePath, copyErr), nil
	}

	return resp, nil, nil
}

// progressReader wraps an io.Reader and reports progress via a callback.
type progressReader struct {
	reader     io.Reader
	downloaded int64
	total      int64
	onProgress func(downloaded, total int64)
}

func (pr *progressReader) Read(p []byte) (int, error) {
	n, err := pr.reader.Read(p)
	pr.downloaded += int64(n)
	if pr.onProgress != nil {
		pr.onProgress(pr.downloaded, pr.total)
	}
	return n, err
}

// Make a HTTP request to the target URL with the specified method and body, and unmarshal the response into the specified type.
func Request[TResponse any](c *Client, method string, url string, body any, contentType string) (TResponse, error) {
	return RequestExpecting[TResponse](c, method, url, body, contentType)
}

// Make a HTTP request like Request, naming the non-2xx statuses the caller
// handles itself. Those are still returned as an *HTTPError, but logged at
// Debug rather than Error: the CLI recovers from them, so a failed-request line
// would only be noise.
func RequestExpecting[TResponse any](c *Client, method string, url string, body any, contentType string, expectedStatuses ...int) (TResponse, error) {
	return RequestExpectingContext[TResponse](context.Background(), c, method, url, body, contentType, expectedStatuses...)
}

// RequestExpectingContext bounds the entire request, including retries, by ctx.
func RequestExpectingContext[TResponse any](ctx context.Context, c *Client, method string, url string, body any, contentType string, expectedStatuses ...int) (TResponse, error) {
	var result TResponse

	// Perform the request
	var response *resty.Response
	var err error
	request := c.Resty.R().SetContext(ctx)

	if contentType != "" {
		request.SetHeader("Content-Type", contentType)
	}

	switch method {
	case http.MethodGet:
		response, err = request.Get(url)
	case http.MethodPost:
		response, err = request.SetBody(body).Post(url)
	case http.MethodPut:
		response, err = request.SetBody(body).Put(url)
	case http.MethodDelete:
		if body != nil {
			response, err = request.SetBody(body).Delete(url)
		} else {
			response, err = request.Delete(url)
		}
	default:
		log.Panic().Msgf("HTTP request method '%s' not implemented", method)
	}

	// Handle request errors
	if err != nil {
		return result, &requestError{
			err:                  fmt.Errorf("%s request to %s%s failed: %w", method, c.BaseURL, url, err),
			mayHaveBeenProcessed: httputil.MayHaveBeenProcessed(response, err),
		}
	}

	// Log the raw request with sensitive headers redacted.
	if log.Debug().Enabled() {
		rawReq := response.Request.RawRequest
		sanitizedHeaders := make(map[string][]string, len(rawReq.Header))
		for k, v := range rawReq.Header {
			if strings.EqualFold(k, "Authorization") {
				sanitizedHeaders[k] = []string{"REDACTED"}
			} else {
				sanitizedHeaders[k] = v
			}
		}
		log.Debug().Msgf("Raw request: %s %s, Headers: %v", rawReq.Method, rawReq.URL, sanitizedHeaders)
	}

	// Debug log the raw response.
	// log.Info().Msgf("Raw response from %s: %s", url, string(response.Body()))

	// Check response status code
	if response.StatusCode() < http.StatusOK || response.StatusCode() >= http.StatusMultipleChoices {
		errorBody := response.Body()
		if c.sensitiveResponse {
			errorBody = nil
		}
		requestURL := fmt.Sprintf("%s%s", c.BaseURL, url)
		parsedMessage, structured := parseHTTPErrorMessage(errorBody)

		// If the body parses as the expected {"error": "..."} JSON shape,
		// the caller has everything it needs in the typed *HTTPError to
		// produce a clean user-facing error, so emit the raw log only at
		// Debug level to avoid doubling the output. Otherwise the body is
		// opaque (unknown format, HTML intercepted by a proxy, legacy
		// endpoints, ...) and the user's only reliable diagnostic signal
		// is the raw log, so keep it at Error level. An expected status is
		// not a failure, so it stays at Debug whatever its body looks like.
		rawLogLine := fmt.Sprintf("Request failed with status code %d (%s %s): %s", response.StatusCode(), method, requestURL, string(errorBody))
		if c.sensitiveResponse || structured || slices.Contains(expectedStatuses, response.StatusCode()) {
			log.Debug().Msg(rawLogLine)
		} else {
			log.Error().Msg(rawLogLine)
		}

		return result, &HTTPError{
			StatusCode: response.StatusCode(),
			Method:     method,
			URL:        requestURL,
			Body:       errorBody,
			Message:    parsedMessage,

			MayHaveBeenProcessed: httputil.MayHaveBeenProcessed(response, nil),
		}
	}

	// If type TResult is just string, get the body of the HTTP response as plaintext
	if _, isReturnTypeString := any(result).(string); isReturnTypeString {
		result = any(response.String()).(TResponse)
	} else {
		// For complex types, get the body as JSON and unmarshal into TResult.
		rawBody := response.Body()
		if len(rawBody) == 0 {
			// Empty body is only valid when TResponse is any (interface{}); all other types require a response body.
			if reflect.TypeFor[TResponse]().Kind() != reflect.Interface {
				return result, fmt.Errorf("server returned an empty response body where JSON was expected")
			}
		} else {
			err = json.Unmarshal(rawBody, &result)
			if err != nil {
				if c.sensitiveResponse {
					return *new(TResponse), fmt.Errorf("invalid JSON response from %s", url)
				}
				log.Error().Msgf("Failed to unmarshal response: %v, raw body: %s", err, rawBody)
				return result, err
			}
		}
	}

	return result, nil
}

// Make a HTTP GET to the target URL and unmarshal the response into the specified type.
// URL should start with a slash, e.g. "/v0/credentials/123/k8s"
func Get[TResponse any](c *Client, url string) (TResponse, error) {
	return Request[TResponse](c, http.MethodGet, url, nil, "")
}

// Make a HTTP POST to the target URL with the specified body and unmarshal the response into the specified type.
// URL should start with a slash, e.g. "/v0/credentials/123/k8s"
func Post[TResponse any](c *Client, url string, body any, contentType string) (TResponse, error) {
	return Request[TResponse](c, http.MethodPost, url, body, contentType)
}

// Make a HTTP POST like Post, naming the non-2xx statuses the caller handles
// itself. See RequestExpecting.
func PostExpecting[TResponse any](c *Client, url string, body any, contentType string, expectedStatuses ...int) (TResponse, error) {
	return RequestExpecting[TResponse](c, http.MethodPost, url, body, contentType, expectedStatuses...)
}

// Make a HTTP PUT to the target URL with the specified body and unmarshal the response into the specified type.
// URL should start with a slash, e.g. "/v0/credentials/123/k8s"
func Put[TResponse any](c *Client, url string, body any, contentType string) (TResponse, error) {
	return Request[TResponse](c, http.MethodPut, url, body, contentType)
}

// Make a HTTP DELETE to the target URL with the specified body and unmarshal the response into the specified type.
// URL should start with a slash, e.g. "/v0/credentials/123/k8s"
func Delete[TResponse any](c *Client, url string, body any, contentType string) (TResponse, error) {
	return Request[TResponse](c, http.MethodDelete, url, body, contentType)
}

// Make a HTTP POST to the target URL with the specified body (with JSON as mimetype) and unmarshal the response into the specified type.
// URL should start with a slash, e.g. "/v0/credentials/123/k8s"
func PostJSON[TResponse any](c *Client, url string, body any) (TResponse, error) {
	return Request[TResponse](c, http.MethodPost, url, body, "application/json")
}

// Make a HTTP PUT to the target URL with the specified body (with JSON as mimetype) and unmarshal the response into the specified type.
// URL should start with a slash, e.g. "/v0/credentials/123/k8s"
func PutJSON[TResponse any](c *Client, url string, body any) (TResponse, error) {
	return Request[TResponse](c, http.MethodPut, url, body, "application/json")
}

// Make a HTTP DELETE to the target URL with the specified body (with JSON as mimetype) and unmarshal the response into the specified type.
// URL should start with a slash, e.g. "/v0/credentials/123/k8s"
func DeleteJSON[TResponse any](c *Client, url string, body any) (TResponse, error) {
	return Request[TResponse](c, http.MethodDelete, url, body, "application/json")
}
