import os
import subprocess
import tempfile
import unittest
from pathlib import Path


ROOT = Path(__file__).resolve().parents[2]


class InstallGolangciLintTest(unittest.TestCase):
    def test_rejects_an_archive_with_the_wrong_checksum(self) -> None:
        with tempfile.TemporaryDirectory() as temp:
            temp_path = Path(temp)
            fake_archive = temp_path / "archive"
            fake_archive.write_bytes(b"not the released archive")
            fake_bin = temp_path / "bin"
            fake_bin.mkdir()
            fake_curl = fake_bin / "curl"
            fake_curl.write_text(
                "#!/bin/sh\n"
                'destination=""\n'
                'for argument in "$@"; do destination="$argument"; done\n'
                'cp "$FAKE_ARCHIVE" "$destination"\n'
            )
            fake_curl.chmod(0o755)
            env = os.environ.copy()
            env.update(
                {
                    "PATH": f"{fake_bin}{os.pathsep}{env['PATH']}",
                    "BIN_DIR": str(temp_path / "installed"),
                    "FAKE_ARCHIVE": str(fake_archive),
                    "TMPDIR": str(temp_path),
                }
            )

            result = subprocess.run(
                [str(ROOT / "scripts" / "install-golangci-lint.sh")],
                cwd=ROOT,
                env=env,
                text=True,
                capture_output=True,
            )

            self.assertNotEqual(result.returncode, 0)
            self.assertIn("checksum mismatch", result.stderr)
            self.assertFalse((temp_path / "installed" / "golangci-lint").exists())


if __name__ == "__main__":
    unittest.main()
