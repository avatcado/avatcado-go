# Security

Report vulnerabilities privately through [GitHub security advisories](https://github.com/avatcado/avatcado-go/security/advisories/new). Include affected versions, impact and a minimal reproduction with synthetic data. Please avoid public issues for vulnerabilities.

Keep API keys and webhook signing secrets server side. Never include full URLs, request headers, request or response bodies, customer identifiers or delivery evidence in logs. Rotate any credentials that may have been exposed. Custom HTTP transports receive authenticated requests. Use trusted transports that honor cancellation, refuse redirects and perform no additional retries.

Verify webhooks against original request bytes with all header values intact. A timestamp window limits replay age. Deduplicate recent events by signed job key and account in the same durable transaction as the resulting work.

Security fixes target the latest supported release line. Until the first verified release, report issues against the candidate revision.
