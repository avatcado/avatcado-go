package avatcado_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	avatcado "github.com/avatcado/avatcado-go"
)

const signingSecret = "synthetic webhook key"
const signed = `{"event":"validation.completed","data":{"valid":false,"vat_number":"DE000000000","country_code":"DE","company":null,"requested_at":"2026-01-15T12:00:00Z"},"meta":{"request_id":"00000000-0000-4000-8000-000000000004","source":"vies","source_status":"live","cached":false,"stale":false},"created_at":"2026-01-15T12:00:00Z"}`

func signedHeaders(body string) http.Header {
	mac := hmac.New(sha256.New, []byte(signingSecret))
	mac.Write([]byte("1768478400." + body))
	h := make(http.Header)
	h.Set("X-Avatcado-Timestamp", "1768478400")
	h.Set("X-Avatcado-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	return h
}

func TestVerifyWebhookUsesExactBytesAndSignedEventKey(t *testing.T) {
	raw := "  " + signed + "\n"
	headers := signedHeaders(raw)
	options := &avatcado.WebhookOptions{Now: time.Unix(1768478700, 900)}
	headers.Set("X-Avatcado-Delivery-ID", "unsigned")
	headers.Set("X-Avatcado-Event", "validation.completed")
	event, err := avatcado.VerifyWebhook([]byte(raw), headers, signingSecret, options)
	if err != nil {
		t.Fatal(err)
	}
	completed, ok := event.(*avatcado.ValidationCompletedEvent)
	if !ok || completed.Data.Valid || completed.Data.ConsultationNumber != nil {
		t.Fatal("expected a completed negative answer")
	}
	if key, ok := event.EventKey(); !ok || key != "validation:00000000-0000-4000-8000-000000000004" {
		t.Fatal("incorrect signed job identifier")
	}
	if _, err = avatcado.VerifyWebhook([]byte(signed), headers, signingSecret, options); !errors.Is(err, avatcado.ErrWebhookSignature) {
		t.Error("accepted modified bytes")
	}
	for _, seconds := range []int64{1768478701, 1768478099} {
		options.Now = time.Unix(seconds, 0)
		if _, err = avatcado.VerifyWebhook([]byte(raw), headers, signingSecret, options); !errors.Is(err, avatcado.ErrWebhookTimestamp) {
			t.Error("accepted expired or future event")
		}
	}
	options.Now = time.Unix(1768478400, 0)
	for _, window := range []time.Duration{-1, 5*time.Minute + 1} {
		options.Tolerance = &window
		if _, err = avatcado.VerifyWebhook([]byte(raw), headers, signingSecret, options); err == nil {
			t.Error("invalid tolerance accepted")
		}
	}
	zero := time.Duration(0)
	options.Tolerance = &zero
	if _, err = avatcado.VerifyWebhook([]byte(raw), headers, signingSecret, options); err != nil {
		t.Fatal(err)
	}
}

func TestAmbiguousWebhookHeaders(t *testing.T) {
	options := &avatcado.WebhookOptions{Now: time.Unix(1768478400, 0)}
	for _, change := range []func(http.Header){
		func(h http.Header) { h.Add("X-Avatcado-Signature", h.Get("X-Avatcado-Signature")) },
		func(h http.Header) { h["x-avatcado-signature"] = h.Values("X-Avatcado-Signature") },
		func(h http.Header) { h.Set("X-Vatly-Signature", h.Get("X-Avatcado-Signature")) },
		func(h http.Header) { h.Set("X-Vatly-Timestamp", "1768478400"); h.Del("X-Avatcado-Timestamp") },
		func(h http.Header) {
			h.Set("X-Vatly-Timestamp", "1768478400")
			h.Set("X-Vatly-Signature", "sha256="+strings.Repeat("a", 64))
		},
		func(h http.Header) { h.Set("X-Avatcado-Event", "validation.failed") },
		func(h http.Header) { h.Set("X-Avatcado-Delivery-ID", "first"); h.Set("X-Vatly-Delivery-ID", "second") },
		func(h http.Header) { h.Set("X-Avatcado-Timestamp", "01768478400") },
		func(h http.Header) { h.Set("X-Avatcado-Signature", "sha256=abc") },
	} {
		h := signedHeaders(signed)
		change(h)
		if _, err := avatcado.VerifyWebhook([]byte(signed), h, signingSecret, options); err == nil {
			t.Fatal("ambiguous headers accepted")
		}
	}
	h := signedHeaders(signed)
	legacy := http.Header{"x-vatly-signature": h.Values("X-Avatcado-Signature"), "x-vatly-timestamp": h.Values("X-Avatcado-Timestamp")}
	if _, err := avatcado.VerifyWebhook([]byte(signed), legacy, signingSecret, options); err != nil {
		t.Fatal("legacy headers rejected")
	}
	for _, secret := range []string{"", " ", "wrong"} {
		if _, err := avatcado.VerifyWebhook([]byte(signed), h, secret, options); err == nil {
			t.Error("wrong secret accepted")
		}
	}
}

func TestSignedMalformedWebhooks(t *testing.T) {
	for _, raw := range []string{
		"not JSON", signed + "{}", strings.Replace(signed, "validation.completed", "other", 1),
		strings.Replace(signed, `"valid":false`, `"valid":true,"Valid":false`, 1),
		strings.Replace(signed, `"valid":false,`, "", 1),
		strings.Replace(signed, `"created_at":`, `"created":`, 1),
		strings.Replace(signed, `"request_id":`, `"id":`, 1),
	} {
		if _, err := avatcado.VerifyWebhook([]byte(raw), signedHeaders(raw), signingSecret, &avatcado.WebhookOptions{Now: time.Unix(1768478400, 0)}); !errors.Is(err, avatcado.ErrWebhookPayload) {
			t.Fatal("malformed signed event accepted")
		}
	}
}
