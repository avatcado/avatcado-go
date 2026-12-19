package avatcado

import (
	"encoding/json"
	"log/slog"
	"time"
)

// Bool makes an explicit flag distinct from an omitted option.
func Bool(value bool) *bool { return &value }

// Avoid writing customer data or secrets through standard logging paths.
type redacted struct{}

func (redacted) String() string       { return "[redacted]" }
func (redacted) GoString() string     { return "[redacted]" }
func (redacted) LogValue() slog.Value { return slog.StringValue("[redacted]") }

// Response contains endpoint-specific data and metadata alongside HTTP status and rate headers.
type Response[D, M any] struct {
	redacted
	Data       D         `json:"data"`
	Meta       M         `json:"meta"`
	StatusCode int       `json:"-"`
	RateLimit  RateLimit `json:"-"`
}

// RateLimit contains the parsed response headers. A missing or malformed value is nil.
type RateLimit struct {
	Limit          *int
	Remaining      *int
	Reset          *time.Time
	BurstLimit     *int
	BurstRemaining *int
	RetryAfter     *time.Duration
}

// SourceStatus describes where a completed answer came from.
type SourceStatus string

const (
	SourceLive        SourceStatus = "live"
	SourceCached      SourceStatus = "cached"
	SourceUnavailable SourceStatus = "unavailable"
	SourceDegraded    SourceStatus = "degraded"
	SourceFallback    SourceStatus = "fallback"
)

// SubmissionStatus describes the state at acceptance.
type SubmissionStatus string

const (
	SubmissionPending   SubmissionStatus = "pending"
	SubmissionCompleted SubmissionStatus = "completed"
)

// DeliveryStatus filters a page of recorded deliveries.
type DeliveryStatus string

const (
	DeliverySuccess DeliveryStatus = "success"
	DeliveryFailed  DeliveryStatus = "failed"
)

// VATOptions contains optional VAT and GST settings. Nil flags inherit requester-sensitive API defaults.
type VATOptions struct {
	redacted
	RequesterVATNumber string `json:"requester_vat_number,omitempty"`
	Cache              *bool  `json:"cache,omitempty"`
	Fallback           *bool  `json:"fallback,omitempty"`
}

// EORIOptions contains optional EORI cache control. A nil flag inherits the server default.
type EORIOptions struct {
	redacted
	Cache *bool `json:"cache,omitempty"`
}

// WebhookConfigParams contains input for creating or updating an HTTPS receiver. Omitting Enabled turns delivery on.
type WebhookConfigParams struct {
	redacted
	URL     string `json:"url"`
	Enabled *bool  `json:"enabled,omitempty"`
}

// DeliveryListOptions contains optional delivery history filters. A zero limit selects the default page size.
type DeliveryListOptions struct {
	redacted
	Limit  int            `json:"limit,omitempty"`
	Cursor string         `json:"cursor,omitempty"`
	Status DeliveryStatus `json:"status,omitempty"`
}

// Company contains registry company details. An address can be unavailable.
type Company struct {
	redacted
	Name    string  `json:"name"`
	Address *string `json:"address"`
}

// VATResult contains completed VAT or GST check. Company and consultation number can be absent even for a valid answer.
type VATResult struct {
	redacted
	Valid              bool      `json:"valid"`
	VATNumber          string    `json:"vat_number"`
	CountryCode        string    `json:"country_code"`
	Company            *Company  `json:"company"`
	RequestedAt        time.Time `json:"requested_at"`
	ConsultationNumber *string   `json:"consultation_number,omitempty"`
}

// EORIResult contains completed customs registration check.
type EORIResult struct {
	redacted
	Valid       bool      `json:"valid"`
	EORINumber  string    `json:"eori_number"`
	CountryCode string    `json:"country_code"`
	Company     *Company  `json:"company"`
	RequestedAt time.Time `json:"requested_at"`
}

// RequestInfo contains metadata for submissions and webhook management requests.
type RequestInfo struct {
	redacted
	RequestID string `json:"request_id"`
}

// RatesMeta contains metadata for tax rate queries. Only list responses supply the count.
type RatesMeta struct {
	redacted
	RequestID string `json:"request_id"`
	Count     *int   `json:"count,omitempty"`
}

