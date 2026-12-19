package avatcado

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"
)

// encoding/json otherwise accepts duplicate object fields and invalid UTF-8.
// The two passes keep ambiguity checks separate from typed contract checks.
func uniqueJSON(body []byte) bool {
	if !utf8.Valid(body) {
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if !oneValue(decoder, 0) {
		return false
	}
	_, err := decoder.Token()
	return err == io.EOF
}

// Match the Unicode simple folding used by encoding/json. Lowercasing alone
// misses alternate spellings of ASCII keys, including the long s.
func fieldIdentity(name string) string {
	return strings.Map(func(r rune) rune {
		if r < utf8.RuneSelf {
			if 'A' <= r && r <= 'Z' {
				return r - 'A' + 'a'
			}
			return r
		}
		smallest := r
		for candidate := unicode.SimpleFold(r); candidate != r; candidate = unicode.SimpleFold(candidate) {
			smallest = min(smallest, candidate)
		}
		if 'A' <= smallest && smallest <= 'Z' {
			return smallest - 'A' + 'a'
		}
		return smallest
	}, name)
}

func oneValue(decoder *json.Decoder, depth int) bool {
	if depth > 64 {
		return false
	}
	token, err := decoder.Token()
	if err != nil {
		return false
	}
	opening, compound := token.(json.Delim)
	if !compound {
		return true
	}
	if opening != '{' && opening != '[' {
		return false
	}
	var keys map[string]bool
	if opening == '{' {
		keys = make(map[string]bool)
	}
	for decoder.More() {
		if keys != nil {
			key, err := decoder.Token()
			name, ok := key.(string)
			if err != nil || !ok {
				return false
			}
			normalized := fieldIdentity(name)
			if keys[normalized] {
				return false
			}
			keys[normalized] = true
		}
		if !oneValue(decoder, depth+1) {
			return false
		}
	}
	end, err := decoder.Token()
	return err == nil && ((opening == '{' && end == json.Delim('}')) || (opening == '[' && end == json.Delim(']')))
}

type fields map[string]json.RawMessage

func object(body []byte) fields {
	var data fields
	if json.Unmarshal(body, &data) != nil {
		return nil
	}
	return data
}

func (f fields) require(names ...string) bool {
	for _, name := range names {
		if f[name] == nil || bytes.Equal(f[name], []byte("null")) {
			return false
		}
	}
	return true
}

func (f fields) array(name string) ([]fields, bool) {
	var rows []fields
	if !f.require(name) || json.Unmarshal(f[name], &rows) != nil {
		return nil, false
	}
	return rows, true
}

func (f fields) text(key string) string {
	var value string
	if json.Unmarshal(f[key], &value) != nil {
		return ""
	}
	return value
}

// Current direct results always include provenance. Historical signed rows
// can lack it and are handled separately by the webhook decoder.
func validProvenance(meta fields, eori bool) bool {
	if !meta.require("source", "source_status", "cached", "stale") || strings.TrimSpace(meta.text("source")) == "" {
		return false
	}
	cached := bytes.Equal(meta["cached"], []byte("true"))
	stale := bytes.Equal(meta["stale"], []byte("true"))
	if cached != meta.require("cached_at") || stale && !cached {
		return false
	}
	switch SourceStatus(meta.text("source_status")) {
	case SourceLive:
		return !cached
	case SourceCached:
		return cached && !stale
	case SourceUnavailable:
		return cached
	case SourceFallback:
		return !eori && !cached
	case SourceDegraded:
		return !eori && cached
	}
	return false
}

func validLookup(data fields, number string) bool {
	if !data.require("valid", number, "country_code", "requested_at") || data["company"] == nil {
		return false
	}
	return countryPattern.MatchString(data.text("country_code")) &&
		strings.TrimSpace(data.text(number)) != "" &&
		(!data.require("company") || object(data["company"]).require("name"))
}

func validBatch(data fields, results []BatchItem, summary BatchSummary, historical bool) bool {
	rows, ok := data.array("results")
	if !ok || len(rows) == 0 || len(rows) != len(results) || !object(data["summary"]).require("total", "succeeded", "failed") {
		return false
	}
	failed := 0
	for i, row := range rows {
		item := &results[i]
		if !row.require("meta") || (item.Data == nil) == (item.Error == nil) {
			return false
		}
		if item.Error != nil {
			if !object(row["error"]).require("code", "message") || item.Error.Code == "" {
				return false
			}
			if item.Error.VATNumber == "" {
				item.Error.VATNumber = item.Meta.VATNumber
			}
			if item.Error.VATNumber == "" {
				return false
			}
			failed++
		} else {
			if !validLookup(object(row["data"]), "vat_number") {
				return false
			}
			if !historical && !validProvenance(object(row["meta"]), false) {
				return false
			}
		}
	}
	return summary.Total == len(results) && summary.Failed == failed && summary.Succeeded == len(results)-failed
}

func validRate(data fields) bool {
	if !data.require("country_code", "country_name", "currency", "standard_rate", "other_rates", "updated_at") {
		return false
	}
	rows, ok := data.array("other_rates")
	if !ok {
		return false
	}
	for _, row := range rows {
		if !row.require("rate", "type") {
			return false
		}
	}
	return true
}

func validAttempt(status *int, duration *int) bool {
	return (status == nil || *status >= 100 && *status <= 599) && (duration == nil || *duration >= 0)
}

func validDelivery(data fields, delivery Delivery) bool {
	return data.require("id", "event_type", "url", "success", "attempt_number", "created_at") &&
		data["response_status"] != nil && data["duration_ms"] != nil &&
		uuidPattern.MatchString(delivery.ID) && delivery.AttemptNumber >= 1 &&
		strings.TrimSpace(delivery.EventType) != "" && validReceiver(delivery.URL) &&
		validAttempt(delivery.ResponseStatus, delivery.DurationMS)
}

// Validate required presence explicitly so missing valid, cached and stale cannot become false.
func decodeResponse[D, M any](raw []byte, result *Response[D, M], batchSize int) bool {
	if !uniqueJSON(raw) || json.Unmarshal(raw, result) != nil {
		return false
	}
	body := object(raw)
	for key := range body {
		if strings.EqualFold(key, "error") {
			return false
		}
	}
	if !body.require("data", "meta") {
		return false
	}
	meta := object(body["meta"])
	switch any(result.Meta).(type) {
	case VATMeta, EORIMeta, BatchMeta:
		if meta.require("mode") && meta.text("mode") != "test" {
			return false
		}
	}
	var id string
	if json.Unmarshal(meta["request_id"], &id) != nil || strings.TrimSpace(id) == "" {
		return false
	}
	if rates, ok := any(result.Data).([]VATRate); ok {
		rows, valid := body.array("data")
		var count int
		if !valid || !meta.require("count") || json.Unmarshal(meta["count"], &count) != nil || count != len(rates) {
			return false
		}
		for _, row := range rows {
			if !validRate(row) {
				return false
			}
		}
		return true
	}
	data := object(body["data"])
	switch value := any(result.Data).(type) {
	case VATResult:
		return value.VATNumber != "" && validLookup(data, "vat_number") && validProvenance(meta, false)
	case EORIResult:
		return value.EORINumber != "" && validLookup(data, "eori_number") && validProvenance(meta, true)
	case BatchResult:
		return len(value.Results) == batchSize && validBatch(data, value.Results, value.Summary, false)
	case Submission:
		return uuidPattern.MatchString(value.RequestID) && value.Status == SubmissionPending && value.VATNumber != ""
	case BatchSubmission:
		entries, ok := data.array("rejected")
		if !ok || !data.require("accepted", "total") || data["batch_id"] == nil ||
			value.Total != batchSize || value.Total < 1 || value.Accepted < 0 ||
			value.Total-value.Accepted != len(entries) {
			return false
		}
		for _, row := range entries {
			if !row.require("vat_number") || !object(row["error"]).require("code", "message") {
				return false
			}
		}
		if value.Accepted == 0 {
			return value.BatchID == nil && value.Status == SubmissionCompleted
		}
		return value.BatchID != nil && uuidPattern.MatchString(*value.BatchID) && value.Status == SubmissionPending
	case VATRate:
		return validRate(data)
	case WebhookConfig:
		return data.require("url", "signing_secret", "enabled", "created_at") && strings.TrimSpace(value.SigningSecret) != "" && validReceiver(value.URL)
	case Deletion:
		return data.require("deleted") && value.Deleted
	case DeliveryOutcome:
		return data.require("success", "duration_ms") && data["status_code"] != nil && validAttempt(value.StatusCode, value.DurationMS)
	case DeliveryPage:
		rows, ok := data.array("deliveries")
		if !ok || !data.require("has_more") || (len(rows) == 0 && value.HasMore) {
			return false
		}
		for i, row := range rows {
			if !validDelivery(row, value.Deliveries[i]) {
				return false
			}
		}
		return true
	case DeliveryDetail:
		return validDelivery(data, value.Delivery) && data.require("request_headers", "request_payload") &&
			object(value.RequestPayload) != nil && data["response_body"] != nil
	}
	return false
}
