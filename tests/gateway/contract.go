package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path"
	"reflect"
	"strconv"
	"strings"
	"time"

	avatcado "github.com/avatcado/avatcado-go"
)

const key = "avat_test_sdk_fixture"

type callback struct {
	Headers map[string]string
	Body    string
}

type scenario struct {
	ID, Operation string
	Request       struct {
		Method, Path string
		Headers      map[string]string
		Body         json.RawMessage
	}
	Response struct {
		Status  int
		Headers map[string]string
		Body    json.RawMessage
	}
	Callbacks []callback
}

type fixture struct {
	Version       int
	WebhookSecret string `json:"webhook_secret"`
	Cases         []scenario
	callbacks     []callback
}

func loadFixture(file string) (fixture, error) {
	var f fixture
	raw, err := os.ReadFile(file)
	if err != nil || json.Unmarshal(raw, &f) != nil || f.Version != 1 || f.WebhookSecret == "" || len(f.Cases) != 53 {
		return f, errors.New("invalid contract fixture")
	}
	seen := map[string]bool{}
	for _, item := range f.Cases {
		if seen[item.ID] || item.ID == "" || item.Request.Headers["x-request-id"] != "sdk-"+item.ID {
			return f, errors.New("invalid scenario identifier")
		}
		seen[item.ID] = true
		f.callbacks = append(f.callbacks, item.Callbacks...)
	}
	if len(f.callbacks) != 5 {
		return f, errors.New("unexpected callback count")
	}
	return f, nil
}

func headers(entries map[string]string) http.Header {
	result := make(http.Header)
	for key, value := range entries {
		result.Set(key, value)
	}
	return result
}

// The Go encoder omits trailing zeros on timestamps. Compare instants without
// relaxing field presence, nulls, numeric values or array order.
func normalize(value any) any {
	switch v := value.(type) {
	case string:
		if instant, err := time.Parse(time.RFC3339Nano, v); err == nil {
			return instant.UTC().Format(time.RFC3339Nano)
		}
	case []any:
		for i, element := range v {
			v[i] = normalize(element)
		}
	case map[string]any:
		for k, element := range v {
			v[k] = normalize(element)
		}
	}
	return value
}

func equalJSON(expected, actual []byte) bool {
	var a, b any
	return json.Unmarshal(expected, &a) == nil && json.Unmarshal(actual, &b) == nil && reflect.DeepEqual(normalize(a), normalize(b))
}

func flag(query url.Values, key string) *bool {
	if !query.Has(key) {
		return nil
	}
	return avatcado.Bool(query.Get(key) == "true")
}

type outcome struct {
	status int
	body   any
	limits avatcado.RateLimit
}

func result[D, M any](response *avatcado.Response[D, M], err error) (outcome, error) {
	if err == nil {
		return outcome{response.StatusCode, response, response.RateLimit}, nil
	}
	var failure *avatcado.APIError
	if !errors.As(err, &failure) {
		return outcome{}, err
	}
	meta := map[string]string{"request_id": failure.RequestID}
	if failure.ValidationID != "" {
		meta["validation_id"] = failure.ValidationID
	}
	body := map[string]any{"error": failure.Problem, "meta": meta}
	return outcome{failure.StatusCode, body, failure.RateLimit}, nil
}