// BatchMeta contains metadata for a direct batch request. Each entry has its own registry provenance.
type BatchMeta struct {
	redacted
	RequestID         string `json:"request_id"`
	RequestDurationMS *int   `json:"request_duration_ms,omitempty"`
	Mode              string `json:"mode,omitempty"`
}

// ItemMeta contains per-item metadata. Historical callbacks can omit provenance. Older errors repeat the VAT number.
type ItemMeta struct {
	redacted
	VATNumber    string       `json:"vat_number,omitempty"`
	Source       string       `json:"source,omitempty"`
	SourceStatus SourceStatus `json:"source_status,omitempty"`
	Cached       *bool        `json:"cached,omitempty"`
	Stale        *bool        `json:"stale,omitempty"`
	CachedAt     *time.Time   `json:"cached_at,omitempty"`
}

// WebhookMeta contains signed validation job metadata. Failures supply only a job request ID.
type WebhookMeta struct {
	redacted
	RequestID    string       `json:"request_id"`
	Source       string       `json:"source,omitempty"`
	SourceStatus SourceStatus `json:"source_status,omitempty"`
	Cached       *bool        `json:"cached,omitempty"`
	Stale        *bool        `json:"stale,omitempty"`
	CachedAt     *time.Time   `json:"cached_at,omitempty"`
}

// BatchItem contains one completed check or one error. A negative validity flag is still a completed check.
type BatchItem struct {
	redacted
	Data  *VATResult       `json:"data,omitempty"`
	Error *ValidationError `json:"error,omitempty"`
	Meta  ItemMeta         `json:"meta"`
}

// BatchSummary contains counts for direct or completed batches. Succeeded includes completed negative checks.
type BatchSummary struct {
	redacted
	Total     int `json:"total"`
	Succeeded int `json:"succeeded"`
	Failed    int `json:"failed"`
}

// BatchResult contains ordered results, including duplicates and per-number errors.
type BatchResult struct {
	redacted
	Results []BatchItem  `json:"results"`
	Summary BatchSummary `json:"summary"`
}

// ValidationError contains per-item failure. Treat the message and number as sensitive.
type ValidationError struct {
	redacted
	Code      string `json:"code"`
	Message   string `json:"message"`
	VATNumber string `json:"vat_number,omitempty"`
}

// Submission contains acceptance of an asynchronous job. Its request ID matches the signed callback.
type Submission struct {
	redacted
	RequestID string           `json:"request_id"`
	Status    SubmissionStatus `json:"status"`
	VATNumber string           `json:"vat_number"`
}

// Rejection contains one entry rejected before dispatch.
type Rejection struct {
	redacted
	VATNumber string          `json:"vat_number"`
	Error     ValidationError `json:"error"`
}

// BatchSubmission contains acknowledgment of an asynchronous batch. A fully rejected batch has a nil batch ID.
type BatchSubmission struct {
	redacted
	BatchID  *string          `json:"batch_id"`
	Status   SubmissionStatus `json:"status"`
	Total    int              `json:"total"`
	Accepted int              `json:"accepted"`
	Rejected []Rejection      `json:"rejected"`
}

// VATRate contains tax rates in percentage points.
type VATRate struct {
	redacted
	CountryCode  string      `json:"country_code"`
	CountryName  string      `json:"country_name"`
	Currency     string      `json:"currency"`
	StandardRate float64     `json:"standard_rate"`
	OtherRates   []OtherRate `json:"other_rates"`
	UpdatedAt    time.Time   `json:"updated_at"`
}

// OtherRate contains additional tax percentage and service-provided classification.
type OtherRate struct {
	redacted
	Rate float64 `json:"rate"`
	Type string  `json:"type"`
}

// WebhookConfig contains HTTPS receiver configuration. The signing secret must remain server side.
type WebhookConfig struct {
	redacted
	URL           string    `json:"url"`
	SigningSecret string    `json:"signing_secret"`
	Enabled       bool      `json:"enabled"`
	CreatedAt     time.Time `json:"created_at"`
}

// Deletion contains confirmation that webhook configuration was removed.
type Deletion struct {
	redacted
	Deleted bool `json:"deleted"`
}

// DeliveryOutcome contains receiver outcome. HTTP success from the API can accompany a failed delivery.
type DeliveryOutcome struct {
	redacted
	Success    bool `json:"success"`
	StatusCode *int `json:"status_code"`
	DurationMS *int `json:"duration_ms"`
}

