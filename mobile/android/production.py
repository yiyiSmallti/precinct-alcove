"""Release the same application as the desktop tag, with AlcoveGO's original signer.

Only 'sign' needs a local private key. The other commands handle public files.
Neither the signing machine nor the production job builds or runs downloaded code.
"""
import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
from zipfile import ZipFile


ROOT = Path(__file__).resolve().parents[2]
REPO = json.loads((ROOT / "mygo.json").read_text())["updates"]["github"]
# Pin both channels independently of any downloaded release metadata.
PREVIEW = "0efee1233339f0dc3bbb3d4c6f6767e98158a63d29965aa8c1e1169e7099ab5b"
OFFICIAL = "67056a5aa0295b93340e3f65ea92622c052647cfaaf5694d6aaacebee950786f"
ABIS = ("arm64-v8a", "armeabi-v7a", "x86_64", "x86")
FIELDS = "tagName,targetCommitish,isDraft,isPrerelease,assets"


def require(ok, message):
    if not ok:
        raise ValueError(message)


def run(*args, **kwargs):
    return subprocess.check_output(args, text=True, **kwargs).strip()


def gh(*args, **kwargs):
    return run("gh", *args, env={**os.environ, "GH_REPO": REPO}, **kwargs)


def api(path):
    return json.loads(gh("api", f"repos/{REPO}/{path}"))


def release(tag):
    try:
        out = gh("release", "view", tag, "--json", FIELDS, stderr=subprocess.PIPE)
    except subprocess.CalledProcessError as error:
        if error.stderr.strip() == "release not found":
            return None
        raise ValueError(error.stderr.strip()) from error
    info = json.loads(out)
    require(info["tagName"] == tag and not info["isPrerelease"], f"Unexpected release for {tag}")
    return info


def version_code(version):
    require(re.fullmatch(r"(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)", version, re.ASCII),
            "Expected a stable desktop version")
    major, minor, patch = map(int, version.split("."))
    code = major * 1000000 + minor * 1000 + patch
    require(0 < code <= 2100000000 and minor < 1000 and patch < 1000, "Invalid Android version code")
    return code


def sha256(file):
    return hashlib.sha256(file.read_bytes()).hexdigest()


def check_asset(info, file):
    assets = [a for a in info["assets"] if a["name"] == file.name]
    require(len(assets) == 1 and assets[0]["state"] == "uploaded"
            and assets[0]["size"] == file.stat().st_size > 0
            and assets[0]["digest"] == "sha256:" + sha256(file),
            f"Missing or mismatched {file.name} in {info['tagName']}")


def tools():
    return Path(os.environ["ANDROID_HOME"]) / "build-tools" / "35.0.0"


def verify(file, version, certificate):
    code = version_code(version)
    bt = tools()
    report = run(bt / "apksigner", "verify", "--verbose", "--print-certs", file)
    require(re.findall(r"^Signer #\d+ certificate SHA-256 digest: (\w+)$", report, re.M) == [certificate]
            and "Number of signers: 1" in report.splitlines(), f"Wrong signing identity for {file.name}")
    for scheme in (2, 3):
        require(re.search(rf"^Verified using v{scheme} scheme .*: true$", report, re.M),
                f"Missing v{scheme} signature")
    manifest = run(bt / "aapt2", "dump", "badging", file)
    require(manifest.startswith(f"package: name='cloud.precinct.alcovego' versionCode='{code}' "
                                f"versionName='{version}'") and "application-debuggable" not in manifest.splitlines(),
            "Wrong app, version, versionCode or debuggable APK")
    run(bt / "zipalign", "-c", "-P", "16", "4", file)
    with ZipFile(file) as archive:
        names = archive.namelist()
        require(len(set(names)) == len(names), "Duplicate APK entries")
        for abi in ABIS:
            require(archive.getinfo(f"lib/{abi}/libalcovemesh.so").file_size > 0, f"Empty {abi} library")
        # Ignore only the JAR signature, never application resources.
        return {n: hashlib.sha256(archive.read(n)).digest() for n in names
                if not re.fullmatch(r"META-INF/(MANIFEST\.MF|[^/]+\.(SF|RSA|EC|DSA))", n, re.I)}


