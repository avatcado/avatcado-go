package avatcadotest_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	avatcado "github.com/avatcado/avatcado-go"
	"github.com/avatcado/avatcado-go/avatcadotest"
)

func TestVATScenarios(t *testing.T) {
	for _, test := range []struct {
		outcome      avatcadotest.Outcome
		valid, stale bool
		failure      error
	}{
		{avatcadotest.Valid, true, false, nil},
		{avatcadotest.Invalid, false, false, nil},
		{avatcadotest.Stale, true, true, nil},
		{avatcadotest.Malformed, false, false, avatcado.ErrInvalidRequest},
		{avatcadotest.Unavailable, false, false, avatcado.ErrUnavailable},
	} {
		mock := avatcadotest.New().VAT("DE111111111", test.outcome)
		if mock.Verify() == nil {
			t.Fatal("missing call passed verification")
		}
		client, err := mock.Client()
		if err != nil {
			t.Fatal(err)
		}
		result, err := client.VAT.Validate(context.Background(), "DE111111111", nil)
		if !errors.Is(err, test.failure) {
			t.Fatal(err)
		}
		if err == nil && (result.Data.Valid != test.valid || result.Meta.Stale != test.stale) {
			t.Fatal("wrong outcome")
		}
		if mock.Calls() != 1 || mock.Verify() != nil {
			t.Error("wrong call count")
		}
		_, err = client.Rates.List(context.Background())
		if !errors.Is(err, avatcado.ErrNetwork) || mock.Verify() == nil {
			t.Error("unexpected request accepted")
		}
		if strings.Contains(fmt.Sprintf("%+v %#v %v", mock, mock, mock.Verify()), "DE111111111") {
			t.Fatal("mock diagnostics leaked private data")
		}
	}
}

func TestExactOfflineResponses(t *testing.T) {
	mock := avatcadotest.New().Respond(avatcadotest.Exchange{
		Method: "POST", Path: "/v1/validate/async", RequestBody: `{"cache":false,"vat_number":"DE111111111"}`,
		Status: 429, Headers: http.Header{"Retry-After": {"7"}},
		Body: `{"error":{"code":"rate_limit_exceeded","message":"quota"},"meta":{"request_id":"offline"}}`,
	})
	client, err := mock.Client()
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.VAT.Submit(context.Background(), "DE111111111", &avatcado.VATOptions{Cache: avatcado.Bool(false)})
	var e *avatcado.APIError
	if !errors.As(err, &e) || *e.RateLimit.RetryAfter != 7*time.Second || mock.Verify() != nil {
		t.Error("wrong synthetic reply")
	}
}

func TestMismatchedBodyFails(t *testing.T) {
	mock := avatcadotest.New().Respond(avatcadotest.Exchange{Method: "POST", Path: "/v1/validate/async", RequestBody: `{"vat_number":"DE111111111"}`, Status: 400, Body: "{}"})
	client, err := mock.Client()
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.VAT.Submit(context.Background(), "DE111111111", &avatcado.VATOptions{Cache: avatcado.Bool(false)})
	if !errors.Is(err, avatcado.ErrNetwork) || mock.Verify() == nil {
		t.Error("unexpected flag ignored")
	}
}

func TestConcurrentExpectations(t *testing.T) {
	mock := avatcadotest.New()
	for i := range 32 {
		mock.VAT(fmt.Sprintf("DE%09d", i), avatcadotest.Valid)
	}
	client, err := mock.Client()
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := range 32 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			number := fmt.Sprintf("DE%09d", i)
			result, err := client.VAT.Validate(context.Background(), number, nil)
			if err != nil || result.Data.VATNumber != number {
				t.Error("unexpected concurrent response")
			}
		}()
	}
	wg.Wait()
	if mock.Calls() != 32 || mock.Verify() != nil {
		t.Fatal("lost mock calls")
	}
}

func TestSignedCallback(t *testing.T) {
	raw := []byte(`{"event":"test","data":{"message":"ok"},"created_at":"2026-01-15T12:00:00Z"}`)
	now := time.Unix(1768478400, 0)
	h := avatcadotest.SignWebhook(raw, "synthetic", now)
	event, err := avatcado.VerifyWebhook(raw, h, "synthetic", &avatcado.WebhookOptions{Now: now})
	if err != nil || event.(*avatcado.TestEvent).Data.Message != "ok" {
		t.Error("invalid mock signature")
	}
}
