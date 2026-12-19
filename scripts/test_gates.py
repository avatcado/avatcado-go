#!/usr/bin/env python3
"""The package check must reject incomplete tests and broken module archives."""

import tempfile
import unittest
from pathlib import Path
from zipfile import BadZipFile, ZipFile

from verify_package import MODULE, ROOT, VERSION, bundle, check_archive, check_report, required


class Gates(unittest.TestCase):
    def evidence(self):
        return [{"Action": "pass", "Package": package, "Test": name}
                for package, name in required()]

    def test_missing_case(self):
        records = self.evidence()
        check_report(records)
        incomplete = [row for row in records if row["Test"] != "TestContract/invalid"]
        with self.assertRaises(RuntimeError):
            check_report(incomplete)

    def test_failed_or_skipped_check(self):
        for action in ("skip", "fail"):
            records = self.evidence()
            records.append({"Action": action, "Package": MODULE, "Test": "TestConcurrentCallsReuseClient"})
            with self.assertRaises(RuntimeError):
                check_report(records)

    def test_review_regressions_are_required(self):
        for name in ("TestErrorCopiesDoNotExposeRequestData", "TestInterruptedResponsesRespectKnownStatus",
                     "TestRedirectLocationCannotTriggerRetry",
                     "TestCancellationDuringResponseCleanup", "TestInvalidProvenanceAndAmbiguousSuccess",
                     "TestBatchMustAccountForAllSubmittedRows", "TestWebhookResponsesValidateReceiverEvidence",
                     "TestConflictingRetryDelaysDoNotRepeatWrites", "TestRegistryMetadataRemainsEndpointSpecific",
                     "TestCancellationDuringResponseRead", "TestFutureFieldsOnRatesRemainOptional"):
            with self.subTest(name=name), self.assertRaises(RuntimeError):
                check_report([row for row in self.evidence() if row["Test"] != name])

    def test_bad_zip(self):
        with tempfile.TemporaryDirectory() as work:
            file = Path(work) / "candidate.zip"
            file.write_bytes(b"damaged")
            with self.assertRaises(BadZipFile):
                check_archive(file)
            with ZipFile(file, "w") as archive:
                archive.writestr(f"{MODULE}@v{VERSION}/go.mod", "module example.com/wrong")
            with self.assertRaises(RuntimeError):
                check_archive(file)

    def test_reproducible_archive_and_extra_entries(self):
        with tempfile.TemporaryDirectory() as work:
            first = bundle(Path(work) / "first")
            second = bundle(Path(work) / "second")
            self.assertEqual(first.read_bytes(), second.read_bytes())
            with ZipFile(first, "a") as archive:
                archive.writestr(f"{MODULE}@v{VERSION}/.env", "synthetic")
            with self.assertRaises(RuntimeError):
                check_archive(first)

    def test_first_request_is_documented_verbatim(self):
        source = (ROOT / "examples/firstrequest/main.go").read_text()
        self.assertIn("```go\n" + source + "```", (ROOT / "README.md").read_text())


if __name__ == "__main__":
    unittest.main()
