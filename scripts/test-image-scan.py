import datetime
import json
import os
import subprocess
import sys
import unittest
from pathlib import Path


class ImageScan(unittest.TestCase):
    def setUp(self):
        self.finding = dict(VulnerabilityID="CVE-2099-1234", PkgName="example",
                            InstalledVersion="1", FixedVersion="2", Severity="HIGH")
        self.results = [dict(Type="debian"), dict(Type="gobinary", Target="moneyrows",
                                                Vulnerabilities=[self.finding])]

    def scan(self, exception=None, mode="release"):
        report = dict(SchemaVersion=2, ArtifactType="container_image", Results=self.results)
        return subprocess.run(
            [sys.executable, Path(__file__).with_name("image-scan.py"), mode],
            input=json.dumps(report), capture_output=True, text=True,
            env=dict(os.environ, TRIVY_EXCEPTIONS=json.dumps([exception] if exception else [])),
        )

    def test_incomplete_scan_cannot_pass_as_clean(self):
        self.results.pop()
        result = self.scan(mode="review")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("incomplete", result.stderr)

    def test_pr_reports_release_blockers(self):
        result = self.scan(mode="review")
        self.assertEqual(result.returncode, 0)
        self.assertIn("blocked HIGH", result.stdout)

    def test_only_fixable_high_or_critical_blocks(self):
        for severity, fixed, blocked in [
            ("HIGH", "2", True), ("CRITICAL", "2", True),
            ("CRITICAL", "", False), ("MEDIUM", "2", False),
        ]:
            self.finding.update(Severity=severity, FixedVersion=fixed)
            result = self.scan()
            self.assertIn("CVE-2099-1234", result.stdout)
            self.assertEqual(result.returncode, int(blocked), result.stderr)

    def test_exception_requires_matching_package_version_owner_evidence_and_future_expiry(self):
        exception = dict(id="CVE-2099-1234", package="example", installed="1",
                         approval="https://github.com/nreymundo/moneyrows/issues/58#issuecomment-1",
                         justification="Synthetic mitigation", expires="2099-01-01")
        self.assertEqual(self.scan(exception).returncode, 0)
        today = datetime.datetime.now(datetime.timezone.utc).date().isoformat()
        for change in [dict(installed="0"), dict(expires=today), dict(approval=""), dict(justification=" ")]:
            self.assertNotEqual(self.scan(exception | change).returncode, 0)


if __name__ == "__main__":
    unittest.main()
