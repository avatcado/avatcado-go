#!/usr/bin/env python3
"""Verify local tests and an independent install from a reproducible Go module ZIP."""

import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import tempfile
from zipfile import ZipFile, ZipInfo

ROOT = Path(__file__).resolve().parents[1]
MODULE = "github.com/avatcado/avatcado-go"
VERSION = "0.1.0"
PREFIX = f"{MODULE}@v{VERSION}/"
MOD = f"module {MODULE}\n\ngo 1.25.0\n"
PACKAGES = {
    "": [
        "TestRequestEncodingAndRedaction", "TestMalformedRepliesNeverBecomeNegativeRegistration",
        "TestOutageAndNetworkFailuresAreTypedAndPrivate", "TestCallerCancellationAndBudgets",
        "TestCancelBackoff", "TestAmbiguousWritesNeverRepeat", "TestConcurrentCallsReuseClient",
        "TestBurstRefusalIsTheOnlyRepeatableWrite", "TestReadRetriesAndUnknownFields",
        "TestReadFailureClosesBody", "TestCallerDeadlineAndPerAttemptTimeout",
        "TestCustomerDataIsAbsentFromLogs", "TestConfigurationAndArgumentValidation",
        "TestPaginationAndReceiverFailure", "TestVerifyWebhookUsesExactBytesAndSignedEventKey",
        "TestAmbiguousWebhookHeaders", "TestSignedMalformedWebhooks", "ExampleVATService_Validate",
        "ExampleVATService_ValidateBatch", "ExampleVerifyWebhook",
        "TestErrorCopiesDoNotExposeRequestData", "TestInterruptedResponsesRespectKnownStatus",
        "TestRedirectLocationCannotTriggerRetry",
        "TestCancellationDuringResponseCleanup", "TestInvalidProvenanceAndAmbiguousSuccess",
        "TestBatchMustAccountForAllSubmittedRows", "TestWebhookResponsesValidateReceiverEvidence",
        "TestConflictingRetryDelaysDoNotRepeatWrites", "TestRegistryMetadataRemainsEndpointSpecific",
        "TestCancellationDuringResponseRead", "TestFutureFieldsOnRatesRemainOptional",
    ],
    "/avatcadotest": ["TestVATScenarios", "TestExactOfflineResponses", "TestMismatchedBodyFails",
                      "TestConcurrentExpectations", "TestSignedCallback"],
    "/examples/checkout": ["TestCheckout", "TestCheckoutWithCancelledRequest", "TestReceiver"],
    "/examples/firstrequest": ["TestFirstRequest"],
    "/tests/gateway": ["TestContract", "TestGatewayOrigin"],
}


def required():
    evidence = {(MODULE + suffix, name) for suffix, tests in PACKAGES.items() for name in tests + [""]}
    contract = json.loads((ROOT / "tests/fixtures/contract-v1.json").read_text())
    cases = contract["cases"]
    if (contract["version"] != 1 or len(cases) != 53 or len({case["id"] for case in cases}) != 53
            or len({case["operation"] for case in cases}) != 14
            or sum(len(case.get("callbacks", [])) for case in cases) != 5):
        raise RuntimeError("Incomplete contract fixtures")
    return evidence | {(MODULE + "/tests/gateway", "TestContract/" + case["id"]) for case in cases}


def check_report(records):
    passed = set()
    for row in records:
        if row["Action"] in {"fail", "skip", "build-fail"}:
            raise RuntimeError("A mandatory check failed or was skipped")
        if row["Action"] == "pass":
            passed.add((row["Package"], row.get("Test", "")))
    if required() - passed:
        raise RuntimeError("Missing tests or contract cases")
    return len([name for _, name in passed if name])


def source_files():
    files = subprocess.check_output(
        ["git", "ls-files", "-z", "--cached", "--others", "--exclude-standard"], cwd=ROOT
    ).decode().strip("\0").split("\0")
    for name in files:
        path = ROOT / name
        if not path.is_file() or path.is_symlink() or not path.resolve().is_relative_to(ROOT):
            raise RuntimeError("Expected regular source files")
        if name not in {"go.mod", ".gitignore", "LICENSE"} and not (
            name.endswith((".go", ".md")) or name.startswith(".github/") and name.endswith((".yml", ".yaml"))
            or name.startswith("scripts/") and name.endswith(".py") or name == "tests/fixtures/contract-v1.json"
        ):
            raise RuntimeError("Unexpected module file")
    mandatory = {"go.mod", "LICENSE", "README.md", "doc.go", "client.go", "services.go", "types.go",
                 "webhook.go", "transport.go", "decode.go", "errors.go", "avatcadotest/mock.go"}
    if not mandatory.issubset(files) or (ROOT / "go.mod").read_text() != MOD:
        raise RuntimeError("Incomplete source tree or unexpected runtime dependencies")
    if not re.search(r'^\s*Version\s*=\s*"' + re.escape(VERSION) + '"$', (ROOT / "client.go").read_text(), re.M):
        raise RuntimeError("Client and archive versions differ")
    return sorted(files)


