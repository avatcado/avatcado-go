# Contributing to Avatcado for Go

Use Go 1.25 or newer, Git, Python 3.10 or newer and a C compiler supported by the Go race detector. No Avatcado account, private repository or API credentials are needed.

## Run locally

```sh
go test -race -count=1 ./...
go vet ./...
go run ./examples/checkout
python3 scripts/test_gates.py
python3 scripts/verify_package.py
```

Write a failing test for the change first. Include malformed inputs and error paths. Run `gofmt` on modified Go files, keep exported names documented, and add an executable example for new public behavior. Check the [compatibility policy](README.md#compatibility) before changing an interface.

The [fixture](tests/fixtures/contract-v1.json) contains synthetic requests, replies and signed callbacks. Its 53 cases cover 14 public operations. Change the reviewed contract at its source before synchronizing the fixture. Avoid hand edits to make a failing client pass. Use `avatcadotest` or a dedicated HTTP transport in tests. Never call a live API in the public suite.

## Verify the package

`python3 scripts/verify_package.py --out .build/candidate` creates a new directory containing a deterministic module ZIP after formatting, vet, race and consumer checks. Choose an unused directory for every run. The script installs through a temporary file proxy into an empty module cache and verifies the checksum and package location. It reruns the tests against the installed package and builds a separate application without a module replacement.

The gateway in `tests/gateway` accepts a local `contract.json` and a strict `AVATCADO_BASE_URL` pointing to HTTP at `127.0.0.1` with an explicit port. It uses only a synthetic credential and refuses redirects. The protected verifier supplies the restricted loopback server and binds its results to the intended revision. A local package check alone does not authorize a release.

## Pull requests and releases

Describe the user impact, tests and compatibility implications. Include a changelog entry. Use only synthetic examples and keep identifiers, signatures and keys out of logs, issues and attachments. Report vulnerabilities through the [security policy](SECURITY.md).

CI runs without publishing credentials. Release maintainers must verify the exact candidate digest, reviewed source revision, protected integration results and compatibility against the previous public tag before creating a new version. Never overwrite a module tag. Verify the public module from a fresh consumer after release. If verification fails, stop promotion and follow the Go module retraction process where applicable.
