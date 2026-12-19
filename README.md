# Avatcado for Go

<img src="https://www.avatcado.com/logo-512.png" width="64" height="64" alt="" />

[![CI](https://github.com/avatcado/avatcado-go/actions/workflows/ci.yml/badge.svg)](https://github.com/avatcado/avatcado-go/actions/workflows/ci.yml)
[![Go 1.25+](https://img.shields.io/badge/Go-1.25%2B-007d9c)](https://go.dev/)
[![License](https://img.shields.io/badge/license-MIT-green)](LICENSE)

Check VAT, GST and EORI registrations, look up tax rates and process signed callbacks from Go. The client uses the standard library, accepts a context on every operation and is safe to share across goroutines.

**Try it offline** with Go 1.25 or newer. From a source checkout, run the [checkout example](examples/checkout) without an account or credentials.

```sh
go run ./examples/checkout
go run ./examples/checkout invalid outage
```

| Scenario | Application decision |
| --- | --- |
| Valid registration | Verified |
| Completed negative answer | Unregistered |
| Malformed VAT number | Correct format |
| Registry outage | Retry later |
| Stale cache | Review |

The example demonstrates one store's review policy. Your application decides which sources and freshness levels it accepts.

## Install

The first release is a candidate. Until the public tag is verified, use a checkout and `python3 scripts/verify_package.py` to test a clean local installation. Once `v0.1.0` is available, add the module from your application directory.

```sh
go get github.com/avatcado/avatcado-go@v0.1.0
```

## Make your first test request

[Create a test key](https://www.avatcado.com/sign-up) and set `AVATCADO_TEST_KEY` on your server. Save this [tested example](examples/firstrequest/main.go) as `main.go` and run `go run .`. A test key returns synthetic data. Expect `true test`.

```go
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	avatcado "github.com/avatcado/avatcado-go"
)

func run(key string, transport *http.Client, out io.Writer) error {
	if !strings.HasPrefix(key, "avat_test_") || key == "avat_test_" {
		return errors.New("set AVATCADO_TEST_KEY to a test key")
	}
	client, err := avatcado.NewClient(key, avatcado.WithHTTPClient(transport))
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result, err := client.VAT.Validate(ctx, "DE111111111", nil)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, result.Data.Valid, result.Meta.Mode)
	return err
}

func main() {
	if err := run(os.Getenv("AVATCADO_TEST_KEY"), http.DefaultClient, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
```

Use one long-lived client in your application. Inject its API key from your server's secret manager. The library never reads environment variables. Keep live credentials and customer records separate from test data.

## Pick an operation

Every method accepts a `context.Context` first. Pass `nil` for optional settings. A successful response exposes `Data`, `Meta`, `StatusCode` and `RateLimit`. Use `go doc` for each service, such as `go doc github.com/avatcado/avatcado-go.VATService`.

| Method on the client | Result and handling |
| --- | --- |
| `VAT.Validate(ctx, number, options)` | VAT or GST check. Inspect `Data.Valid` after checking the error. |
| `VAT.ValidateBatch(ctx, numbers, options)` | Up to 50 entries. Results preserve order and duplicates. |
| `VAT.Submit(ctx, number, options)` | Queued job. Store `Data.RequestID` for the callback. |
| `VAT.SubmitBatch(ctx, numbers, options)` | Up to 200 on Pro or 1,000 on Business. Inspect `Data.Rejected` immediately. |
| `EORI.Validate(ctx, number, options)` | EU or UK customs check. Force a fresh lookup with `&avatcado.EORIOptions{Cache: avatcado.Bool(false)}`. |
| `Rates.List(ctx)` | A slice of countries with standard and additional rates in percentage points. |
| `Rates.Get(ctx, "NL")` | Rates for a single two-letter country code. |
| `Webhooks.GetConfig(ctx)` | Sensitive receiver settings including its signing secret. |
| `Webhooks.SetConfig(ctx, params)` | Configure an HTTPS URL with `WebhookConfigParams`. Omitting `Enabled` turns delivery on. |
| `Webhooks.DeleteConfig(ctx)` | Remove the receiver. |
| `Webhooks.Test(ctx)` | Send a test event. Check `Data.Success` for the receiver's outcome. |
| `Webhooks.ListDeliveries(ctx, options)` | Filter by `DeliverySuccess` or `DeliveryFailed`. Set a limit up to 50 and continue with `Data.NextCursor()`. |
| `Webhooks.GetDelivery(ctx, id)` | Sensitive payload, headers and receiver response for an attempt. |
| `Webhooks.ReplayDelivery(ctx, id)` | Send a recorded payload to the current receiver. Inspect `Data.Success`. |

### Interpret the answer

For VAT and GST, `VATOptions` accepts `RequesterVATNumber`, `Cache` and `Fallback`. A nil flag keeps the API default. Supplying a requester normally disables both cache and fallback. Set `avatcado.Bool(true)` or `avatcado.Bool(false)` to override either choice explicitly.

Check `Meta.Source`, `Meta.SourceStatus`, `Meta.Cached` and `Meta.Stale` before relying on a result. `SourceFallback` can indicate a national register answer. A fresh VIES consultation needs a live VIES answer with no cache or stale flag. The API may omit `Data.Company` or `Data.ConsultationNumber`, including for a valid registration. Check each pointer before dereferencing.

The client rejects contradictory source and cache metadata. A live answer cannot be marked stale. Cached answers carry `CachedAt`. EORI uses its own source statuses. An unfamiliar registry name is preserved, while an unrecognized status requires an SDK update. Check `Meta.Mode` before applying a result outside testing.

A synchronous batch item has either `Data` or `Error`. Completed negative answers count toward `Summary.Succeeded`. Handle each item separately, as in the [mixed batch example](example_test.go).

Queued checks require a paid live account with an enabled HTTPS receiver. A test key can only exercise the rejection path for these endpoints. `Meta.RequestID` identifies the HTTP exchange. `Data.RequestID` or `Data.BatchID` identifies the signed job. A fully rejected batch has a nil batch ID and sends no event. If a batch reply accounts for fewer or more rows than you submitted, the client returns `ErrInvalidResponse`. Reconcile a queued submission before retrying.

### Handle errors

| Check | Suggested action |
| --- | --- |
| `err == nil` and `!response.Data.Valid` | Handle a completed negative answer. |
| `errors.Is(err, avatcado.ErrInvalidRequest)` | Inspect `APIError.Code`. For `invalid_vat_format`, request corrected input. |
| `errors.Is(err, avatcado.ErrUnavailable)` | Defer the decision or retry a safe lookup. |
| `errors.Is(err, avatcado.ErrRateLimited)` | Distinguish a short burst refusal from a monthly quota. |
| `errors.Is(err, context.Canceled)` or `context.DeadlineExceeded` | The caller cancelled or a time budget elapsed. |
| `ErrNetwork` or `ErrInvalidResponse` | Keep the outcome unresolved and investigate. |

Use `errors.As(err, &problem)` with `var problem *avatcado.APIError` to inspect HTTP status, error code, request ID, optional validation ID, plan limits and retry information. `*avatcado.RequestError` carries local transport, cancellation and decoding failures. Both expose `RateLimit` with optional quota, burst and reset headers. Treat problem messages and IDs as private.

### Configure reliability

| Option | Default and behavior |
| --- | --- |
| `WithHTTPClient` | Copies `http.DefaultClient` or your client, disables cookies and redirects, and reuses the supplied transport. You own the transport. |
| `WithTimeout` | Ten seconds per HTTP exchange, including the response body. |
| `WithTotalTimeout` | Thirty seconds across attempts and waiting. A shorter context deadline wins. |
| `WithRetries` | Zero extra attempts by default. Choose up to ten. |
| `WithMaxRetryDelay` | Five seconds. Longer waits or waits beyond the remaining budget suppress a retry. |
| `WithOnAttempt` | A concurrent, synchronous observer of method, path template, status, elapsed time and retry decision. |
| `WithBaseURL` | Defaults to `https://api.avatcado.com`. The only other accepted target is explicit HTTP loopback at `127.0.0.1` with a port. Use synthetic data there. |

Use `avatcado.WithRequestID(ctx, "checkout-42")` for private correlation. By default, the SDK generates an opaque ID and keeps it across attempts. Keep customer identifiers out of that value and all metric labels.

Safe reads can repeat after network failures, per-attempt timeouts and HTTP 502, 503 or 504. The client respects `Retry-After` and otherwise uses exponential backoff with jitter. An interrupted response body does not make an authentication, permission or quota refusal retryable. Conflicting or malformed delay headers suppress retries. Only a structured HTTP 429 `burst_limit_exceeded` refusal allows a write to repeat. A lost response to an async submission, test or replay may mean the server already acted. Reconcile such failures before sending again.

Custom transports see authenticated requests. They must honor context cancellation and avoid redirects, logging and independent retries. Formatting the SDK's records redacts sensitive fields. Error summaries and JSON-encoded errors omit request data. Explicit JSON serialization of successful responses includes all returned data, including signing secrets, delivery headers and private URLs. Select individual safe fields for diagnostics.

## Verify signed callbacks

Use `avatcado.VerifyWebhook(raw, r.Header, secret, nil)` on the original HTTP body bytes. The SDK checks the timestamp and HMAC-SHA256 signature before parsing JSON. Preserve all header values so duplicate or conflicting signatures can be rejected. The default window is five minutes in either direction. `WebhookOptions` can narrow the tolerance or inject a test time.

A type switch distinguishes `*TestEvent`, `*ValidationCompletedEvent`, `*ValidationFailedEvent` and `*BatchCompletedEvent`. Call `event.EventKey()` to identify a signed job. Test events have no business key. Delivery IDs are unsigned and can change on replay.

The [HTTP receiver](examples/checkout/receiver.go) stores one verified event per signed job in memory. In production, persist the event and unique account-scoped key in a durable transaction before acknowledging. The [receiver test](examples/checkout/main_test.go) checks tampering and concurrent duplicates.

## Test your application offline

Import `github.com/avatcado/avatcado-go/avatcadotest`. Queue `Valid`, `Invalid`, `Malformed`, `Unavailable` or `Stale` using `avatcadotest.New().VAT(number, outcome)`. Call `mock.Client()` to get an isolated client. Use `mock.Respond` to specify exact method, path, JSON body and response headers for any endpoint. A zero status simulates a network failure. Always call `mock.Verify()` to catch unexpected and missed requests.

Run `go test -race -v -run '^Example' .` to execute the [lookup, batch and signed webhook examples](example_test.go). No API key, network service or global mock is required.

## Compatibility

Go 1.25 and newer are supported. The first release has no earlier registry baseline. Patch releases preserve public signatures. Additive features use minor releases. Breaking changes require migration notes and a minor release before 1.0 or a major release after 1.0. Deprecations include a replacement and remain available through at least one later minor release before removal at a breaking boundary.

Maintained by Remco de Jongh. See the [MIT license](LICENSE), [changelog](CHANGELOG.md), [contribution guide](CONTRIBUTING.md) and [security policy](SECURITY.md).
