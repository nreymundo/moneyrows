import unittest
from unittest.mock import patch

import release


class Approval(unittest.TestCase):
    def test_version_matches_latest_changelog_section(self):
        for previous, version, section in [
            ("0.0.0", "0.1.0", "Bug Fixes"), ("0.1.0", "0.1.1", "Performance Improvements"),
            ("1.1.1", "1.1.2", "Bug Fixes"), ("0.1.0", "0.2.0", "Features"),
            ("0.1.3", "0.2.0", "⚠ BREAKING CHANGES"), ("1.2.3", "2.0.0", "⚠ BREAKING CHANGES"),
        ]:
            with self.subTest(section=section):
                entry = f"## [{version}](compare) (2099-01-01)\n\n### {section}\n\n* Synthetic"
                self.assertEqual(release.release_notes(previous, version, entry + "\n## 0.0.0"), entry)
                for bad in [entry.replace(section, "Chores"), entry.replace(version, "9.0.0")]:
                    with self.assertRaises(ValueError):
                        release.release_notes(previous, version, bad)
        with self.assertRaises(ValueError):
            release.release_notes("0.1.0", "0.1.1", "## 0.1.1 (2099-01-01)\n### Features\n* A")

    def setUp(self):
        self.sha = "a" * 40
        self.pr = dict(merged=True, merge_commit_sha=self.sha, merged_by=dict(login="nreymundo"),
                       base=dict(ref="main"), head=dict(ref="release-please--branches--main",
                                                       repo=dict(full_name="nreymundo/moneyrows")),
                       user=dict(login="release-bot"), title="chore(main): release 0.1.0",
                       labels=[dict(name="autorelease: pending")])
        self.ci = dict(head_sha=self.sha, head_branch="main", event="push", conclusion="success",
                       path=".github/workflows/ci.yml")

    def test_only_owner_or_bot_merged_release_with_main_ci_for_same_commit(self):
        def approve(pr, ci):
            release.authorize(pr, ci, self.sha, "0.1.0", "release-bot")

        approve(self.pr, self.ci)
        approve(self.pr | dict(merged_by=dict(login="release-bot")), self.ci)
        for change in [dict(merged_by=dict(login="other")), dict(merge_commit_sha="b" * 40),
                       dict(user=dict(login="other")), dict(labels=[]), dict(title="fix: unrelated")]:
            with self.subTest(change=change), self.assertRaises(ValueError):
                approve(self.pr | change, self.ci)
        for change in [dict(head_sha="b" * 40), dict(event="pull_request"), dict(conclusion="failure"),
                       dict(path=".github/workflows/other.yml")]:
            with self.subTest(change=change), self.assertRaises(ValueError):
                approve(self.pr, self.ci | change)


class Evidence(unittest.TestCase):
    def test_sbom_must_identify_the_verified_image_and_application(self):
        image_id = "sha256:" + "a" * 64
        image = dict(primaryPackagePurpose="CONTAINER", annotations=[
            dict(comment="ImageID: " + image_id),
            dict(comment="Labels:org.opencontainers.image.revision: approved"),
            dict(comment="Labels:org.opencontainers.image.version: 0.1.0"),
        ])
        app = dict(primaryPackagePurpose="APPLICATION", name="moneyrows")
        sbom = dict(spdxVersion="SPDX-2.3", packages=[image, app])
        release.verify_sbom(sbom, image_id, "approved", "0.1.0")
        for bad in [dict(packages=[image]), dict(packages=[app]), dict(spdxVersion="")]:
            with self.assertRaises(ValueError):
                release.verify_sbom(sbom | bad, image_id, "approved", "0.1.0")
        with self.assertRaises(ValueError):
            release.verify_sbom(sbom, "sha256:" + "b" * 64, "approved", "0.1.0")
        with self.assertRaises(ValueError):
            release.verify_sbom(sbom, image_id, "other", "0.1.0")

    def test_resume_rejects_replaced_digests_or_draft_target(self):
        draft = dict(tag_name="v0.1.0", draft=True, body="sha256:approved", target_commitish="approved")
        with patch("release.run") as run:
            release.check_draft([draft], "v0.1.0", "approved", "sha256:approved")
            for change in [dict(body="sha256:other"), dict(target_commitish="other"), dict(draft=False)]:
                with self.assertRaises(ValueError):
                    release.check_draft([draft | change], "v0.1.0", "approved", "sha256:approved")
            run.assert_not_called()


class Publish(unittest.TestCase):
    digest = "sha256:" + "a" * 64
    version = "0.1.0"

    def publish(self, fail_at=None, existing=None, git_tag=None):
        tagged = f"{release.IMAGE}:{self.version}"
        self.writes = []

        def command(*args):
            if fail_at and args[:len(fail_at)] == fail_at:
                raise RuntimeError("gate failed")
            if args[:3] == ("regctl", "tag", "ls"):
                return self.version if existing else ""
            if args[:3] == ("regctl", "manifest", "digest"):
                return existing if existing and args[3] == tagged else self.digest
            if args[:3] == ("regctl", "image", "copy"):
                self.writes.append(args[-1])
            if args[:3] == ("gh", "release", "edit"):
                self.writes.append("published")
            if args[:2] == ("gh", "api") and "matching-refs" in args[2]:
                return git_tag or "[]"

        with patch("release.run", command):
            release.publish("b" * 40, self.version, self.digest)

    def test_failed_evidence_never_tags_or_finalizes(self):
        for gate in [("cosign", "verify"), ("gh", "attestation", "verify"),
                     ("gh", "attestation", "verify", "moneyrows-arm64.spdx.json"),
                     ("bash", "scripts/attach-contract.sh")]:
            with self.subTest(gate=gate), self.assertRaises(RuntimeError):
                self.publish(fail_at=gate)
            self.assertEqual(self.writes, [])

    def test_only_exact_version_and_resume_without_overwrite(self):
        self.publish()
        self.assertEqual(self.writes, ["ghcr.io/nreymundo/moneyrows:0.1.0", "published"])
        self.publish(existing=self.digest)
        self.assertEqual(self.writes, ["published"])
        with self.assertRaises(ValueError):
            self.publish(existing="sha256:" + "c" * 64)
        self.assertEqual(self.writes, [])
        with self.assertRaises(ValueError):
            self.publish(git_tag='[{"ref":"refs/tags/v0.1.0","object":{"sha":"other"}}]')
        self.assertEqual(self.writes, [])


if __name__ == "__main__":
    unittest.main()
