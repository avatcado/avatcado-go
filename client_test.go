package avatcado_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	avatcado "github.com/avatcado/avatcado-go"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func newClient(t *testing.T, transport roundTripFunc, opts ...avatcado.Option) *avatcado.Client {
	t.Helper()
	client, err := avatcado.NewClient("avat_test_sdk_fixture", append(opts, avatcado.WithHTTPClient(&http.Client{Transport: transport}))...)
	if err != nil {
		t.Fatal(err)
	}
	return client
}

type watchedBody struct {
	io.Reader
	closed atomic.Bool
}

func (body *watchedBody) Close() error { body.closed.Store(true); return nil }
func response(status int, json string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: &watchedBody{Reader: strings.NewReader(json)}}
}

const positive = `{"data":{"valid":true,"vat_number":"DE111111111","company":null,"country_code":"DE","requested_at":"2026-01-15T12:00:00Z"},"meta":{"request_id":"private","mode":"test","source":"test","source_status":"live","cached":false,"stale":false}}`
const unavailable = `{"error":{"code":"upstream_unavailable","message":"private"},"meta":{"request_id":"private"}}`
const burst = `{"error":{"code":"burst_limit_exceeded","message":"limited"},"meta":{"request_id":"private"}}`

func TestRequestEncodingAndRedaction(t *testing.T) {
	var trace avatcado.Attempt
	var body *watchedBody
	client := newClient(t, func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != "https://api.avatcado.com/v1/validate?vat_number=A+%2B%26%2F&requester_vat_number=NL111111111B01&cache=false&fallback=true" {
			t.Fatal("wrong request encoding or omitted flag")
		}
		if req.Header.Get("Authorization") != "Bearer avat_test_sdk_fixture" || req.Header.Get("X-Request-ID") != "private" || req.Body != nil {
			t.Fatal("wrong auth, ID or body")
		}
		out := response(200, positive)
		body = out.Body.(*watchedBody)
		out.Header.Set("X-RateLimit-Limit", "500")
		out.Header.Set("X-RateLimit-Remaining", "499")
		out.Header.Set("X-RateLimit-Reset", "2026-02-01T00:00:00Z")
		out.Header.Set("X-Burst-Limit", "10")
		out.Header.Set("X-Burst-Remaining", "9")
		return out, nil
	}, avatcado.WithOnAttempt(func(a avatcado.Attempt) { trace = a }))
	got, err := client.VAT.Validate(avatcado.WithRequestID(context.Background(), "private"), "A +&/",
		&avatcado.VATOptions{RequesterVATNumber: "NL111111111B01", Cache: avatcado.Bool(false), Fallback: avatcado.Bool(true)})
	if err != nil || !got.Data.Valid || got.Data.Company != nil || got.Data.ConsultationNumber != nil {
		t.Fatalf("invalid result %v", err)
	}
	if !body.closed.Load() || trace.Number != 1 || trace.Path != "/v1/validate" || trace.RequestID != "private" {
		t.Fatal("missing response cleanup or request trace")
	}
	if *got.RateLimit.Limit != 500 || *got.RateLimit.Remaining != 499 || got.RateLimit.Reset == nil || *got.RateLimit.BurstLimit != 10 || *got.RateLimit.BurstRemaining != 9 {
		t.Fatal("missing rate headers")
	}
	for _, value := range []any{client, got, got.Data, got.Meta, trace, avatcado.WebhookConfig{SigningSecret: "private"}} {
		text := fmt.Sprintf("%v %+v %#v", value, value, value)
		for _, secret := range []string{"private", "DE111111111", "avat_test_sdk_fixture", "NL111111111B01"} {
			if strings.Contains(text, secret) {
				t.Fatalf("sensitive formatting in %T", value)
			}
		}
	}
}

func TestMalformedRepliesNeverBecomeNegativeRegistration(t *testing.T) {
	for _, raw := range []string{"{}", "null", "<html>", strings.Replace(positive, "\"valid\":true,", "", 1), strings.Replace(positive, "\"valid\":true", "\"valid\":null", 1), strings.Replace(positive, "\"valid\":true", "\"valid\":\"false\"", 1), positive + "{}"} {
		response := response(200, raw)
		client := newClient(t, func(*http.Request) (*http.Response, error) { return response, nil })
		got, err := client.VAT.Validate(context.Background(), "DE111111111", nil)
		if got != nil || !errors.Is(err, avatcado.ErrInvalidResponse) {
			t.Fatalf("expected malformed response failure, got %v", err)
		}
		if !response.Body.(*watchedBody).closed.Load() {
			t.Fatal("body leaked")
		}
	}
}

