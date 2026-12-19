package avatcado

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	// Version is the package's semantic version.
	Version = "0.1.0"
	origin  = "https://api.avatcado.com"
)

// Client is safe to reuse concurrently. Configure it once and inject it into application services.
type Client struct {
	redacted
	VAT      *VATService
	EORI     *EORIService
	Rates    *RatesService
	Webhooks *WebhooksService
}

type config struct {
	key, baseURL                         string
	http                                 *http.Client
	timeout, totalTimeout, maxRetryDelay time.Duration
	retries                              int
	onAttempt                            func(Attempt)
}

// Option configures a new client.
type Option func(*config)

// WithHTTPClient supplies a transport and timeout. The SDK makes a shallow copy,
// disables redirects and cookies, and leaves ownership of the transport with the caller.
func WithHTTPClient(client *http.Client) Option { return func(c *config) { c.http = client } }

// WithBaseURL accepts the API origin or an explicit HTTP loopback gateway.
func WithBaseURL(baseURL string) Option { return func(c *config) { c.baseURL = baseURL } }

// WithTimeout bounds one HTTP exchange, including the response body. Default ten seconds.
func WithTimeout(d time.Duration) Option { return func(c *config) { c.timeout = d } }

// WithTotalTimeout bounds all attempts and waiting. Default thirty seconds.
func WithTotalTimeout(d time.Duration) Option { return func(c *config) { c.totalTimeout = d } }

// WithRetries allows up to ten additional attempts for safe transient failures. Default zero.
func WithRetries(n int) Option { return func(c *config) { c.retries = n } }

// WithMaxRetryDelay suppresses retries requiring a longer delay. Default five seconds.
func WithMaxRetryDelay(d time.Duration) Option { return func(c *config) { c.maxRetryDelay = d } }

// WithOnAttempt observes completed attempts. The callback must be fast and safe for concurrent calls.
func WithOnAttempt(fn func(Attempt)) Option { return func(c *config) { c.onAttempt = fn } }

// Attempt contains a safe path template and timing for one exchange.
// RequestID is exposed for private correlation and should never be used as a metric label.
type Attempt struct {
	redacted
	Method, Path       string
	RequestID          string `json:"-"`
	Number, StatusCode int
	Code               string
	Elapsed            time.Duration
	WillRetry          bool
}

var (
	localOrigin      = regexp.MustCompile(`^http://127[.]0[.]0[.]1:[1-9][0-9]{0,4}$`)
	apiKeyPattern    = regexp.MustCompile(`^[!-~]{1,512}$`)
	requestIDPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)
)

// net/http parses Location before calling CheckRedirect. A malformed value
// would hide the response status and turn a redirect into a retryable network
// error. Keep the original headers intact for the caller's transport.
type noRedirect struct{ http.RoundTripper }

func (t noRedirect) RoundTrip(req *http.Request) (*http.Response, error) {
	res, err := t.RoundTripper.RoundTrip(req)
	if err != nil || res == nil || res.StatusCode < 300 || res.StatusCode >= 400 || res.Header.Get("Location") == "" {
		return res, err
	}
	reply := *res
	reply.Header = res.Header.Clone()
	reply.Header.Del("Location")
	return &reply, nil
}

// NewClient validates the key and options without making an HTTP request.
func NewClient(apiKey string, options ...Option) (*Client, error) {
	cfg := &config{key: apiKey, baseURL: origin, http: http.DefaultClient, timeout: 10 * time.Second, totalTimeout: 30 * time.Second, maxRetryDelay: 5 * time.Second}
	for _, apply := range options {
		if apply == nil {
			return nil, ErrInvalidArgument
		}
		apply(cfg)
	}
	if !apiKeyPattern.MatchString(apiKey) || cfg.http == nil || cfg.timeout <= 0 || cfg.totalTimeout <= 0 || cfg.retries < 0 || cfg.retries > 10 || cfg.maxRetryDelay <= 0 {
		return nil, ErrInvalidArgument
	}
	cfg.baseURL = strings.TrimSuffix(cfg.baseURL, "/")
	if cfg.baseURL != origin {
		if !localOrigin.MatchString(cfg.baseURL) {
			return nil, ErrInvalidArgument
		}
		u, err := url.Parse(cfg.baseURL)
		if err != nil {
			return nil, ErrInvalidArgument
		}
		if port, _ := strconv.Atoi(u.Port()); port < 1 || port > 65535 {
			return nil, ErrInvalidArgument
		}
	}
	clone := *cfg.http
	clone.Jar = nil
	if clone.Transport == nil {
		clone.Transport = http.DefaultTransport
	}
	clone.Transport = noRedirect{clone.Transport}
	clone.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	cfg.http = &clone
	return &Client{VAT: &VATService{cfg: cfg}, EORI: &EORIService{cfg: cfg}, Rates: &RatesService{cfg: cfg}, Webhooks: &WebhooksService{cfg: cfg}}, nil
}

type requestIDKey struct{}

// WithRequestID returns a context with an opaque correlation ID for a logical operation.
func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, requestIDKey{}, id)
}

func requestID(ctx context.Context) (string, error) {
	if id, ok := ctx.Value(requestIDKey{}).(string); ok {
		if !requestIDPattern.MatchString(id) {
			return "", ErrInvalidArgument
		}
		return id, nil
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", ErrNetwork
	}
	return hex.EncodeToString(random[:]), nil
}