// Delivery contains one recorded receiver attempt.
type Delivery struct {
	redacted
	ID             string    `json:"id"`
	EventType      string    `json:"event_type"`
	URL            string    `json:"url"`
	Success        bool      `json:"success"`
	ResponseStatus *int      `json:"response_status"`
	DurationMS     *int      `json:"duration_ms"`
	AttemptNumber  int       `json:"attempt_number"`
	CreatedAt      time.Time `json:"created_at"`
}

// DeliveryPage contains a page of recorded deliveries.
type DeliveryPage struct {
	redacted
	Deliveries []Delivery `json:"deliveries"`
	HasMore    bool       `json:"has_more"`
}

// DeliveryDetail contains full evidence for one attempt. Treat payload, headers and receiver text as sensitive.
type DeliveryDetail struct {
	Delivery
	RequestPayload json.RawMessage   `json:"request_payload"`
	RequestHeaders map[string]string `json:"request_headers"`
	ResponseBody   *string           `json:"response_body"`
}

// TestMessage contains synthetic receiver test data.
type TestMessage struct {
	redacted
	Message string `json:"message"`
}

// FailedValidation contains the submitted number and optional requester for a failed job.
type FailedValidation struct {
	redacted
	VATNumber          string `json:"vat_number"`
	RequesterVATNumber string `json:"requester_vat_number,omitempty"`
}

// BatchCompletion contains all accepted entries of an asynchronous batch, excluding inline rejections.
type BatchCompletion struct {
	redacted
	BatchID string       `json:"batch_id"`
	Results []BatchItem  `json:"results"`
	Summary BatchSummary `json:"summary"`
}

// TestEvent contains a signed receiver test with no validation job.
type TestEvent struct {
	redacted
	Event     string      `json:"event"`
	Data      TestMessage `json:"data"`
	CreatedAt time.Time   `json:"created_at"`
}

// ValidationCompletedEvent contains a signed completed validation. Check Data.Valid for the registry answer.
type ValidationCompletedEvent struct {
	redacted
	Event     string      `json:"event"`
	Data      VATResult   `json:"data"`
	Meta      WebhookMeta `json:"meta"`
	CreatedAt time.Time   `json:"created_at"`
}

// ValidationFailedEvent contains a signed failure to obtain an answer.
type ValidationFailedEvent struct {
	redacted
	Event     string           `json:"event"`
	Data      FailedValidation `json:"data"`
	Error     ValidationError  `json:"error"`
	Meta      WebhookMeta      `json:"meta"`
	CreatedAt time.Time        `json:"created_at"`
}

// BatchCompletedEvent contains signed results of an accepted batch.
type BatchCompletedEvent struct {
	redacted
	Event     string          `json:"event"`
	Data      BatchCompletion `json:"data"`
	CreatedAt time.Time       `json:"created_at"`
}

// FieldError contains a field that failed API validation. Its message may repeat input.
type FieldError struct {
	redacted
	Field   string `json:"field"`
	Message string `json:"message"`
}

// VATMeta contains registry provenance for one VAT request. Mode is test for synthetic answers.
type VATMeta struct {
	redacted
	RequestID         string       `json:"request_id"`
	RequestDurationMS *int         `json:"request_duration_ms,omitempty"`
	Mode              string       `json:"mode,omitempty"`
	Source            string       `json:"source"`
	SourceStatus      SourceStatus `json:"source_status"`
	Cached            bool         `json:"cached"`
	Stale             bool         `json:"stale"`
	CachedAt          *time.Time   `json:"cached_at,omitempty"`
}

// EORIMeta contains registry provenance for one EORI request. Mode is test for synthetic answers.
type EORIMeta struct {
	redacted
	RequestID         string       `json:"request_id"`
	RequestDurationMS *int         `json:"request_duration_ms,omitempty"`
	Mode              string       `json:"mode,omitempty"`
	Source            string       `json:"source"`
	SourceStatus      SourceStatus `json:"source_status"`
	Cached            bool         `json:"cached"`
	Stale             bool         `json:"stale"`
	CachedAt          *time.Time   `json:"cached_at,omitempty"`
}

// NextCursor returns the last delivery ID when another page is available.
func (p DeliveryPage) NextCursor() (string, bool) {
	if !p.HasMore || len(p.Deliveries) == 0 {
		return "", false
	}
	return p.Deliveries[len(p.Deliveries)-1].ID, true
}
