package avatcado_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	avatcado "github.com/avatcado/avatcado-go"
)

func TestErrorCopiesDoNotExposeRequestData(t *testing.T) {
	var private = "private"
	api := avatcado.APIError{Problem: avatcado.Problem{Message: private, VATNumber: private}, StatusCode: 403, RequestID: private, ValidationID: private}
	local := avatcado.RequestError{RequestID: private}
	for _, value := range []any{api, &api, local, &local, []avatcado.APIError{api}, []avatcado.RequestError{local}} {
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		logged := fmt.Sprintf("%v %+v %#v %s", value, value, value, raw)
		if strings.Contains(logged, private) {
			t.Errorf("error copy leaks context in %T", value)
		}
	}
}

func TestInterruptedResponsesRespectKnownStatus(t *testing.T) {
	t.Run("MalformedRedirectHost", func(t *testing.T) {
		checkMalformedRedirect(t, "https://[::")
	})
	for _, status := range []int{200, 307, 400, 401, 403, 404, 422, 429, 500, 502, 503, 504} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			var calls int
			first := &brokenBody{}
			client := newClient(t, func(*http.Request) (*http.Response, error) {
				calls++
				if calls > 1 {
					return response(200, positive), nil
				}
				return &http.Response{StatusCode: status, Body: first, Header: http.Header{"Retry-After": {"0"}}}, nil
			}, avatcado.WithRetries(1))
			result, err := client.VAT.Validate(t.Context(), "DE111111111", nil)
			if !first.closed.Load() {
				t.Fatal("interrupted body was not closed")
			}
			switch status {
			case 200, 502, 503, 504:
				if calls != 2 || err != nil || !result.Data.Valid {
					t.Error("transient read could not recover")
				}
			default:
				var failure *avatcado.RequestError
				if calls != 1 || result != nil || !errors.As(err, &failure) || failure.StatusCode != status || failure.Retryable {
					t.Error("a known terminal status was retried")
				}
			}
		})
	}
}

type cancellingBody struct {
	io.Reader
	cancel context.CancelFunc
	closes int
}

func (b *cancellingBody) Close() error {
	b.closes++
	b.cancel()
	return nil
}

func TestCancellationDuringResponseCleanup(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	body := &cancellingBody{Reader: strings.NewReader(positive), cancel: cancel}
	var calls int
	client := newClient(t, func(*http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: 200, Body: body}, nil
	}, avatcado.WithRetries(1))
	result, err := client.VAT.Validate(ctx, "DE111111111", nil)
	if result != nil || !errors.Is(err, context.Canceled) || body.closes != 1 || calls != 1 {
		t.Error("cancelled response became a completed answer")
	}
}

func TestInvalidProvenanceAndAmbiguousSuccess(t *testing.T) {
	for _, parts := range [][2]string{
		{`"source":"test"`, `"source":""`},
		{`"source_status":"live"`, `"source_status":"other"`},
		{`"source_status":"live"`, `"source_status":"cached"`},
		{`"source_status":"live"`, `"source_status":"unavailable"`},
		{`"source_status":"live"`, `"source_status":"live","ſource_status":"fallback"`},
		{`"mode":"test"`, `"mode":"example"`},
		{`"country_code":"DE"`, `"country_code":""`},
		{`"stale":false`, `"stale":true`},
		{`"cached":false`, `"cached":true`},
		{`"data":`, `"ERROR":{"code":"denied"},"data":`},
	} {
		client := newClient(t, func(*http.Request) (*http.Response, error) {
			return response(200, strings.Replace(positive, parts[0], parts[1], 1)), nil
		})
		result, err := client.VAT.Validate(t.Context(), "DE111111111", nil)
		if result != nil || !errors.Is(err, avatcado.ErrInvalidResponse) {
			t.Errorf("accepted inconsistent fields %s", parts[1])
		}
	}
}

