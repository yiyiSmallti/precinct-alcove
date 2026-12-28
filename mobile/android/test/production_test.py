"""Offline release checks. CI also verifies a real APK signed with a disposable key."""
import contextlib
import io
import json
import os
from pathlib import Path
import re
import sys
import tempfile
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
import production as p


def asset(file):
    return {"name": file.name, "size": file.stat().st_size,
            "state": "uploaded", "digest": "sha256:" + p.sha256(file)}


class ReleaseTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.plan = p.Production("1.2.3", self.root)
        self.plan.sha = "1" * 40
        self.plan.payload = {"classes.dex": "original"}
        self.info = {"tagName": self.plan.tag, "targetCommitish": self.plan.sha,
                     "isDraft": True, "isPrerelease": False, "assets": []}
        self.signed = self.root / "signed.apk"
        self.signed.write_bytes(b"official")
        self.writes = []

    def test_version_and_names(self):
        self.assertEqual(p.version_code("0.1.292"), 1292)
        self.assertEqual(p.version_code("1.2.3"), 1002003)
        for invalid in ("0.1.293-rc.1", "v1.2.3", "1.2.03", "1.2.3\n", "0.1.1000", "1.$x.2", "../"):
            with self.assertRaises(ValueError):
                p.version_code(invalid)
        self.assertEqual(self.plan.tag, "alcovego-android-v1.2.3")
        self.assertEqual(self.plan.apk.name, "AlcoveGO-1.2.3-official.apk")
        self.assertEqual(self.plan.preview.name, "AlcoveGO-1.2.3.apk")

    def test_signers_agree_with_updater_and_site(self):
        updater = (p.ROOT / "mobile/android/src/AppUpdater.java").read_text()
        site = (p.ROOT / "site/src/lib/release.ts").read_text()
        self.assertNotEqual(p.PREVIEW, p.OFFICIAL)
        for fp, channel in ((p.PREVIEW, "PREVIEW"), (p.OFFICIAL, "OFFICIAL")):
            self.assertRegex(updater, rf'"{fp}"\.equals\(sha256\)\)\s+return {channel};')
        self.assertIn(p.OFFICIAL, site)
        self.assertNotIn(p.PREVIEW, site)

    def test_desktop_tag_and_commit_must_be_stable_and_on_main(self):
        with patch.object(p, "gh", return_value=json.dumps({**self.info, "isPrerelease": True})):
            with self.assertRaises(ValueError):
                p.release(self.plan.tag)
        with patch.object(p, "release", return_value=self.info):
            with self.assertRaisesRegex(ValueError, "not been published"):
                self.plan.source(None)
            self.info["isDraft"] = False
            with patch.object(p, "api", return_value={"sha": "2"*40}):
                with self.assertRaisesRegex(ValueError, "tag moved"):
                    self.plan.source(self.plan.sha)
            with patch.object(p, "api", side_effect=[{"sha": self.plan.sha}, {"status": "diverged"}]):
                with self.assertRaisesRegex(ValueError, "not on main"):
                    self.plan.source(None)

    def test_refuse_unrelated_draft_or_wrong_channel(self):
        with patch.object(p, "release", return_value={**self.info, "targetCommitish": "main"}):
            with self.assertRaisesRegex(ValueError, "another commit"):
                self.plan.draft(True)
        self.info["assets"] = [{"name": self.plan.preview.name}]
        with patch.object(p, "release", return_value=self.info):
            with self.assertRaisesRegex(ValueError, "Unexpected Android assets"):
                self.plan.draft(False)

    def test_refuse_incomplete_empty_modified_or_duplicate_asset(self):
        record = asset(self.signed)
        for invalid in ([], [record, record], [{**record, "state": "new"}],
                        [{**record, "size": 0}], [{**record, "digest": None}]):
            with self.assertRaises(ValueError):
                p.check_asset({**self.info, "assets": invalid}, self.signed)

    def test_no_key_no_upload(self):
        with patch.object(p, "gh") as gh, patch.object(p.sys, "platform", "linux"):
            with self.assertRaisesRegex(ValueError, "signing key unavailable"):
                self.plan.sign_locally(self.info, None)
            gh.assert_not_called()

    def test_prepare_binds_the_signing_input_and_official_certificate(self):
        self.plan.preview.write_bytes(b"verified preview")
        output = self.root / "preview.apk"
        with contextlib.redirect_stdout(io.StringIO()) as values:
            self.plan.prepare_signing(self.info, output)
        self.assertEqual(output.read_bytes(), self.plan.preview.read_bytes())
        self.assertEqual(values.getvalue().splitlines(), [
            "preview_sha256=" + p.sha256(output),
            "official_certificate=" + p.OFFICIAL,
        ])

    def test_never_prepare_a_replacement_for_existing_assets_or_a_public_release(self):
        output = self.root / "preview.apk"
        for info in ({**self.info, "isDraft": False}, {**self.info, "assets": [asset(self.signed)]}):
            with self.assertRaisesRegex(ValueError, "Incomplete Android release"):
                self.plan.prepare_signing(info, output)
            self.assertFalse(output.exists())

    def test_reject_different_payload_before_upload(self):
        with patch.object(p, "verify", return_value={"classes.dex": "changed"}), patch.object(p, "gh") as gh:
            with self.assertRaisesRegex(ValueError, "Application files differ"):
                self.plan.publish(self.info, self.signed)
            gh.assert_not_called()

    def simulate(self, *args):
        self.assertEqual(args[0], "release")
        self.assertEqual(args[2], self.plan.tag)
        if args[1] == "download":
            self.plan.apk.write_bytes(self.signed.read_bytes())
            return
        self.writes.append(args[1])
        if args[1] == "upload":
            self.assertNotIn("--clobber", args)
            self.info["assets"].append(asset(args[3]))
        elif args[1] == "edit":
            self.assertIn("--draft=false", args)
            self.assertIn("--latest=false", args)
            self.assertIn("--prerelease=false", args)
            self.assertEqual(len(self.info["assets"]), 2)
            self.info["isDraft"] = False
        else:
            self.fail(args)

    def publish(self):
        with patch.object(p, "gh", side_effect=self.simulate), \
                patch.object(p, "verify", return_value=self.plan.payload), \
                patch.object(self.plan, "draft", return_value=self.info), \
                contextlib.redirect_stdout(io.StringIO()):
            self.plan.publish(self.info, self.signed)

    def test_publish_once_and_reverify_without_modifying_a_release(self):
        self.publish()
        self.assertEqual(self.writes, ["upload", "upload", "edit"])
        self.assertEqual(self.plan.sums.read_text(), f"{p.sha256(self.signed)}  {self.plan.apk.name}\n")
        self.writes.clear()
        self.publish()
        self.assertEqual(self.writes, [])

    def test_resume_after_local_signing_or_partial_upload(self):
        self.plan.apk.write_bytes(self.signed.read_bytes())
        self.info["assets"] = [asset(self.plan.apk)]
        self.publish()
        self.assertEqual(self.writes, ["upload", "edit"])

    def test_incorrect_existing_checksum_never_publishes(self):
        self.plan.apk.write_bytes(self.signed.read_bytes())
        self.plan.sums.write_text("incorrect")
        self.info["assets"] = [asset(self.plan.apk), asset(self.plan.sums)]
        with self.assertRaisesRegex(ValueError, "SHA256SUMS"):
            self.publish()
        self.assertEqual(self.writes, [])

    @unittest.skipUnless(os.environ.get("DISPOSABLE_APK"), "requires Android Build Tools and a test APK")
    def test_real_apk(self):
        apk = Path(os.environ["DISPOSABLE_APK"])
        report = p.run(p.tools() / "apksigner", "verify", "--print-certs", apk)
        fp = re.search(r"Signer #1 certificate SHA-256 digest: (\w+)", report)[1]
        version = re.search(r"versionName='([^']+)'", p.run(p.tools() / "aapt2", "dump", "badging", apk))[1]
        self.assertNotIn(fp, [p.PREVIEW, p.OFFICIAL])
        self.assertIn("classes.dex", p.verify(apk, version, fp))
        with self.assertRaisesRegex(ValueError, "identity"):
            p.verify(apk, version, p.OFFICIAL)
        with self.assertRaisesRegex(ValueError, "version"):
            p.verify(apk, "1.0.0" if version != "1.0.0" else "2.0.0", fp)


if __name__ == "__main__":
    unittest.main()
