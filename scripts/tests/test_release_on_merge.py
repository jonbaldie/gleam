import json
import os
import shutil
import stat
import subprocess
import tempfile
import unittest
from pathlib import Path


ROOT = Path(__file__).resolve().parents[2]
RELEASE_SHA = "a1eb44d330befebac6f9a2582a90c594a3c9e926"
LATER_MAIN_SHA = "c86a59556939765c4099ed31006a1c55819c90d3"

FAKE_GH = r"""#!/usr/bin/env python3
import json
import os
import sys
from pathlib import Path

repository = os.environ["GITHUB_REPOSITORY"]
release_sha = os.environ["FAKE_RELEASE_SHA"]
later_sha = os.environ["FAKE_LATER_MAIN_SHA"]
state_path = Path(os.environ["FAKE_GH_STATE"])

state = json.loads(state_path.read_text())
args = sys.argv[1:]


def save():
    state_path.write_text(json.dumps(state))


def emit_jq(endpoint, value):
    if "--jq" not in args:
        print(json.dumps(value))
        return
    query = args[args.index("--jq") + 1]
    if endpoint == f"repos/{repository}" and query == ".default_branch":
        print(value["default_branch"])
        return
    if endpoint == f"repos/{repository}/git/ref/heads/main" and query == ".object.sha":
        print(value["object"]["sha"])
        return
    raise SystemExit(f"unsupported --jq query: {query}")


if args[:1] == ["api"]:
    endpoint = args[1]
    if endpoint == f"repos/{repository}/commits/{release_sha}/pulls?per_page=100":
        print(json.dumps(
            [
                {
                    "state": "closed",
                    "draft": False,
                    "merged_at": "2026-12-29T20:04:51Z",
                    "merge_commit_sha": release_sha,
                    "base": {"ref": "main"},
                    "head": {
                        "ref": "release/v0.3.2",
                        "repo": {"full_name": repository},
                    },
                    "labels": [{"name": "release"}],
                    "title": "chore: prepare v0.3.2 release",
                    "body": (
                        "## Summary\n\n<!-- release-automation: v0.3.2 -->\n\n"
                        "## Evidence\n\nBefore/After\n\n## Merge Danger\n"
                    ),
                }
            ]
        ))
    elif endpoint == f"repos/{repository}":
        emit_jq(endpoint, {"default_branch": "main"})
    elif endpoint == f"repos/{repository}/git/ref/heads/main":
        index = state.get("main_reads", 0)
        state["main_reads"] = index + 1
        save()
        main_sha = (
            later_sha
            if index > 0 or os.environ.get("FAKE_MAIN_STARTS_LATER") == "1"
            else release_sha
        )
        emit_jq(endpoint, {"object": {"sha": main_sha}})
    elif endpoint == f"repos/{repository}/compare/v0.3.1...{release_sha}":
        print(json.dumps({"status": "ahead", "behind_by": 0, "ahead_by": 9}))
    elif endpoint.startswith(f"repos/{repository}/compare/{release_sha}..."):
        comparison_sha = endpoint.rsplit("...", 1)[1]
        if comparison_sha == release_sha:
            print(json.dumps({"status": "identical", "behind_by": 0, "ahead_by": 0}))
        elif comparison_sha == later_sha and os.environ.get("FAKE_DIVERGED_MAIN") == "1":
            print(json.dumps({"status": "diverged", "behind_by": 1, "ahead_by": 1}))
        elif comparison_sha == later_sha:
            print(json.dumps({"status": "ahead", "behind_by": 0, "ahead_by": 1}))
        else:
            raise SystemExit(f"unexpected comparison target: {comparison_sha}")
    elif endpoint == f"repos/{repository}/releases?per_page=100":
        releases = [
            {
                "tag_name": "v0.3.1",
                "name": "v0.3.1",
                "draft": False,
                "prerelease": False,
                "published_at": "2026-11-29T21:37:36Z",
                "body": "v0.3.1 notes",
            }
        ]
        if state.get("published"):
            releases.insert(
                0,
                {
                    "tag_name": "v0.3.2",
                    "name": "v0.3.2",
                    "draft": False,
                    "prerelease": False,
                    "published_at": "2026-12-29T20:06:00Z",
                    "body": state["release_notes"],
                },
            )
        print(json.dumps(releases))
    elif endpoint == f"repos/{repository}/git/matching-refs/tags/v0.3.2":
        tags = []
        if state.get("published"):
            tags.append(
                {
                    "ref": "refs/tags/v0.3.2",
                    "object": {"type": "commit", "sha": release_sha},
                }
            )
        print(json.dumps(tags))
    else:
        raise SystemExit(f"unexpected gh api endpoint: {endpoint}")
elif args[:2] == ["release", "create"] and args[2] == "v0.3.2":
    state["release_creates"] = state.get("release_creates", 0) + 1
    state["release_args"] = args
    notes_index = args.index("--notes-file") + 1
    state["release_notes"] = Path(args[notes_index]).read_text()
    state["published"] = True
    save()
    print("https://github.example/test/gleam/releases/tag/v0.3.2")
else:
    raise SystemExit(f"unexpected gh command: {args!r}")
"""