func TestBatchMustAccountForAllSubmittedRows(t *testing.T) {
	const syncReply = `{"data":{"results":[{"data":{"valid":true,"vat_number":"DE111111111","company":null,"country_code":"DE","requested_at":"2026-01-15T12:00:00Z"},"meta":{"source":"vies","source_status":"live","cached":false,"stale":false}}],"summary":{"total":1,"succeeded":1,"failed":0}},"meta":{"request_id":"offline"}}`
	const asyncReply = `{"data":{"batch_id":"00000000-0000-4000-8000-000000000001","status":"pending","total":1,"accepted":1,"rejected":[]},"meta":{"request_id":"offline"}}`
	for _, check := range []struct {
		name   string
		queued bool
		rows   int
		reply  string
	}{
		{"short synchronous answer", false, 2, syncReply},
		{"short asynchronous answer", true, 2, asyncReply},
		{"incomplete source", false, 1, strings.Replace(syncReply, `"source":"vies",`, "", 1)},
		{"missing status", false, 1, strings.Replace(syncReply, `"source_status":"live",`, "", 1)},
		{"empty number", false, 1, strings.Replace(syncReply, "DE111111111", "", 1)},
	} {
		t.Run(check.name, func(t *testing.T) {
			client := newClient(t, func(r *http.Request) (*http.Response, error) {
				defer r.Body.Close()
				if check.queued {
					return response(202, check.reply), nil
				}
				return response(200, check.reply), nil
			})
			numbers := []string{"DE111111111", "DE111111111"}[:check.rows]
			var err error
			if check.queued {
				_, err = client.VAT.SubmitBatch(t.Context(), numbers, nil)
			} else {
				_, err = client.VAT.ValidateBatch(t.Context(), numbers, nil)
			}
			if !errors.Is(err, avatcado.ErrInvalidResponse) {
				t.Error("unsafe row join")
			}
		})
	}
}

func TestWebhookResponsesValidateReceiverEvidence(t *testing.T) {
	const envelope = `{"data":%s,"meta":{"request_id":"test"}}`
	for _, check := range []struct {
		name, body string
		invoke     func(*avatcado.Client) error
	}{
		{"unconfirmed deletion", `{"deleted":false}`, func(c *avatcado.Client) error { _, err := c.Webhooks.DeleteConfig(t.Context()); return err }},
		{"plain HTTP", `{"url":"http://example.test","enabled":true,"signing_secret":"example","created_at":"2026-01-15T12:00:00Z"}`, func(c *avatcado.Client) error { _, err := c.Webhooks.GetConfig(t.Context()); return err }},
		{"blank secret", `{"url":"https://example.test","enabled":true,"signing_secret":" ","created_at":"2026-01-15T12:00:00Z"}`, func(c *avatcado.Client) error { _, err := c.Webhooks.GetConfig(t.Context()); return err }},
		{"invalid status", `{"success":true,"status_code":700,"duration_ms":0}`, func(c *avatcado.Client) error { _, err := c.Webhooks.Test(t.Context()); return err }},
		{"negative time", `{"success":false,"status_code":null,"duration_ms":-1}`, func(c *avatcado.Client) error { _, err := c.Webhooks.Test(t.Context()); return err }},
		{"invalid cursor", `{"deliveries":[{"id":"invalid","event_type":"test","url":"https://example.test","success":true,"response_status":200,"duration_ms":50,"attempt_number":1,"created_at":"2026-01-15T12:00:00Z"}],"has_more":true}`, func(c *avatcado.Client) error { _, err := c.Webhooks.ListDeliveries(t.Context(), nil); return err }},
	} {
		t.Run(check.name, func(t *testing.T) {
			client := newClient(t, func(*http.Request) (*http.Response, error) {
				return response(200, fmt.Sprintf(envelope, check.body)), nil
			})
			if !errors.Is(check.invoke(client), avatcado.ErrInvalidResponse) {
				t.Error("untrusted response was accepted")
			}
		})
	}
}

func TestConflictingRetryDelaysDoNotRepeatWrites(t *testing.T) {
	var calls int
	client := newClient(t, func(r *http.Request) (*http.Response, error) {
		calls++
		defer r.Body.Close()
		res := response(429, burst)
		res.Header["Retry-After"] = []string{"0", "3600"}
		return res, nil
	}, avatcado.WithRetries(1))
	_, err := client.VAT.Submit(t.Context(), "DE111111111", nil)
	if calls != 1 || !errors.Is(err, avatcado.ErrRateLimited) {
		t.Error("ambiguous retry delays triggered another write")
	}
}

