package avatcado

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// Stable error categories for errors.Is. Use errors.As to inspect APIError or RequestError.
var (
	ErrInvalidArgument  = errors.New("avatcado: invalid argument")
	ErrAuthentication   = errors.New("avatcado: authentication failed")
	ErrPermission       = errors.New("avatcado: operation unavailable for this account")
	ErrInvalidRequest   = errors.New("avatcado: rejected input")
	ErrNotFound         = errors.New("avatcado: resource not found")
	ErrRateLimited      = errors.New("avatcado: rate limit exceeded")
	ErrUnavailable      = errors.New("avatcado: registry or API unavailable")
	ErrNetwork          = errors.New("avatcado: network failure")
	ErrInvalidResponse  = errors.New("avatcado: invalid API response")
	ErrWebhookSignature = errors.New("avatcado: invalid webhook signature")
	ErrWebhookTimestamp = errors.New("avatcado: invalid or expired webhook timestamp")
	ErrWebhookPayload   = errors.New("avatcado: invalid signed webhook body")
)

// Problem contains API error fields. Messages and identifiers can include sensitive customer data.
type Problem struct {
	redacted
	Code               string       `json:"code"`
	Message            string       `json:"message"`
	DocsURL            string       `json:"docs_url,omitempty"`
	VATNumber          string       `json:"vat_number,omitempty"`
	RequesterVATNumber string       `json:"requester_vat_number,omitempty"`
	EORINumber         string       `json:"eori_number,omitempty"`
	Plan               string       `json:"plan,omitempty"`
	Limit              *int         `json:"limit,omitempty"`
	ResetsAt           *time.Time   `json:"resets_at,omitempty"`
	UpgradeURL         string       `json:"upgrade_url,omitempty"`
	Details            []FieldError `json:"details,omitempty"`
}

// APIError is an unsuccessful HTTP exchange. Formatting never interpolates untrusted text.
type APIError struct {
	Problem
	StatusCode   int
	RequestID    string
	ValidationID string
	RateLimit    RateLimit
	Retryable    bool
}

// Error returns a safe summary.
func (e *APIError) Error() string {
	if category := e.Unwrap(); category != nil {
		return category.Error()
	}
	return fmt.Sprintf("avatcado: request failed (HTTP %d)", e.StatusCode)
}

// Unwrap supports errors.Is with the stable categories.
func (e *APIError) Unwrap() error {
	switch e.StatusCode {
	case 400, 422:
		return ErrInvalidRequest
	case 401:
		return ErrAuthentication
	case 403:
		return ErrPermission
	case 404:
		return ErrNotFound
	case 429:
		return ErrRateLimited
	case 502, 503, 504:
		return ErrUnavailable
	}
	return nil
}

// MarshalJSON omits identifiers, raw messages and credentials from error logs.
func (e APIError) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Status int `json:"status"`
	}{e.StatusCode})
}

// RequestError reports a local transport, cancellation or decoding failure.
// A zero status indicates no HTTP response was received.
type RequestError struct {
	StatusCode int
	RequestID  string `json:"-"`
	RateLimit  RateLimit
	Retryable  bool
	cause      error
}

func (e *RequestError) Error() string {
	if e.cause == nil {
		return "avatcado: request failed"
	}
	return e.cause.Error()
}
func (e RequestError) String() string       { return e.Error() }
func (e RequestError) GoString() string     { return e.Error() }
func (e RequestError) LogValue() slog.Value { return slog.StringValue(e.Error()) }
func (e *RequestError) Unwrap() error       { return e.cause }

var codePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,79}$`)

func errorResponse(w wire, read bool) *APIError {
	var body struct {
		Error Problem         `json:"error"`
		Data  json.RawMessage `json:"data"`
		Meta  struct {
			RequestID    string `json:"request_id"`
			ValidationID string `json:"validation_id"`
		} `json:"meta"`
	}
	valid := json.Unmarshal(w.body, &body) == nil && uniqueJSON(w.body)
	problem := body.Error
	if !valid || !codePattern.MatchString(problem.Code) || strings.HasPrefix(problem.Code, "avat_") ||
		strings.HasPrefix(problem.Code, "vtly_") || strings.HasPrefix(problem.Code, "whsec_") {
		problem = Problem{Code: "invalid_response"}
	}
	if problem.DocsURL != "https://docs.avatcado.com/errors/"+problem.Code {
		problem.DocsURL = ""
	}
	if problem.UpgradeURL != "https://www.avatcado.com/dashboard/billing" && problem.UpgradeURL != "https://avatcado.com/dashboard/billing" {
		problem.UpgradeURL = ""
	}
	// encoding/json accepts case-insensitive field names. Never infer that a
	// write was refused before dispatch from a similarly shaped response.
	burst := false
	if valid && w.status == http.StatusTooManyRequests && problem.Code == "burst_limit_exceeded" &&
		strings.TrimSpace(problem.Message) != "" && strings.TrimSpace(body.Meta.RequestID) != "" && body.Data == nil {
		envelope := object(w.body)
		burst = object(envelope["error"]).require("code", "message") && object(envelope["meta"]).require("request_id")
	}
	transient := read && transientReadStatus(w.status)
	id := body.Meta.RequestID
	if id == "" {
		id = w.id
	}
	return &APIError{
		Problem: problem, StatusCode: w.status, RequestID: id, ValidationID: body.Meta.ValidationID,
		RateLimit: w.limits, Retryable: !w.ambiguousDelay && (burst || transient),
	}
}
