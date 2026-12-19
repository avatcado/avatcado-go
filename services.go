package avatcado

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// VATService performs direct and queued VAT and GST checks.
type VATService struct {
	redacted
	cfg *config
}

// EORIService validates EU and UK customs registrations.
type EORIService struct {
	redacted
	cfg *config
}

// RatesService reads national tax rates.
type RatesService struct {
	redacted
	cfg *config
}

// WebhooksService manages the receiver and its delivery history.
type WebhooksService struct {
	redacted
	cfg *config
}

type operation struct {
	method, template, path string
	body                   []byte
	expected               int
	batchSize              int
}

func endpoint(method, path string) operation {
	return operation{method: method, template: path, path: path, expected: 200}
}

func (op *operation) query(name, value string) {
	delimiter := "?"
	if strings.Contains(op.path, "?") {
		delimiter = "&"
	}
	op.path += delimiter + name + "=" + url.QueryEscape(value)
}
func (op *operation) flag(name string, value *bool) {
	if value != nil {
		op.query(name, strconv.FormatBool(*value))
	}
}

func (op *operation) json(value any) error {
	body, err := json.Marshal(value)
	if err != nil {
		return ErrInvalidArgument
	}
	op.body = body
	return nil
}

// Validate checks a VAT or GST number. A supplied requester normally disables both cache and fallback.
func (s *VATService) Validate(ctx context.Context, number string, options *VATOptions) (*Response[VATResult, VATMeta], error) {
	if strings.TrimSpace(number) == "" {
		return nil, ErrInvalidArgument
	}
	op := endpoint(http.MethodGet, "/v1/validate")
	op.query("vat_number", number)
	if options != nil {
		if options.RequesterVATNumber != "" {
			op.query("requester_vat_number", options.RequesterVATNumber)
		}
		op.flag("cache", options.Cache)
		op.flag("fallback", options.Fallback)
	}
	return call[VATResult, VATMeta](ctx, s.cfg, op)
}

func batch(numbers []string, options *VATOptions, queued bool) (operation, error) {
	max := 50
	op := endpoint(http.MethodPost, "/v1/validate/batch")
	if queued {
		max = 1000
		op = endpoint(http.MethodPost, "/v1/validate/async/batch")
		op.expected = 202
	}
	if len(numbers) == 0 || len(numbers) > max {
		return op, ErrInvalidArgument
	}
	for _, number := range numbers {
		if strings.TrimSpace(number) == "" {
			return op, ErrInvalidArgument
		}
	}
	op.batchSize = len(numbers)
	payload := struct {
		Numbers []string `json:"vat_numbers"`
		*VATOptions
	}{numbers, options}
	err := op.json(payload)
	return op, err
}

// ValidateBatch checks up to 50 entries. Results preserve input order, duplicates and per-item failures.
func (s *VATService) ValidateBatch(ctx context.Context, numbers []string, options *VATOptions) (*Response[BatchResult, BatchMeta], error) {
	op, err := batch(numbers, options, false)
	if err != nil {
		return nil, err
	}
	return call[BatchResult, BatchMeta](ctx, s.cfg, op)
}

// Submit queues one validation for a paid live account with an enabled HTTPS receiver.
func (s *VATService) Submit(ctx context.Context, number string, options *VATOptions) (*Response[Submission, RequestInfo], error) {
	if strings.TrimSpace(number) == "" {
		return nil, ErrInvalidArgument
	}
	op := endpoint(http.MethodPost, "/v1/validate/async")
	op.expected = 202
	if err := op.json(struct {
		Number string `json:"vat_number"`
		*VATOptions
	}{number, options}); err != nil {
		return nil, err
	}
	return call[Submission, RequestInfo](ctx, s.cfg, op)
}

// SubmitBatch queues up to 200 Pro or 1000 Business entries. Check Rejected before waiting for a callback.
func (s *VATService) SubmitBatch(ctx context.Context, numbers []string, options *VATOptions) (*Response[BatchSubmission, RequestInfo], error) {
	op, err := batch(numbers, options, true)
	if err != nil {
		return nil, err
	}
	return call[BatchSubmission, RequestInfo](ctx, s.cfg, op)
}

// Validate checks one customs registration. Use Cache set to Bool(false) to force a fresh lookup.
func (s *EORIService) Validate(ctx context.Context, number string, options *EORIOptions) (*Response[EORIResult, EORIMeta], error) {
	if strings.TrimSpace(number) == "" {
		return nil, ErrInvalidArgument
	}
	op := endpoint(http.MethodGet, "/v1/eori/validate")
	op.query("eori_number", number)
	if options != nil {
		op.flag("cache", options.Cache)
	}
	return call[EORIResult, EORIMeta](ctx, s.cfg, op)
}

