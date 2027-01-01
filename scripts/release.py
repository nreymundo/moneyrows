import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import time

REPO = "nreymundo/moneyrows"
IMAGE = f"ghcr.io/{REPO}"
ARCHES = ("amd64", "arm64")
IDENTITY = f"https://github.com/{REPO}/.github/workflows/release.yml@refs/heads/main"


def require(condition, message):
    if not condition:
        raise ValueError(message)


def run(*args):
    return subprocess.check_output(args, text=True).strip()


def api(path):
    return json.loads(run("gh", "api", f"repos/{REPO}/{path}"))


def release_notes(previous, version, changelog):
    latest = re.split(r"^## ", changelog, maxsplit=2, flags=re.M)
    require(len(latest) > 1 and re.match(rf"(?:{re.escape(version)} |\[{re.escape(version)}\]\()", latest[1]),
            "Expected changelog for the proposed version")
    sections = set(re.findall(r"^### (.+)$", latest[1], re.M))
    breaking = "⚠ BREAKING CHANGES" in sections
    require(breaking or sections & {"Features", "Bug Fixes", "Performance Improvements"},
            "No releasable changes")
    major, minor, patch = map(int, previous.split("."))
    if previous == "0.0.0":
        expected = "0.1.0"
    elif breaking and major:
        expected = f"{major + 1}.0.0"
    elif breaking or "Features" in sections:
        expected = f"{major}.{minor + 1}.0"
    else:
        expected = f"{major}.{minor}.{patch + 1}"
    require(version == expected, f"Changelog requires {expected}")
    return "## " + latest[1].strip()


def authorize(pr, ci, sha, version, bot):
    require(pr["merged"] and pr["merge_commit_sha"] == sha
            and bot and pr["merged_by"]["login"] in {"nreymundo", bot}
            and pr["base"]["ref"] == "main" and pr["head"]["repo"]["full_name"] == REPO
            and pr["head"]["ref"] == "release-please--branches--main"
            and pr["user"]["login"] == bot and pr["title"] == f"chore(main): release {version}"
            and any(label["name"] == "autorelease: pending" for label in pr["labels"]),
            "Expected owner or Release Please merge of a pending Release Please PR")
    require(ci["head_sha"] == sha and ci["event"] == "push" and ci["head_branch"] == "main"
            and ci["path"] == ".github/workflows/ci.yml" and ci["conclusion"] == "success",
            "Missing successful main CI on the approved commit")


def approval(sha, version):
    require(run("git", "rev-parse", "HEAD") == sha, "Wrong checkout")
    manifest = ".release-please-manifest.json"
    require(json.loads(Path(manifest).read_text())["."] == version, "Manifest mismatch")
    previous = json.loads(run("git", "show", f"HEAD^:{manifest}"))["."]
    notes = release_notes(previous, version, Path("CHANGELOG.md").read_text())
    number, = [pr["number"] for pr in api(f"commits/{sha}/pulls") if pr["merge_commit_sha"] == sha]
    pr = api(f"pulls/{number}")
    while True:
        runs = api(f"actions/workflows/ci.yml/runs?event=push&branch=main&head_sha={sha}")["workflow_runs"]
        if runs and runs[0]["status"] == "completed":
            break
        time.sleep(20)
    authorize(pr, runs[0], sha, version, os.environ["RELEASE_PLEASE_LOGIN"])
    jobs = api(f"actions/runs/{runs[0]['id']}/jobs?per_page=100")["jobs"]
    require([j["conclusion"] for j in jobs if j["name"] == "ci"] == ["success"], "Missing CI aggregate")
    return number, notes


def verify_sbom(sbom, image_id, sha, version):
    packages = sbom["packages"]
    image, = [p for p in packages if p.get("primaryPackagePurpose") == "CONTAINER"]
    expected = {f"ImageID: {image_id}", f"Labels:org.opencontainers.image.revision: {sha}",
                f"Labels:org.opencontainers.image.version: {version}"}
    require(sbom["spdxVersion"] == "SPDX-2.3" and expected <= {a["comment"] for a in image["annotations"]}
            and any(p.get("primaryPackagePurpose") == "APPLICATION" and p["name"] == "moneyrows"
                    for p in packages), "Incomplete or mismatched SPDX document")


def check_draft(releases, tag, sha, body):
    drafts = [r for r in releases if r["tag_name"] == tag]
    if not drafts:
        run("gh", "release", "create", tag, "--draft", "--target", sha, "--title", tag, "--notes", body)
        return
    draft, = drafts
    require(draft["draft"] and draft["target_commitish"] == sha and draft["body"].strip() == body,
            "Existing release differs from the approved draft")