class Production:
    def __init__(self, version, directory):
        version_code(version)
        self.version = version
        self.desktop = "v" + version
        self.tag = "alcovego-android-v" + version
        self.preview = directory / f"AlcoveGO-{version}.apk"
        self.apk = directory / f"AlcoveGO-{version}-official.apk"
        self.sums = directory / "SHA256SUMS"

    def source(self, expected_sha):
        desktop = release(self.desktop)
        require(desktop and not desktop["isDraft"], "Desktop release has not been published")
        self.sha = api(f"commits/{self.desktop}")["sha"]
        require(not expected_sha or self.sha == expected_sha, "Desktop tag moved")
        require(api(f"compare/{self.sha}...main?per_page=1")["status"] in ("ahead", "identical"),
                "Desktop tag is not on main")
        gh("release", "download", self.desktop, "--dir", self.preview.parent,
           "--pattern", self.preview.name, "--pattern", self.sums.name)
        check_asset(desktop, self.preview)
        check_asset(desktop, self.sums)
        rows = [line.split() for line in self.sums.read_text().splitlines() if line.endswith(self.preview.name)]
        require(rows == [[sha256(self.preview), self.preview.name]], "Preview differs from desktop SHA256SUMS")
        self.sums.unlink()
        self.payload = verify(self.preview, self.version, PREVIEW)

    def draft(self, create):
        info = release(self.tag)
        if not info and create:
            refs = api(f"git/matching-refs/tags/{self.tag}")
            require(all(r["ref"] != "refs/tags/" + self.tag for r in refs), "Unexpected existing Android tag")
            notes = (
                f"与 [Alcove 电脑版 {self.version}](https://github.com/{REPO}/releases/tag/{self.desktop}) 同步。"
                f"适用于 Android 8.0 及以上，支持 ARM 和 x86 的 32 位及 64 位架构。\n\n"
                f"请下载 {self.apk.name}。官网正式版可直接覆盖升级，保留配对。"
                "预览版的签名不同，切换渠道前请先保存草稿并处理待发送消息，卸载后需要重新配对。\n\n"
                "可用本页的 SHA256SUMS 核验安装包。"
            )
            gh("release", "create", self.tag, "--target", self.sha, "--draft", "--latest=false",
               "--title", f"AlcoveGO Android {self.version} 正式版", "--notes", notes)
            info = release(self.tag)
        require(info and info["targetCommitish"] == self.sha, "Android release missing or on another commit")
        if not info["isDraft"]:
            require(api(f"commits/{self.tag}")["sha"] == self.sha, "Android tag moved")
        names = [a["name"] for a in info["assets"]]
        require(len(set(names)) == len(names) and set(names) <= {self.apk.name, self.sums.name},
                "Unexpected Android assets")
        return info

    def check_official(self):
        require(verify(self.apk, self.version, OFFICIAL) == self.payload,
                "Application files differ from the desktop release")
        self.sums.write_text(f"{sha256(self.apk)}  {self.apk.name}\n")

    def prepare_signing(self, info, output):
        require(info["isDraft"] and not info["assets"], "Incomplete Android release")
        # Convey the expected digest outside the artifact being transferred.
        # The isolated runner also needs the public certificate pin, never the repo.
        data = self.preview.read_bytes()
        output.write_bytes(data)
        print(f"preview_sha256={hashlib.sha256(data).hexdigest()}")
        print(f"official_certificate={OFFICIAL}")

    def sign_locally(self, info, store_pass):
        require(info["isDraft"] and not info["assets"], "The Android draft is not empty")
        key = Path(os.environ.get("ALCOVE_KEYSTORE", Path.home() / ".config/alcovego/alcovego-release.p12"))
        if not store_pass and sys.platform == "darwin":
            store_pass = run("security", "find-generic-password", "-s", "cloud.precinct.alcovego.signing",
                             "-a", "alcovego", "-w")
        require(store_pass and key.is_file(), "Local signing key unavailable")
        run(tools() / "apksigner", "sign", "--ks", key, "--ks-key-alias", "alcovego",
            "--ks-pass", "env:ALCOVE_STORE_PASS", "--key-pass", "env:ALCOVE_STORE_PASS",
            "--v4-signing-enabled", "false", "--out", self.apk, self.preview,
            env={**os.environ, "ALCOVE_STORE_PASS": store_pass})
        self.check_official()
        gh("release", "upload", self.tag, self.apk)
        check_asset(self.draft(False), self.apk)

    def publish(self, info, signed):
        names = {a["name"] for a in info["assets"]}
        if self.apk.name in names:
            gh("release", "download", self.tag, "--dir", self.apk.parent, "--pattern", self.apk.name)
            check_asset(info, self.apk)
        else:
            require(info["isDraft"] and signed and signed.is_file(), "Missing signed APK")
            self.apk.write_bytes(signed.read_bytes())
        self.check_official()
        for file in (self.apk, self.sums):
            if file.name not in names:
                require(info["isDraft"], "Refusing to modify a published release")
                gh("release", "upload", self.tag, file)
        uploaded = self.draft(False)
        for file in (self.apk, self.sums):
            check_asset(uploaded, file)
        if uploaded["isDraft"]:
            gh("release", "edit", self.tag, "--draft=false", "--prerelease=false", "--latest=false")
            published = self.draft(False)
            require(not published["isDraft"], "Android release still a draft")
            for file in (self.apk, self.sums):
                check_asset(published, file)
        print(f"Verified {self.tag} at {self.sha} ({sha256(self.apk)})")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("command", choices=["prepare", "sign", "publish"])
    parser.add_argument("version")
    parser.add_argument("--sha")
    parser.add_argument("--preview", type=Path)
    parser.add_argument("--signed", type=Path)
    args = parser.parse_args()
    if args.command == "prepare" and not args.preview:
        parser.error("prepare requires --preview")
    store_pass = os.environ.pop("ALCOVE_STORE_PASS", None)
    with tempfile.TemporaryDirectory() as directory:
        plan = Production(args.version, Path(directory))
        plan.source(args.sha)
        info = plan.draft(args.command == "prepare")
        ready = any(a["name"] == plan.apk.name for a in info["assets"])
        if args.command == "prepare":
            if not ready:
                plan.prepare_signing(info, args.preview)
            print("ready=" + str(ready).lower())
            print("sha=" + plan.sha)
        elif args.command == "sign":
            if not ready:
                plan.sign_locally(info, store_pass)
            gh("workflow", "run", "android-production.yml", "--ref", "main", "-f", f"version={args.version}")
            print(f"Requested verification and publication for {plan.tag}")
        else:
            plan.publish(info, args.signed)


if __name__ == "__main__":
    main()