FAKE_GIT = r"""#!/usr/bin/env python3
import os
import sys

if sys.argv[1:] == ["rev-parse", "HEAD"]:
    print(os.environ["FAKE_RELEASE_SHA"])
    raise SystemExit(0)
raise SystemExit(f"unexpected git command: {sys.argv[1:]!r}")
"""


def find_bash() -> str:
    candidate = os.environ.get("BASH_BIN") or shutil.which("bash")
    if not candidate:
        raise unittest.SkipTest("Bash is required for the release script")
    return candidate


class ReleaseOnMergeTest(unittest.TestCase):
    maxDiff = None

    def setUp(self) -> None:
        self.temp = tempfile.TemporaryDirectory()
        self.workdir = Path(self.temp.name)
        self.script = self.workdir / "release-on-merge.sh"
        shutil.copy2(ROOT / ".github" / "scripts" / "release-on-merge.sh", self.script)
        (self.workdir / "CHANGELOG.md").write_text(
            """# Changelog

## [v0.3.2] — 2026-12-29

### Fixed
- Publish from the reviewed release merge commit.

## [v0.3.1] — 2026-11-29

### Fixed
- Prior release fix.

[v0.3.2]: https://github.com/jonbaldie/gleam/compare/v0.3.1...v0.3.2
"""
        )
        self.bin_dir = self.workdir / "bin"
        self.bin_dir.mkdir()
        self._write_executable("gh", FAKE_GH)
        self._write_executable("git", FAKE_GIT)
        bash_env = self.workdir / "bash-env"
        bash_env.write_text(
            r"""mapfile() {
    if [[ "${1-}" == "-t" ]]; then
        shift
    fi
    local target=$1 line quoted index=0
    eval "$target=()"
    while IFS= read -r line; do
        printf -v quoted '%q' "$line"
        eval "$target[$index]=$quoted"
        index=$((index + 1))
    done
}
"""
        )
        self.state_path = self.workdir / "state.json"
        self.state_path.write_text(
            json.dumps({"main_reads": 0, "release_creates": 0, "published": False})
        )
        self.env = os.environ.copy()
        self.env.update(
            {
                "PATH": f"{self.bin_dir}{os.pathsep}{self.env['PATH']}",
                "GH_TOKEN": "fixture-token",
                "GITHUB_REPOSITORY": "jonbaldie/gleam",
                "GITHUB_SHA": RELEASE_SHA,
                "GITHUB_EVENT_NAME": "push",
                "GITHUB_REF_NAME": "main",
                "FAKE_GH_STATE": str(self.state_path),
                "FAKE_RELEASE_SHA": RELEASE_SHA,
                "FAKE_LATER_MAIN_SHA": LATER_MAIN_SHA,
                "TMPDIR": str(self.workdir),
                "BASH_ENV": str(bash_env),
            }
        )
        self.bash = find_bash()

    def tearDown(self) -> None:
        self.temp.cleanup()

    def _write_executable(self, name: str, content: str) -> None:
        path = self.bin_dir / name
        path.write_text(content)
        path.chmod(path.stat().st_mode | stat.S_IXUSR)

    def run_release(self) -> subprocess.CompletedProcess[str]:
        return subprocess.run(
            [self.bash, str(self.script)],
            cwd=self.workdir,
            env=self.env,
            text=True,
            capture_output=True,
        )

    def state(self) -> dict:
        return json.loads(self.state_path.read_text())

    def test_publishes_approved_commit_after_main_advances(self) -> None:
        result = self.run_release()

        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        state = self.state()
        self.assertEqual(state["release_creates"], 1)
        release_args = state["release_args"]
        self.assertEqual(
            release_args[release_args.index("--target") + 1],
            RELEASE_SHA,
        )
        self.assertNotIn(LATER_MAIN_SHA, release_args)

    def test_rejects_a_non_descendant_main_tip(self) -> None:
        self.env["FAKE_DIVERGED_MAIN"] = "1"

        result = self.run_release()

        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(self.state()["release_creates"], 0)
        self.assertIn("release commit is not reachable from main", result.stderr)

    def test_publishes_approved_commit_when_rerun_starts_after_main_advanced(
        self,
    ) -> None:
        self.env["FAKE_MAIN_STARTS_LATER"] = "1"

        result = self.run_release()

        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        state = self.state()
        self.assertEqual(state["release_creates"], 1)
        release_args = state["release_args"]
        self.assertEqual(
            release_args[release_args.index("--target") + 1],
            RELEASE_SHA,
        )

    def test_matching_release_rerun_is_idempotent(self) -> None:
        first = self.run_release()
        self.assertEqual(first.returncode, 0, first.stdout + first.stderr)

        second = self.run_release()

        self.assertEqual(second.returncode, 0, second.stdout + second.stderr)
        self.assertEqual(self.state()["release_creates"], 1)
        self.assertIn("idempotent", second.stdout)


if __name__ == "__main__":
    unittest.main()