// List returns rates for all supported countries.
func (s *RatesService) List(ctx context.Context) (*Response[[]VATRate, RatesMeta], error) {
	return call[[]VATRate, RatesMeta](ctx, s.cfg, endpoint(http.MethodGet, "/v1/rates"))
}

var countryPattern = regexp.MustCompile(`^[A-Za-z]{2}$`)
var uuidPattern = regexp.MustCompile(`(?i)^[a-f0-9]{8}(-[a-f0-9]{4}){3}-[a-f0-9]{12}$`)

// Get reads the current rates for one two-letter country code.
func (s *RatesService) Get(ctx context.Context, country string) (*Response[VATRate, RatesMeta], error) {
	if !countryPattern.MatchString(country) {
		return nil, ErrInvalidArgument
	}
	op := endpoint(http.MethodGet, "/v1/rates/{country_code}")
	op.path = "/v1/rates/" + strings.ToUpper(country)
	return call[VATRate, RatesMeta](ctx, s.cfg, op)
}

const configPath = "/v1/webhooks/config"
const deliveriesPath = "/v1/webhooks/deliveries"

// GetConfig retrieves the webhook URL and signing secret. Never log the returned credentials.
func (s *WebhooksService) GetConfig(ctx context.Context) (*Response[WebhookConfig, RequestInfo], error) {
	return call[WebhookConfig, RequestInfo](ctx, s.cfg, endpoint(http.MethodGet, configPath))
}

func validReceiver(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.Fragment == "" && !strings.ContainsAny(raw, " \t\r\n")
}

// SetConfig creates or updates an HTTPS receiver. Omitting Enabled turns delivery on.
func (s *WebhooksService) SetConfig(ctx context.Context, params WebhookConfigParams) (*Response[WebhookConfig, RequestInfo], error) {
	if !validReceiver(params.URL) {
		return nil, ErrInvalidArgument
	}
	op := endpoint(http.MethodPut, configPath)
	if err := op.json(params); err != nil {
		return nil, err
	}
	return call[WebhookConfig, RequestInfo](ctx, s.cfg, op)
}

// DeleteConfig removes the configured receiver.
func (s *WebhooksService) DeleteConfig(ctx context.Context) (*Response[Deletion, RequestInfo], error) {
	return call[Deletion, RequestInfo](ctx, s.cfg, endpoint(http.MethodDelete, configPath))
}

// Test sends a test event. Inspect Data.Success for the receiver's outcome.
func (s *WebhooksService) Test(ctx context.Context) (*Response[DeliveryOutcome, RequestInfo], error) {
	return call[DeliveryOutcome, RequestInfo](ctx, s.cfg, endpoint(http.MethodPost, "/v1/webhooks/test"))
}

// ListDeliveries returns a page of recorded deliveries. Use NextCursor to continue.
func (s *WebhooksService) ListDeliveries(ctx context.Context, options *DeliveryListOptions) (*Response[DeliveryPage, RequestInfo], error) {
	op := endpoint(http.MethodGet, deliveriesPath)
	if options != nil {
		if options.Limit < 0 || options.Limit > 50 {
			return nil, ErrInvalidArgument
		}
		if options.Limit > 0 {
			op.query("limit", strconv.Itoa(options.Limit))
		}
		if options.Cursor != "" {
			if !uuidPattern.MatchString(options.Cursor) {
				return nil, ErrInvalidArgument
			}
			op.query("cursor", options.Cursor)
		}
		if options.Status != "" {
			if options.Status != DeliverySuccess && options.Status != DeliveryFailed {
				return nil, ErrInvalidArgument
			}
			op.query("status", string(options.Status))
		}
	}
	return call[DeliveryPage, RequestInfo](ctx, s.cfg, op)
}

// GetDelivery retrieves a delivery's sensitive request payload, headers and receiver response.
func (s *WebhooksService) GetDelivery(ctx context.Context, id string) (*Response[DeliveryDetail, RequestInfo], error) {
	if !uuidPattern.MatchString(id) {
		return nil, ErrInvalidArgument
	}
	op := endpoint(http.MethodGet, deliveriesPath+"/{id}")
	op.path = deliveriesPath + "/" + id
	return call[DeliveryDetail, RequestInfo](ctx, s.cfg, op)
}

// ReplayDelivery sends a recorded payload to the current receiver. Inspect Data.Success for the outcome.
func (s *WebhooksService) ReplayDelivery(ctx context.Context, id string) (*Response[DeliveryOutcome, RequestInfo], error) {
	if !uuidPattern.MatchString(id) {
		return nil, ErrInvalidArgument
	}
	op := endpoint(http.MethodPost, deliveriesPath+"/{id}/replay")
	op.path = deliveriesPath + "/" + id + "/replay"
	return call[DeliveryOutcome, RequestInfo](ctx, s.cfg, op)
}
