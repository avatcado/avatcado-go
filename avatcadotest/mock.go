// Package avatcadotest provides per-client offline responses and synthetic
// webhook signatures. It never uses credentials, sockets or a global HTTP mock.
package avatcadotest

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"

	avatcado "github.com/avatcado/avatcado-go"
)

// Outcome selects a synthetic VAT or GST lookup result.
type Outcome string

const (
	Valid       Outcome = "valid"
	Invalid     Outcome = "invalid"
	Stale       Outcome = "stale"
	Malformed   Outcome = "malformed"
	Unavailable Outcome = "unavailable"
)

// Exchange matches one request and supplies its response. Include the query
// string in Path. RequestBody is compared as JSON, empty means no body.
// A zero Status simulates a network failure.
type Exchange struct {
	Method, Path, RequestBody string
	Status                    int
	Headers                   http.Header
	Body                      string
}

func (Exchange) String() string       { return "Exchange{redacted}" }
func (Exchange) GoString() string     { return "Exchange{redacted}" }
func (Exchange) LogValue() slog.Value { return slog.StringValue("Exchange{redacted}") }

// Mock is a concurrency-safe transport. Calls consume the first matching
// exchange, allowing unrelated parallel requests to arrive in either order.
type Mock struct {
	mu                sync.Mutex
	pending           []Exchange
	calls, unexpected int
}

func (*Mock) String() string       { return "Mock{redacted}" }
func (*Mock) GoString() string     { return "Mock{redacted}" }
func (*Mock) LogValue() slog.Value { return slog.StringValue("Mock{redacted}") }

// New constructs a mock that rejects every request until an exchange is queued.
func New() *Mock { return &Mock{} }

// Client returns a client bound to this mock with no network fallback.
func (m *Mock) Client() (*avatcado.Client, error) {
	return avatcado.NewClient("avat_test_sdk_fixture", avatcado.WithHTTPClient(&http.Client{Transport: m}))
}

// Respond queues an exact expected request and its response.
func (m *Mock) Respond(exchange Exchange) *Mock {
	m.mu.Lock()
	defer m.mu.Unlock()
	exchange.Headers = exchange.Headers.Clone()
	m.pending = append(m.pending, exchange)
	return m
}

// VAT queues a lookup without optional flags. No registry or format check runs.
func (m *Mock) VAT(number string, outcome Outcome) *Mock {
	meta := map[string]any{"request_id": "offline"}
	reply := map[string]any{"meta": meta}
	status := 200
	switch outcome {
	case Malformed, Unavailable:
		code := "invalid_vat_format"
		status = 422
		if outcome == Unavailable {
			code = "upstream_unavailable"
			status = 503
		}
		reply["error"] = map[string]string{"code": code, "message": "Synthetic lookup failure", "vat_number": number}
	case Valid, Invalid, Stale:
		country := strings.ToUpper(string([]rune(number)[:min(2, len([]rune(number)))]))
		const now = "2026-01-15T12:00:00Z"
		reply["data"] = map[string]any{"valid": outcome != Invalid, "vat_number": number, "country_code": country, "company": nil, "requested_at": now}
		meta["source"], meta["source_status"], meta["mode"] = "test", "live", "test"
		meta["cached"], meta["stale"] = outcome == Stale, outcome == Stale
		if outcome == Stale {
			meta["source_status"], meta["cached_at"] = "unavailable", now
		}
	default:
		m.mu.Lock()
		m.unexpected++
		m.mu.Unlock()
		return m
	}
	body, _ := json.Marshal(reply)
	return m.Respond(Exchange{Method: http.MethodGet, Path: "/v1/validate?vat_number=" + url.QueryEscape(number), Status: status, Body: string(body)})
}

// Calls counts all requests, including mismatches.
func (m *Mock) Calls() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls
}

// Verify returns an error when exchanges remain or unexpected calls occurred.
func (m *Mock) Verify() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.pending) == 0 && m.unexpected == 0 {
		return nil
	}
	return fmt.Errorf("avatcadotest: %d unused responses and %d unexpected calls", len(m.pending), m.unexpected)
}

func matches(raw []byte, expected string) bool {
	if expected == "" {
		return len(raw) == 0
	}
	var a, b any
	return json.Unmarshal(raw, &a) == nil && json.Unmarshal([]byte(expected), &b) == nil && reflect.DeepEqual(a, b)
}

// RoundTrip implements http.RoundTripper and never forwards unexpected calls.
func (m *Mock) RoundTrip(req *http.Request) (*http.Response, error) {
	var raw []byte
	var err error
	if req.Body != nil {
		defer req.Body.Close()
		raw, err = io.ReadAll(io.LimitReader(req.Body, 16<<20))
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	for index, step := range m.pending {
		if err != nil || step.Method != req.Method || step.Path != req.URL.RequestURI() || !matches(raw, step.RequestBody) {
			continue
		}
		m.pending = append(m.pending[:index], m.pending[index+1:]...)
		if step.Status == 0 {
			return nil, errors.New("simulated network error")
		}
		headers := step.Headers
		if headers == nil {
			headers = make(http.Header)
		}
		if headers.Get("Content-Type") == "" {
			headers.Set("Content-Type", "application/json")
		}
		return &http.Response{StatusCode: step.Status, Header: headers, Body: io.NopCloser(strings.NewReader(step.Body)), Request: req}, nil
	}
	m.unexpected++
	return nil, errors.New("unexpected offline request")
}

// SignWebhook creates synthetic timestamp and signature headers for a test receiver.
// Use only disposable test secrets and unmodified body bytes.
func SignWebhook(body []byte, secret string, issued time.Time) http.Header {
	stamp := strconv.FormatInt(issued.Unix(), 10)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(stamp + "."))
	mac.Write(body)
	h := make(http.Header)
	h.Set("X-Avatcado-Timestamp", stamp)
	h.Set("X-Avatcado-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	return h
}