func TestRegistryMetadataRemainsEndpointSpecific(t *testing.T) {
	for _, check := range []struct {
		name, status, source string
		eori, valid          bool
	}{
		{"new register", "live", "future_registry", false, true},
		{"ordinary cache", "cached", "vies", false, true},
		{"unavailable register", "unavailable", "hmrc", true, true},
		{"degraded register", "degraded", "vies", false, true},
		{"fallback is VAT only", "fallback", "anaf", true, false},
		{"degraded is VAT only", "degraded", "ec_eos", true, false},
	} {
		t.Run(check.name, func(t *testing.T) {
			raw := strings.Replace(positive, `"source":"test"`, `"source":"`+check.source+`","extra":42`, 1)
			raw = strings.Replace(raw, `"source_status":"live"`, `"source_status":"`+check.status+`"`, 1)
			if check.status != "live" && check.status != "fallback" {
				raw = strings.Replace(raw, `"cached":false`, `"cached":true,"cached_at":"2026-01-15T11:59:00Z"`, 1)
			}
			if check.eori {
				raw = strings.Replace(raw, "vat_number", "eori_number", 1)
			}
			client := newClient(t, func(*http.Request) (*http.Response, error) { return response(200, raw), nil })
			var err error
			if check.eori {
				_, err = client.EORI.Validate(t.Context(), "DE111111111", nil)
			} else {
				_, err = client.VAT.Validate(t.Context(), "DE111111111", nil)
			}
			if (err == nil) != check.valid {
				t.Errorf("unexpected provenance result %v", err)
			}
		})
	}
}

type cancelledStream struct {
	ctx    context.Context
	cancel context.CancelFunc
	watchedBody
}

func (stream *cancelledStream) Read([]byte) (int, error) {
	stream.cancel()
	<-stream.ctx.Done()
	return 0, stream.ctx.Err()
}

func TestCancellationDuringResponseRead(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var calls int
	var stream *cancelledStream
	client := newClient(t, func(r *http.Request) (*http.Response, error) {
		calls++
		stream = &cancelledStream{ctx: r.Context(), cancel: cancel}
		return &http.Response{StatusCode: 200, Body: stream}, nil
	}, avatcado.WithRetries(1))
	result, err := client.VAT.Validate(ctx, "DE111111111", nil)
	if calls != 1 || result != nil || !errors.Is(err, context.Canceled) || !stream.closed.Load() {
		t.Fatal("cancelled stream was reused or leaked")
	}
}

func TestFutureFieldsOnRatesRemainOptional(t *testing.T) {
	client := newClient(t, func(*http.Request) (*http.Response, error) {
		return response(200, `{"data":[],"meta":{"request_id":"offline","count":0,"mode":"new_optional_field"}}`), nil
	})
	if _, err := client.Rates.List(t.Context()); err != nil {
		t.Error("unrelated metadata must remain extensible")
	}
}

func TestRedirectLocationCannotTriggerRetry(t *testing.T) {
	checkMalformedRedirect(t, "/moved/%zz")
}

func checkMalformedRedirect(t *testing.T, location string) {
	t.Helper()
	for _, status := range []int{301, 302, 303, 307, 308} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			first := response(status, "redirect")
			first.Header.Set("Location", location)
			first.Header.Set("Retry-After", "60")
			first.Header.Set("X-Request-ID", "first")
			var calls int
			client := newClient(t, func(*http.Request) (*http.Response, error) {
				calls++
				if calls > 1 {
					return response(200, positive), nil
				}
				return first, nil
			}, avatcado.WithRetries(1))
			result, err := client.VAT.Validate(t.Context(), "DE111111111", nil)
			var failure *avatcado.APIError
			if calls != 1 || result != nil || !errors.As(err, &failure) || failure.StatusCode != status || failure.Retryable ||
				failure.RequestID != "first" || failure.RateLimit.RetryAfter == nil || *failure.RateLimit.RetryAfter != time.Minute {
				t.Fatalf("redirect was lost after %d attempts", calls)
			}
			if first.Header.Get("Location") != location || !first.Body.(*watchedBody).closed.Load() {
				t.Error("transport response mutated or left open")
			}
		})
	}
}