def stage(sha, version, notes):
    refs = []
    for arch in ARCHES:
        folder = Path(f"verified-{arch}")
        local = f"ocidir://{arch}:verified"
        run("regctl", "image", "import", local, folder / "image.tar")
        refs.extend(["--ref", local, "--platform", f"linux/{arch}"])
    local = "ocidir://index:candidate"
    digest = run("regctl", "index", "create", local, *refs, "--format", "{{.Manifest.GetDescriptor.Digest}}")
    require(re.fullmatch(r"sha256:[0-9a-f]{64}", digest), "Missing index digest")
    ref = f"{IMAGE}@{digest}"
    body = f"{notes}\n\nApproved revision: {sha}\n\n`{ref}`"
    index = json.loads(run("regctl", "manifest", "get", local, "--format", "raw-body"))
    for arch, descriptor in zip(ARCHES, index["manifests"], strict=True):
        require(descriptor["platform"]["os"] == "linux" and descriptor["platform"]["architecture"] == arch,
                "Unexpected platform")
        child = "ocidir://index@" + descriptor["digest"]
        manifest = json.loads(run("regctl", "manifest", "get", child, "--format", "raw-body"))
        sbom = Path(f"moneyrows-{arch}.spdx.json")
        data = Path(f"verified-{arch}/image.spdx.json").read_bytes()
        verify_sbom(json.loads(data), manifest["config"]["digest"], sha, version)
        sbom.write_bytes(data)
        body += f"\n\nlinux/{arch}: `{descriptor['digest']}` · {sbom.name} SHA-256: `{hashlib.sha256(data).hexdigest()}`"
    pages = json.loads(run("gh", "api", "--paginate", "--slurp", f"repos/{REPO}/releases"))
    check_draft([r for page in pages for r in page], f"v{version}", sha, body)
    run("regctl", "image", "copy", local, ref)
    require(run("regctl", "manifest", "digest", ref) == digest, "Registry digest mismatch")
    return digest


def publish(sha, version, digest):
    ref = f"{IMAGE}@{digest}"
    tagged = f"{IMAGE}:{version}"
    tag = f"v{version}"
    sboms = [f"moneyrows-{arch}.spdx.json" for arch in ARCHES]
    run("cosign", "verify", "--certificate-identity", IDENTITY, "--certificate-github-workflow-sha", sha,
        "--certificate-oidc-issuer", "https://token.actions.githubusercontent.com", ref)
    for subject in [f"oci://{ref}", *sboms]:
        run("gh", "attestation", "verify", subject, "--repo", REPO, "--source-digest", sha,
            "--source-ref", "refs/heads/main", "--cert-identity", IDENTITY)
    run("bash", "scripts/attach-contract.sh", tag, sha, *sboms)
    refs = api(f"git/matching-refs/tags/{tag}")
    existing = [r["object"]["sha"] for r in refs if r["ref"] == f"refs/tags/{tag}"]
    require(not existing or existing == [sha], "Refusing to overwrite Git tag")
    if version not in run("regctl", "tag", "ls", IMAGE).splitlines():
        run("regctl", "image", "copy", ref, tagged)
    require(run("regctl", "manifest", "digest", tagged) == digest, "Conflicting image tag")
    if not existing:
        run("gh", "api", f"repos/{REPO}/git/refs", "-f", f"ref=refs/tags/{tag}", "-f", f"sha={sha}")
    run("gh", "release", "edit", tag, "--verify-tag", "--draft=false")


if __name__ == "__main__":
    sha = os.environ["GITHUB_SHA"]
    version = Path("version.txt").read_text().strip()
    phase, = sys.argv[1:]
    if phase == "approve" and version == "0.0.0":
        sys.exit(0)
    number, notes = approval(sha, version)
    if phase == "approve":
        output = f"version={version}"
    elif phase == "stage":
        output = f"digest={stage(sha, version, notes)}"
    elif phase == "publish":
        publish(sha, version, os.environ["DIGEST"])
        run("gh", "api", "--method", "DELETE", f"repos/{REPO}/issues/{number}/labels/autorelease%3A%20pending")
        sys.exit(0)
    else:
        raise ValueError("Unknown publication phase")
    with open(os.environ["GITHUB_OUTPUT"], "a") as out:
        print(output, file=out)
