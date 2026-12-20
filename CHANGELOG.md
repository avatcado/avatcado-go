# Changelog

## Unreleased

## 0.1.1

- Preserved redirect status and retry headers when a server returns a malformed Location, preventing an unintended second GET.

## 0.1.0

- Added all 14 validation, rates, queue and webhook operations with typed Go responses and structured errors.
- Added context cancellation, configurable HTTP transport, per-attempt and total timeouts, safe retries and request tracing.
- Added local webhook verification, per-client offline fixtures and runnable checkout and receiver examples.
- Added race detection and clean consumer checks for a reproducible Go module archive.
- Prevented retries after interrupted terminal replies or ambiguous delay headers and kept cancellation effective during response cleanup.
- Added strict batch counts, source checks, webhook evidence validation and redaction for copied error values.