def check_archive(artifact):
    with ZipFile(artifact) as archive:
        files = source_files()
        if archive.testzip() is not None or archive.namelist() != [PREFIX + file for file in files]:
            raise RuntimeError("Incomplete or unexpected module contents")
        for file in files:
            if archive.read(PREFIX + file) != (ROOT / file).read_bytes():
                raise RuntimeError("The module archive differs from the checked source")


def bundle(output):
    output.mkdir(parents=True, exist_ok=False)
    artifact = output / f"avatcado-go-{VERSION}.zip"
    with ZipFile(artifact, "x") as archive:
        for name in source_files():
            entry = ZipInfo(PREFIX + name)
            entry.create_system = 3
            entry.external_attr = 0o100644 << 16
            archive.writestr(entry, (ROOT / name).read_bytes())
    check_archive(artifact)
    return artifact


def environment():
    env = {k: os.environ[k] for k in ("PATH", "HOME", "TMPDIR", "LANG", "GOROOT", "GOCACHE") if k in os.environ}
    env.update(GOENV="off", GOWORK="off", GOTOOLCHAIN="local", GOTELEMETRY="off",
               GOPROXY="off", GOSUMDB="off", GOFLAGS="", CGO_ENABLED="1")
    return env


def run_tests(cwd, env, target):
    proc = subprocess.run(["go", "test", "-race", "-count=1", "-json", target],
                          cwd=cwd, env=env, stdout=subprocess.PIPE, text=True)
    records = [json.loads(line) for line in proc.stdout.splitlines()]
    if proc.returncode:
        for row in records:
            if row["Action"] == "fail":
                print("Failed", row.get("Package"), row.get("Test", ""))
        raise RuntimeError("Race suite failed. Run go test -race ./... for details")
    count = check_report(records)
    print(f"Passed {count} checks under the race detector in {target}", flush=True)


def consume(artifact, work):
    # File proxy only. No replacements, public registries, preinstalled modules or credentials.
    env = environment()
    proxy = work / "proxy"
    release = proxy / MODULE / "@v"
    release.mkdir(parents=True)
    (release / "list").write_text(f"v{VERSION}\n")
    (release / f"v{VERSION}.info").write_text(json.dumps({"Version": f"v{VERSION}", "Time": "2026-01-15T12:00:00Z"}))
    (release / f"v{VERSION}.mod").write_text(MOD)
    shutil.copyfile(artifact, release / f"v{VERSION}.zip")
    cache = work / "modules"
    env.update(GOPROXY=proxy.as_uri(), GOMODCACHE=str(cache), GOPATH=str(work / "path"))
    project = work / "consumer"
    project.mkdir()
    (project / "go.mod").write_text(f"module example.com/checkout\n\ngo 1.25.0\n\nrequire {MODULE} v{VERSION}\n")

    def go(*args):
        return subprocess.check_output(["go", *args], cwd=project, env=env, text=True)

    try:
        go("mod", "download", MODULE)
        env["GOPROXY"] = "off"
        go("mod", "verify")
        installed = json.loads(go("list", "-m", "-json", MODULE))
        if ("Replace" in installed or installed["Version"] != f"v{VERSION}"
                or Path(installed["Dir"]).resolve() != (cache / PREFIX).resolve()):
            raise RuntimeError("Expected an isolated module installation")
        run_tests(project, env, MODULE + "/...")
        shutil.copytree(ROOT / "examples", project / "examples")
        shutil.copytree(ROOT / "tests/gateway", project / "tests/gateway")
        shutil.copytree(ROOT / "tests/fixtures", project / "tests/fixtures")
        go("test", "-race", "-count=1", "./...")
        go("build", "-trimpath", "-buildvcs=false", "-o", "gateway", "./tests/gateway")
        proc = subprocess.run([str(project / "gateway")], cwd=project, env=env, capture_output=True, timeout=10)
        if proc.returncode != 1 or proc.stderr.strip() != b"Go gateway checks failed":
            raise RuntimeError("The installed gateway accepted a missing target")
        output = go("run", "./examples/checkout")
        if output.splitlines() != ["valid        Verified", "invalid      Unregistered", "malformed    Correct format",
                                   "outage       Retry later", "stale        Review"]:
            raise RuntimeError("Unexpected checkout results")
        go("mod", "verify")
        print("Verified clean consumer", installed["Sum"], flush=True)
    finally:
        # Go marks module cache directories read-only. This cache belongs to the temporary consumer.
        if cache.exists():
            go("clean", "-modcache")


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--out", type=Path, help="New directory for the checked module ZIP")
    args = parser.parse_args()
    env = environment()
    files = [file for file in source_files() if file.endswith(".go")]
    if subprocess.check_output(["gofmt", "-l", *files], cwd=ROOT, env=env):
        raise RuntimeError("Format modified files with gofmt")
    subprocess.run(["go", "vet", "./..."], cwd=ROOT, env=env, check=True)
    run_tests(ROOT, env, "./...")
    with tempfile.TemporaryDirectory(prefix="avatcado-go-consumer-") as directory:
        work = Path(directory)
        artifact = bundle(work / "archive")
        consume(artifact, work)
        check_archive(artifact)
        if args.out:
            args.out.mkdir(parents=True, exist_ok=False)
            shutil.copyfile(artifact, args.out / artifact.name)
        print(artifact.name, hashlib.sha256(artifact.read_bytes()).hexdigest())


if __name__ == "__main__":
    main()