func invoke(ctx context.Context, c *avatcado.Client, item scenario) (outcome, error) {
	request := item.Request
	ctx = avatcado.WithRequestID(ctx, request.Headers["x-request-id"])
	target, err := url.ParseRequestURI(request.Path)
	if err != nil {
		return outcome{}, errors.New("invalid endpoint")
	}
	query := target.Query()
	var params struct {
		avatcado.VATOptions
		Number  string   `json:"vat_number"`
		Numbers []string `json:"vat_numbers"`
		URL     string   `json:"url"`
		Enabled *bool    `json:"enabled"`
	}
	if request.Body != nil && json.Unmarshal(request.Body, &params) != nil {
		return outcome{}, errors.New("invalid request fixture")
	}
	switch item.Operation {
	case "validateVatNumber":
		opts := &avatcado.VATOptions{RequesterVATNumber: query.Get("requester_vat_number"), Cache: flag(query, "cache"), Fallback: flag(query, "fallback")}
		return result(c.VAT.Validate(ctx, query.Get("vat_number"), opts))
	case "batchValidateVatNumbers":
		return result(c.VAT.ValidateBatch(ctx, params.Numbers, &params.VATOptions))
	case "asyncValidateVatNumber":
		return result(c.VAT.Submit(ctx, params.Number, &params.VATOptions))
	case "asyncBatchValidateVatNumbers":
		return result(c.VAT.SubmitBatch(ctx, params.Numbers, &params.VATOptions))
	case "validateEoriNumber":
		return result(c.EORI.Validate(ctx, query.Get("eori_number"), &avatcado.EORIOptions{Cache: flag(query, "cache")}))
	case "listVatRates":
		return result(c.Rates.List(ctx))
	case "getVatRateByCountry":
		return result(c.Rates.Get(ctx, path.Base(target.Path)))
	case "getWebhookConfig":
		return result(c.Webhooks.GetConfig(ctx))
	case "putWebhookConfig":
		return result(c.Webhooks.SetConfig(ctx, avatcado.WebhookConfigParams{URL: params.URL, Enabled: params.Enabled}))
	case "deleteWebhookConfig":
		return result(c.Webhooks.DeleteConfig(ctx))
	case "testWebhook":
		return result(c.Webhooks.Test(ctx))
	case "listWebhookDeliveries":
		limit, _ := strconv.Atoi(query.Get("limit"))
		return result(c.Webhooks.ListDeliveries(ctx, &avatcado.DeliveryListOptions{Limit: limit, Cursor: query.Get("cursor"), Status: avatcado.DeliveryStatus(query.Get("status"))}))
	case "getWebhookDelivery":
		return result(c.Webhooks.GetDelivery(ctx, path.Base(target.Path)))
	case "replayWebhookDelivery":
		return result(c.Webhooks.ReplayDelivery(ctx, path.Base(strings.TrimSuffix(target.Path, "/replay"))))
	default:
		return outcome{}, errors.New("unknown operation")
	}
}

func check(ctx context.Context, client *avatcado.Client, item scenario) error {
	actual, err := invoke(ctx, client, item)
	if err != nil {
		return err
	}
	expected := item.Response
	if actual.status != expected.Status {
		return errors.New("HTTP status differs")
	}
	body, err := json.Marshal(actual.body)
	if err != nil || !equalJSON(expected.Body, body) {
		return errors.New("typed fields differ")
	}
	var limits avatcado.RateLimit
	for name, destination := range map[string]**int{"x-ratelimit-limit": &limits.Limit, "x-ratelimit-remaining": &limits.Remaining, "x-burst-limit": &limits.BurstLimit, "x-burst-remaining": &limits.BurstRemaining} {
		if raw, ok := expected.Headers[name]; ok {
			number, err := strconv.Atoi(raw)
			if err != nil {
				return err
			}
			*destination = &number
		}
	}
	if raw, ok := expected.Headers["x-ratelimit-reset"]; ok {
		at, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			return err
		}
		limits.Reset = &at
	}
	if raw, ok := expected.Headers["retry-after"]; ok {
		delay, err := time.ParseDuration(raw + "s")
		if err != nil {
			return err
		}
		limits.RetryAfter = &delay
	}
	if !reflect.DeepEqual(limits, actual.limits) {
		return errors.New("rate headers differ")
	}
	return nil
}

func verify(item callback, secret string) error {
	h := headers(item.Headers)
	issued, err := strconv.ParseInt(h.Get("X-Avatcado-Timestamp"), 10, 64)
	if err != nil {
		return err
	}
	now := time.Unix(issued, 0)
	options := &avatcado.WebhookOptions{Now: now}
	raw := []byte(item.Body)
	event, err := avatcado.VerifyWebhook(raw, h, secret, options)
	if err != nil {
		return err
	}
	body, err := json.Marshal(event)
	if err != nil || !equalJSON(raw, body) {
		return errors.New("signed fields differ")
	}
	_, hasKey := event.EventKey()
	if hasKey == (h.Get("X-Avatcado-Event") == "test") {
		return errors.New("wrong event key")
	}
	if _, err := avatcado.VerifyWebhook(append(raw, ' '), h, secret, options); !errors.Is(err, avatcado.ErrWebhookSignature) {
		return errors.New("accepted tampered callback")
	}
	for _, seconds := range []int64{-301, 301} {
		options.Now = time.Unix(issued+seconds, 0)
		if _, err := avatcado.VerifyWebhook(raw, h, secret, options); !errors.Is(err, avatcado.ErrWebhookTimestamp) {
			return errors.New("accepted expired callback")
		}
	}
	return nil
}
