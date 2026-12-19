// Package avatcado provides a context-aware client for VAT, GST, EORI,
// tax rates and signed webhook delivery. Reuse a client across goroutines.
//
// A completed lookup may report Valid false. Check errors with errors.Is
// and errors.As to distinguish malformed input, outages and rate limits.
// VerifyWebhook authenticates incoming webhooks locally without an API key.
package avatcado
