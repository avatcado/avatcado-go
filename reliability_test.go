package avatcado_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	avatcado "github.com/avatcado/avatcado-go"
)

const submitted = `{"data":{"request_id":"00000000-0000-4000-8000-000000000001","status":"pending","vat_number":"DE111111111"},"meta":{"request_id":"private"}}`

func TestBurstRefusalIsTheOnlyRepeatableWrite(t *testing.T) {
	for _, test := range []struct {
		name, body, delay string
		expected          int
	}{
		{"accepted", burst, "0", 2},
		{"upper bound", burst, "8", 1},
		{"overflow", burst, "99999999999999999999999999999", 1},
		{"quota", strings.Replace(burst, "burst_limit_exceeded", "rate_limit_exceeded", 1), "0", 1},
		{"missing message", strings.Replace(burst, "limited", "", 1), "0", 1},
		{"missing ID", strings.Replace(burst, "private", "", 1), "0", 1},
		{"ambiguous", strings.Replace(burst, `"error"`, `"data":null,"error"`, 1), "0", 1},
		{"conflicting", strings.Replace(burst, `"error"`, `"Error":{},"error"`, 1), "0", 1},
		{"wrong schema", strings.Replace(burst, `"error"`, `"ERROR"`, 1), "0", 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			var calls int
			var previous *watchedBody
			var body string
			client := newClient(t, func(req *http.Request) (*http.Response, error) {
				if previous != nil && !previous.closed.Load() {
					t.Fatal("retried with the first body open")
				}
				calls++
				if req.Header.Get("X-Request-ID") != "private" {
					t.Fatal("request ID changed")
				}
				raw, err := io.ReadAll(req.Body)
				_ = req.Body.Close()
				if err != nil || len(raw) == 0 || calls > 1 && string(raw) != body {
					t.Fatal("payload differs on retry")
				}
				body = string(raw)
				if calls == 2 {
					return response(202, submitted), nil
				}
				out := response(429, test.body)
				previous = out.Body.(*watchedBody)
				out.Header.Set("Retry-After", test.delay)
				return out, nil
			}, avatcado.WithRetries(1), avatcado.WithMaxRetryDelay(time.Second))
			got, err := client.VAT.Submit(avatcado.WithRequestID(context.Background(), "private"), "DE111111111", nil)
			if calls != test.expected || !previous.closed.Load() {
				t.Fatalf("expected %d attempts, observed %d", test.expected, calls)
			}
			if calls == 2 && (err != nil || got.Data.Status != avatcado.SubmissionPending) {
				t.Error("confirmed refusal did not recover")
			}
			if calls == 1 && !errors.Is(err, avatcado.ErrRateLimited) {
				t.Error("rate limit lost")
			}
		})
	}
}

func TestReadRetriesAndUnknownFields(t *testing.T) {
	var calls int
	var attempts []avatcado.Attempt
	client := newClient(t, func(req *http.Request) (*http.Response, error) {
		calls++
		if calls == 1 {
			out := response(502, "unavailable")
			out.Header.Set("Retry-After", time.Now().UTC().Add(-time.Hour).Format(http.TimeFormat))
			return out, nil
		}
		return response(200, strings.Replace(positive, `"valid"`, `"future":{"flag":true},"valid"`, 1)), nil
	}, avatcado.WithRetries(1), avatcado.WithOnAttempt(func(a avatcado.Attempt) { attempts = append(attempts, a) }))
	got, err := client.VAT.Validate(context.Background(), "DE111111111", nil)
	if err != nil || !got.Data.Valid || len(attempts) != 2 || !attempts[0].WillRetry || attempts[0].RequestID != attempts[1].RequestID || attempts[1].WillRetry {
		t.Fatal("safe read retry failed")
	}
}

type brokenBody struct{ watchedBody }

func (body *brokenBody) Read([]byte) (int, error) { return 0, errors.New("private") }

func TestReadFailureClosesBody(t *testing.T) {
	body := &brokenBody{}
	client := newClient(t, func(*http.Request) (*http.Response, error) { return &http.Response{StatusCode: 200, Body: body}, nil })
	_, err := client.Rates.List(context.Background())
	if !errors.Is(err, avatcado.ErrNetwork) || !body.closed.Load() || strings.Contains(err.Error(), "private") {
		t.Fatal("failed stream leaked")
	}
}

func TestCallerDeadlineAndPerAttemptTimeout(t *testing.T) {
	for _, callerDeadline := range []bool{false, true} {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		timeout := 25 * time.Millisecond
		if callerDeadline {
			cancel()
			ctx, cancel = context.WithTimeout(context.Background(), 25*time.Millisecond)
			timeout = time.Second
		}
		client := newClient(t, func(req *http.Request) (*http.Response, error) {
			deadline, ok := req.Context().Deadline()
			if !ok || time.Until(deadline) > 150*time.Millisecond {
				t.Error("earlier deadline ignored")
			}
			<-req.Context().Done()
			return nil, req.Context().Err()
		}, avatcado.WithTimeout(timeout))
		_, err := client.Rates.List(ctx)
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal("deadline lost")
		}
	}
}

