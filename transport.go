package avatcado

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"math/rand/v2"
	"net/http"
	"strconv"
	"time"
)

// Bound the bytes retained while decoding untrusted HTTP replies.
const maxReplyBytes = 16 << 20

type wire struct {
	id             string
	status         int
	body           []byte
	limits         RateLimit
	ambiguousDelay bool
}

func number(s string) *int {
	if s == "" {
		return nil
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return nil
		}
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return nil
	}
	return &n
}

func retryAfter(s string) *time.Duration {
	if s == "" {
		return nil
	}
	digits := true
	for _, r := range s {
		if r < '0' || r > '9' {
			digits = false
			break
		}
	}
	if digits {
		seconds, err := strconv.ParseUint(s, 10, 64)
		duration := time.Duration(math.MaxInt64)
		if err == nil && seconds <= math.MaxInt64/uint64(time.Second) {
			duration = time.Duration(seconds) * time.Second
		}
		return &duration
	}
	date, err := http.ParseTime(s)
	if err != nil {
		return nil
	}
	delay := max(time.Duration(0), time.Until(date))
	return &delay
}

func limits(headers http.Header) RateLimit {
	result := RateLimit{
		Limit:          number(headers.Get("X-RateLimit-Limit")),
		Remaining:      number(headers.Get("X-RateLimit-Remaining")),
		BurstLimit:     number(headers.Get("X-Burst-Limit")),
		BurstRemaining: number(headers.Get("X-Burst-Remaining")),
		RetryAfter:     retryAfter(headers.Get("Retry-After")),
	}
	if reset, err := time.Parse(time.RFC3339Nano, headers.Get("X-RateLimit-Reset")); err == nil {
		result.Reset = &reset
	}
	return result
}

func (cfg *config) exchange(ctx context.Context, id string, op operation) (wire, error) {
	result := wire{id: id}
	ctx, cancel := context.WithTimeout(ctx, cfg.timeout)
	defer cancel()
	var body io.Reader
	if op.body != nil {
		body = bytes.NewReader(op.body)
	}
	req, err := http.NewRequestWithContext(ctx, op.method, cfg.baseURL+op.path, body)
	if err != nil {
		return result, ErrInvalidArgument
	}
	req.GetBody = nil
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+cfg.key)
	req.Header.Set("User-Agent", "avatcado-go/"+Version)
	req.Header.Set("X-Request-ID", id)
	if op.body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := cfg.http.Do(req)
	if err != nil {
		return result, transportCause(ctx, err)
	}
	result.status = res.StatusCode
	if header := res.Header.Get("X-Request-ID"); header != "" {
		result.id = header
	}
	result.limits = limits(res.Header)
	// Retry-After is a single delay or HTTP date. Conflicting header lines
	// cannot safely be combined or shortened to the first value.
	if values := res.Header.Values("Retry-After"); len(values) > 1 || len(values) == 1 && result.limits.RetryAfter == nil {
		result.ambiguousDelay = true
		result.limits.RetryAfter = nil
	}
	result.body, err = readBody(res.Body)
	if err != nil || ctx.Err() != nil {
		return result, transportCause(ctx, err)
	}
	if len(result.body) > maxReplyBytes {
		return result, ErrInvalidResponse
	}
	return result, nil
}

// Close exactly once, including failed and oversized streams. Check the caller's
// deadline after cleanup so cancellation cannot turn into a completed answer.
func readBody(body io.ReadCloser) ([]byte, error) {
	defer body.Close()
	return io.ReadAll(io.LimitReader(body, maxReplyBytes+1))
}

// Discard URLs, response text and errors from user-supplied transports.
func transportCause(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return context.DeadlineExceeded
	}
	return ErrNetwork
}

func transientReadStatus(status int) bool {
	return status == http.StatusBadGateway || status == http.StatusServiceUnavailable || status == http.StatusGatewayTimeout
}

