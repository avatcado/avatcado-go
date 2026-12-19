package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/avatcado/avatcado-go/avatcadotest"
)

func TestCheckout(t *testing.T) {
	for scenario, want := range map[string]string{"valid": "Verified", "invalid": "Unregistered", "malformed": "Correct format", "outage": "Retry later", "stale": "Review"} {
		var output bytes.Buffer
		if err := run(context.Background(), []string{scenario}, &output); err != nil || !strings.Contains(output.String(), want) {
			t.Fatalf("incorrect %s decision", scenario)
		}
	}
	if err := run(context.Background(), []string{"unknown"}, io.Discard); err == nil {
		t.Fatal("unexpected input accepted")
	}
}

func TestCheckoutWithCancelledRequest(t *testing.T) {
	mock := avatcadotest.New()
	client, err := mock.Client()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if check(ctx, client, "DE111111111") != "Retry later" || mock.Calls() != 0 {
		t.Fatal("cancelled checkout sent")
	}
}

func TestReceiver(t *testing.T) {
	const secret = "synthetic"
	const raw = `{"event":"validation.completed","data":{"valid":false,"vat_number":"DE000000000","country_code":"DE","company":null,"requested_at":"2026-01-15T12:00:00Z"},"meta":{"request_id":"00000000-0000-4000-8000-000000000004"},"created_at":"2026-01-15T12:00:00Z"}`
	inbox := newInbox(secret)
	deliver := func(body string) int {
		req := httptest.NewRequest(http.MethodPost, "/receive", strings.NewReader(body))
		req.Header = avatcadotest.SignWebhook([]byte(raw), secret, time.Now())
		response := httptest.NewRecorder()
		inbox.ServeHTTP(response, req)
		return response.Code
	}
	if deliver(raw+" ") != http.StatusBadRequest || inbox.size() != 0 {
		t.Fatal("tampered event accepted")
	}
	var wg sync.WaitGroup
	for range 24 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if deliver(raw) != http.StatusNoContent {
				t.Error("verified event rejected")
			}
		}()
	}
	wg.Wait()
	if inbox.size() != 1 {
		t.Error("duplicate delivery accepted")
	}
}