func TestOutageAndNetworkFailuresAreTypedAndPrivate(t *testing.T) {
	for _, network := range []bool{false, true} {
		client := newClient(t, func(*http.Request) (*http.Response, error) {
			if network {
				return nil, errors.New("private")
			}
			return response(503, unavailable), nil
		})
		got, err := client.VAT.Validate(avatcado.WithRequestID(context.Background(), "private"), "DE111111111", nil)
		if got != nil || err == nil {
			t.Fatal("expected failure")
		}
		if network {
			if !errors.Is(err, avatcado.ErrNetwork) {
				t.Fatal("network failure lost")
			}
		} else {
			var failure *avatcado.APIError
			if !errors.As(err, &failure) || !errors.Is(err, avatcado.ErrUnavailable) || failure.Code != "upstream_unavailable" || !failure.Retryable {
				t.Fatal("outage classification lost")
			}
		}
		text := fmt.Sprintf("%v %+v %#v", err, err, err)
		if strings.Contains(text, "private") || strings.Contains(text, "DE111111111") {
			t.Fatal("customer fields exposed")
		}
	}
}

func TestCallerCancellationAndBudgets(t *testing.T) {
	for _, cancelEarly := range []bool{true, false} {
		ctx, cancel := context.WithCancel(context.Background())
		if cancelEarly {
			cancel()
		}
		var sent atomic.Int32
		client := newClient(t, func(req *http.Request) (*http.Response, error) {
			sent.Add(1)
			<-req.Context().Done()
			return nil, req.Context().Err()
		}, avatcado.WithTotalTimeout(75*time.Millisecond), avatcado.WithRetries(2))
		_, err := client.Rates.List(ctx)
		cancel()
		if cancelEarly && (!errors.Is(err, context.Canceled) || sent.Load() != 0) {
			t.Fatal("cancelled call sent")
		}
		if !cancelEarly && (!errors.Is(err, context.DeadlineExceeded) || sent.Load() != 1) {
			t.Fatalf("total timeout failed %v", err)
		}
	}
}

func TestCancelBackoff(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var sent int
	client := newClient(t, func(req *http.Request) (*http.Response, error) {
		sent++
		r := response(503, unavailable)
		r.Header.Set("Retry-After", "1")
		return r, nil
	}, avatcado.WithRetries(2), avatcado.WithOnAttempt(func(a avatcado.Attempt) {
		if a.WillRetry {
			cancel()
		}
	}))
	_, err := client.VAT.Validate(ctx, "DE111111111", nil)
	if sent != 1 || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled backoff failed %v", err)
	}
}

func TestAmbiguousWritesNeverRepeat(t *testing.T) {
	ctx := context.Background()
	send := []func(*avatcado.Client) error{
		func(c *avatcado.Client) error { _, err := c.VAT.Submit(ctx, "DE111111111", nil); return err },
		func(c *avatcado.Client) error {
			_, err := c.VAT.SubmitBatch(ctx, []string{"DE111111111"}, nil)
			return err
		},
		func(c *avatcado.Client) error {
			_, err := c.VAT.ValidateBatch(ctx, []string{"DE111111111"}, nil)
			return err
		},
		func(c *avatcado.Client) error {
			_, err := c.Webhooks.SetConfig(ctx, avatcado.WebhookConfigParams{URL: "https://example.test"})
			return err
		},
		func(c *avatcado.Client) error { _, err := c.Webhooks.DeleteConfig(ctx); return err },
		func(c *avatcado.Client) error { _, err := c.Webhooks.Test(ctx); return err },
		func(c *avatcado.Client) error {
			_, err := c.Webhooks.ReplayDelivery(ctx, "00000000-0000-4000-8000-000000000001")
			return err
		},
	}
	for _, status := range []int{0, 429, 503, 307} {
		for _, write := range send {
			var sent int
			client := newClient(t, func(req *http.Request) (*http.Response, error) {
				sent++
				if req.Body != nil {
					_ = req.Body.Close()
				}
				if status == 0 {
					return nil, errors.New("network")
				}
				out := response(status, `{"error":{"code":"burst_limit_exceeded"}}`)
				out.Header.Set("Retry-After", "0")
				out.Header.Set("Location", "https://other.example.test")
				return out, nil
			}, avatcado.WithRetries(2))
			if err := write(client); err == nil || sent != 1 {
				t.Fatalf("unsafe write retried %d times", sent)
			}
		}
	}
}

func TestConcurrentCallsReuseClient(t *testing.T) {
	var records sync.Map
	client := newClient(t, func(req *http.Request) (*http.Response, error) {
		id := req.Header.Get("X-Request-ID")
		if _, duplicate := records.LoadOrStore(id, true); id == "" || duplicate {
			t.Error("empty or duplicate request ID")
		}
		return response(200, positive), nil
	})
	var wg sync.WaitGroup
	for i := 0; i < 48; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := client.VAT.Validate(context.Background(), "DE111111111", nil)
			if err != nil || !got.Data.Valid {
				t.Error("concurrent failure")
			}
		}()
	}
	wg.Wait()
}
