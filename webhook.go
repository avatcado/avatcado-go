package avatcado

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// WebhookOptions configures the age check. Leave Now zero to use the system clock.
// Tolerance defaults to five minutes and may only narrow that window.
type WebhookOptions struct {
	Now       time.Time
	Tolerance *time.Duration
}

// WebhookEvent is one verified event. Use a type switch to handle its payload.
type WebhookEvent interface {
	// EventKey identifies a signed job across delivery attempts. Test messages have no job.
	// Claim this key atomically with the business change, scoped to the receiving account.
	EventKey() (string, bool)
	webhookEvent()
}

func (*TestEvent) webhookEvent()                {}
func (*ValidationCompletedEvent) webhookEvent() {}
func (*ValidationFailedEvent) webhookEvent()    {}
func (*BatchCompletedEvent) webhookEvent()      {}

// EventKey returns no business key for a test.
func (*TestEvent) EventKey() (string, bool) { return "", false }

// EventKey returns the signed validation job key.
func (v *ValidationCompletedEvent) EventKey() (string, bool) {
	return "validation:" + v.Meta.RequestID, true
}

// EventKey returns the signed validation job key.
func (v *ValidationFailedEvent) EventKey() (string, bool) {
	return "validation:" + v.Meta.RequestID, true
}

// EventKey returns the signed batch key.
func (v *BatchCompletedEvent) EventKey() (string, bool) { return "batch:" + v.Data.BatchID, true }

var (
	signedTime   = regexp.MustCompile(`^[1-9][0-9]{0,11}$`)
	signedDigest = regexp.MustCompile(`^sha256=[a-f0-9]{64}$`)
)

// signedHeaders accepts a complete current or legacy pair, or both with equal values.
// HTTP headers can be supplied manually with different casing or multiple lines.
func signedHeaders(headers http.Header) (map[string]string, error) {
	values := map[string]string{}
	families := map[string]int{}
	for name, entries := range headers {
		name = strings.ToLower(name)
		for _, prefix := range []string{"x-avatcado-", "x-vatly-"} {
			key, ok := strings.CutPrefix(name, prefix)
			if !ok {
				continue
			}
			var bit int
			switch key {
			case "signature":
				bit = 1
			case "timestamp":
				bit = 2
			case "event":
				bit = 4
			case "delivery-id":
				bit = 8
			default:
				continue
			}
			if len(entries) != 1 || entries[0] == "" || strings.Contains(entries[0], ",") || families[prefix]&bit != 0 {
				return nil, ErrWebhookSignature
			}
			families[prefix] |= bit
			if current, found := values[key]; found && current != entries[0] {
				return nil, ErrWebhookSignature
			}
			values[key] = entries[0]
		}
	}
	for _, bits := range families {
		if pair := bits & 3; pair != 0 && pair != 3 {
			return nil, ErrWebhookSignature
		}
	}
	if !signedDigest.MatchString(values["signature"]) {
		return nil, ErrWebhookSignature
	}
	if !signedTime.MatchString(values["timestamp"]) {
		return nil, ErrWebhookTimestamp
	}
	return values, nil
}

// VerifyWebhook authenticates an unmodified raw HTTP body locally before decoding it.
// Keep the original multi-value headers. Only the body and timestamp are signed.
// Never use the delivery ID or an unsigned header to authorize a business operation.
func VerifyWebhook(body []byte, headers http.Header, secret string, options *WebhookOptions) (WebhookEvent, error) {
	if strings.TrimSpace(secret) == "" {
		return nil, ErrWebhookSignature
	}
	if len(body) > maxReplyBytes {
		return nil, ErrWebhookPayload
	}
	now, window := time.Now(), 5*time.Minute
	if options != nil {
		if !options.Now.IsZero() {
			now = options.Now
		}
		if options.Tolerance != nil {
			window = *options.Tolerance
		}
	}
	if window < 0 || window > 5*time.Minute {
		return nil, ErrInvalidArgument
	}
	values, err := signedHeaders(headers)
	if err != nil {
		return nil, err
	}
	timestamp := values["timestamp"]
	issued, _ := strconv.ParseInt(timestamp, 10, 64)
	if time.Unix(now.Unix(), 0).Sub(time.Unix(issued, 0)).Abs() > window {
		return nil, ErrWebhookTimestamp
	}
	raw := bytes.Clone(body)
	received, _ := hex.DecodeString(values["signature"][7:])
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp + "."))
	mac.Write(raw)
	if !hmac.Equal(mac.Sum(nil), received) {
		return nil, ErrWebhookSignature
	}
	return decodeWebhook(raw, values["event"])
}

func decodeWebhook(raw []byte, header string) (WebhookEvent, error) {
	if !uniqueJSON(raw) {
		return nil, ErrWebhookPayload
	}
	root := object(raw)
	var kind string
	if !root.require("created_at", "data", "event") || json.Unmarshal(root["event"], &kind) != nil || header != "" && header != kind {
		return nil, ErrWebhookPayload
	}
	data, meta := object(root["data"]), object(root["meta"])
	switch kind {
	case "test":
		var event TestEvent
		if data.require("message") && json.Unmarshal(raw, &event) == nil && event.Data.Message != "" {
			return &event, nil
		}
	case "validation.completed":
		var event ValidationCompletedEvent
		if validLookup(data, "vat_number") && meta.require("request_id") && json.Unmarshal(raw, &event) == nil && event.Data.VATNumber != "" && uuidPattern.MatchString(event.Meta.RequestID) {
			return &event, nil
		}
	case "validation.failed":
		var event ValidationFailedEvent
		if data.require("vat_number") && meta.require("request_id") && object(root["error"]).require("code", "message") && json.Unmarshal(raw, &event) == nil && event.Error.Code != "" && event.Data.VATNumber != "" && uuidPattern.MatchString(event.Meta.RequestID) {
			return &event, nil
		}
	case "batch.completed":
		var event BatchCompletedEvent
		if data.require("batch_id") && json.Unmarshal(raw, &event) == nil && uuidPattern.MatchString(event.Data.BatchID) && validBatch(data, event.Data.Results, event.Data.Summary, true) {
			return &event, nil
		}
	}
	return nil, ErrWebhookPayload
}