func requestFailure(w wire, cause error, read bool) *RequestError {
	// A body read failure cannot make a known auth, quota or redirect status transient.
	mayRetry := read && !w.ambiguousDelay && (w.status == 0 || w.status >= 200 && w.status < 300 || transientReadStatus(w.status))
	return &RequestError{StatusCode: w.status, RequestID: w.id, RateLimit: w.limits, cause: cause,
		Retryable: mayRetry && (cause == ErrNetwork || cause == context.DeadlineExceeded)}
}

func attempt[D, M any](ctx context.Context, cfg *config, op operation, id string) (*Response[D, M], wire, error) {
	read := op.method == http.MethodGet
	reply, err := cfg.exchange(ctx, id, op)
	if err != nil {
		return nil, reply, requestFailure(reply, err, read)
	}
	if reply.status < 200 || reply.status >= 300 {
		return nil, reply, errorResponse(reply, read)
	}
	result := &Response[D, M]{StatusCode: reply.status, RateLimit: reply.limits}
	if reply.status != op.expected || !decodeResponse(reply.body, result, op.batchSize) {
		return nil, reply, requestFailure(reply, ErrInvalidResponse, false)
	}
	if err := ctx.Err(); err != nil {
		return nil, reply, requestFailure(reply, err, false)
	}
	return result, reply, nil
}

func backoff(ctx context.Context, cfg *config, n int, err error, limits RateLimit) (time.Duration, bool) {
	if n > cfg.retries || ctx.Err() != nil {
		return 0, false
	}
	switch failure := err.(type) {
	case *RequestError:
		if !failure.Retryable {
			return 0, false
		}
	case *APIError:
		if !failure.Retryable {
			return 0, false
		}
	default:
		return 0, false
	}
	base := 100 * time.Millisecond << (n - 1)
	delay := base + rand.N(base)
	if limits.RetryAfter != nil {
		delay = *limits.RetryAfter
	}
	if delay > cfg.maxRetryDelay {
		return 0, false
	}
	if deadline, ok := ctx.Deadline(); ok && delay >= time.Until(deadline) {
		return 0, false
	}
	return delay, true
}

// Keep observer dimensions bounded. Unknown server codes can contain customer data.
func traceCode(code string) string {
	switch code {
	case "invalid_vat_format", "invalid_eori_format", "webhook_not_configured",
		"forbidden", "unauthorized", "not_found", "tier_insufficient",
		"upstream_unavailable", "upstream_member_state_unavailable",
		"rate_limit_exceeded", "burst_limit_exceeded", "invalid_response":
		return code
	default:
		return "api_error"
	}
}

func call[D, M any](ctx context.Context, cfg *config, op operation) (*Response[D, M], error) {
	if ctx == nil {
		return nil, ErrInvalidArgument
	}
	id, err := requestID(ctx)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, cfg.totalTimeout)
	defer cancel()
	for n := 1; ; n++ {
		if err := ctx.Err(); err != nil {
			return nil, requestFailure(wire{id: id}, err, false)
		}
		started := time.Now()
		result, reply, failure := attempt[D, M](ctx, cfg, op, id)
		delay, retry := backoff(ctx, cfg, n, failure, reply.limits)
		if cfg.onAttempt != nil {
			trace := Attempt{Number: n, Method: op.method, Path: op.template, RequestID: id, StatusCode: reply.status, Elapsed: time.Since(started), WillRetry: retry}
			switch e := failure.(type) {
			case *APIError:
				trace.Code = traceCode(e.Code)
			case *RequestError:
				switch e.cause {
				case context.Canceled:
					trace.Code = "cancelled"
				case context.DeadlineExceeded:
					trace.Code = "timeout"
				case ErrInvalidResponse:
					trace.Code = "invalid_response"
				default:
					trace.Code = "network_error"
				}
			}
			cfg.onAttempt(trace)
		}
		if !retry {
			return result, failure
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, requestFailure(reply, ctx.Err(), false)
		case <-timer.C:
		}
	}
}