func TestCustomerDataIsAbsentFromLogs(t *testing.T) {
	var attempt avatcado.Attempt
	client := newClient(t, func(req *http.Request) (*http.Response, error) {
		return response(403, `{"error":{"code":"private_lowercase_id","message":"private","docs_url":"https://other.example.test/","upgrade_url":"https://other.example.test/"},"meta":{"request_id":"private"}}`), nil
	}, avatcado.WithOnAttempt(func(a avatcado.Attempt) { attempt = a }))
	_, err := client.Webhooks.GetDelivery(avatcado.WithRequestID(context.Background(), "private"), "00000000-0000-4000-8000-000000000001")
	var e *avatcado.APIError
	if !errors.As(err, &e) || e.DocsURL != "" || e.UpgradeURL != "" || !errors.Is(err, avatcado.ErrPermission) {
		t.Fatal("unexpected permission error")
	}
	var output strings.Builder
	logger := slog.New(slog.NewJSONHandler(&output, nil))
	logger.Error("failed", "attempt", attempt, "error", e, "client", client, "request", avatcado.VATOptions{RequesterVATNumber: "private"})
	raw, _ := json.Marshal(e)
	fmt.Fprint(&output, attempt.Path, attempt.Code, string(raw))
	if strings.Contains(output.String(), "private") || strings.Contains(output.String(), "00000000") {
		t.Error("sensitive values in logs or trace")
	}
}

func TestConfigurationAndArgumentValidation(t *testing.T) {
	for _, option := range []avatcado.Option{nil, avatcado.WithHTTPClient(nil), avatcado.WithTimeout(0), avatcado.WithTotalTimeout(-1), avatcado.WithRetries(-1), avatcado.WithRetries(11), avatcado.WithMaxRetryDelay(0), avatcado.WithBaseURL("http://api.avatcado.com"), avatcado.WithBaseURL("https://example.test"), avatcado.WithBaseURL("http://127.0.0.1:8080@other"), avatcado.WithBaseURL("http://127.0.0.1:65536")} {
		if _, err := avatcado.NewClient("test", option); !errors.Is(err, avatcado.ErrInvalidArgument) {
			t.Error("invalid option accepted")
		}
	}
	for _, key := range []string{"", " ", "test\r\nAuthorization: bad"} {
		if _, err := avatcado.NewClient(key); !errors.Is(err, avatcado.ErrInvalidArgument) {
			t.Error("invalid key accepted")
		}
	}
	client := newClient(t, func(*http.Request) (*http.Response, error) { t.Fatal("dispatched invalid input"); return nil, nil })
	ctx := context.Background()
	check := func(err error) {
		t.Helper()
		if !errors.Is(err, avatcado.ErrInvalidArgument) {
			t.Error("invalid argument accepted")
		}
	}
	_, err := client.Rates.Get(ctx, "../")
	check(err)
	_, err = client.Rates.List(avatcado.WithRequestID(ctx, "bad\r\n"))
	check(err)
	_, err = client.VAT.ValidateBatch(ctx, make([]string, 51), nil)
	check(err)
	_, err = client.VAT.SubmitBatch(ctx, make([]string, 1001), nil)
	check(err)
	_, err = client.VAT.SubmitBatch(ctx, []string{" "}, nil)
	check(err)
	_, err = client.VAT.Validate(ctx, " ", nil)
	check(err)
	_, err = client.EORI.Validate(ctx, " ", nil)
	check(err)
	_, err = client.VAT.Submit(ctx, " ", nil)
	check(err)
	_, err = client.Webhooks.GetDelivery(ctx, "../")
	check(err)
	_, err = client.Webhooks.ReplayDelivery(ctx, "../")
	check(err)
	_, err = client.Webhooks.SetConfig(ctx, avatcado.WebhookConfigParams{URL: "http://example.test"})
	check(err)
	for _, opts := range []*avatcado.DeliveryListOptions{{Limit: 51}, {Limit: -1}, {Status: "other"}, {Cursor: "../"}} {
		_, err = client.Webhooks.ListDeliveries(ctx, opts)
		check(err)
	}
}

func TestPaginationAndReceiverFailure(t *testing.T) {
	page := avatcado.DeliveryPage{Deliveries: []avatcado.Delivery{{ID: "first"}, {ID: "second"}}, HasMore: true}
	if id, ok := page.NextCursor(); !ok || id != "second" {
		t.Error("wrong cursor")
	}
	page.HasMore = false
	if _, ok := page.NextCursor(); ok {
		t.Error("extra page requested")
	}
	client := newClient(t, func(*http.Request) (*http.Response, error) {
		return response(200, `{"data":{"success":false,"status_code":null,"duration_ms":0},"meta":{"request_id":"private"}}`), nil
	})
	got, err := client.Webhooks.Test(context.Background())
	if err != nil || got.Data.Success || got.Data.StatusCode != nil {
		t.Fatal("receiver outcome lost")
	}
}
