"""Smoke tests for manual Linux upload + existing rolling publisher entrypoint."""
import io
import os
from pathlib import Path
import shutil
import subprocess
import tarfile
import tempfile
import unittest

REPO = Path(__file__).resolve().parent.parent
PUBLISH = REPO / "publish"


@unittest.skipUnless(os.name == "posix" and shutil.which("bash"), "Linux Bash required")
class DeployLocalTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory(prefix="deploy-local-")
        self.addCleanup(self.temp.cleanup)
        self.work = Path(self.temp.name)
        self.root = self.work / "target"
        self.root.mkdir()
        self.uploads = self.work / "uploads"
        self.uploads.mkdir()
        self.archive = self.uploads / "middle-platform-manual-linux-amd64.tar.gz"
        self.scripts = self.work / "publish"
        self.scripts.mkdir()
        shutil.copy2(PUBLISH / "deploy-local.sh", self.scripts / "deploy-local.sh")
        self.args_file = self.work / "args.txt"

    def package(self):
        with tarfile.open(self.archive, "w:gz") as out:
            data = b"#!/bin/sh\nexit 0\n"
            entry = tarfile.TarInfo("bin/sdk-core")
            entry.mode = 0o755
            entry.size = len(data)
            out.addfile(entry, io.BytesIO(data))
            sql = b"DO NOT EXECUTE"
            entry = tarfile.TarInfo("sql/config_center/schema.sql")
            entry.size = len(sql)
            out.addfile(entry, io.BytesIO(sql))

    def mock_remote(self):
        (self.scripts / "publish-remote.sh").write_text("""#!/usr/bin/env bash
set -euo pipefail
[[ $# -eq 6 ]] || exit 11
[[ -f "$2" ]] || exit 12
[[ "$3" == "$(sha256sum "$2" | cut -d' ' -f1)" ]] || exit 13
printf '%s\\n' "$@" > "$TEST_ARGS"
[[ "${MOCK_FAILURE:-0}" == 0 ]] || exit 23
""", encoding="utf-8")

    def invoke(self, *args, failure=False):
        return subprocess.run(
            ["bash", str(self.scripts / "deploy-local.sh"), str(self.archive),
             "--root", str(self.root), *args],
            env={**os.environ, "TEST_ARGS": str(self.args_file),
                 "MOCK_FAILURE": "1" if failure else "0"},
            text=True, capture_output=True,
        )

    def assert_no_stage(self):
        self.assertEqual(list(self.root.glob(".publish-*")), [])

    def test_real_remote_installs_package_without_restart(self):
        self.package()
        shutil.copy2(PUBLISH / "publish-remote.sh", self.scripts / "publish-remote.sh")
        result = self.invoke("--service", "sdk-core", "--skip-restart")
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertEqual((self.root / "bin/sdk-core").read_bytes(), b"#!/bin/sh\nexit 0\n")
        self.assertTrue((self.root / "packages" / self.archive.name).exists())
        self.assertTrue(self.archive.exists())
        self.assertIn("SQL was NOT executed", result.stdout)
        self.assert_no_stage()

    def test_restart_defaults_to_all_and_uses_auto_plan(self):
        self.package()
        self.mock_remote()
        result = self.invoke()
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        root, staged, digest, restart, service, plan = self.args_file.read_text().splitlines()
        self.assertEqual(root, str(self.root))
        self.assertEqual(restart, "1")
        self.assertEqual(service, "all")
        self.assertEqual(plan, "auto")
        self.assertEqual(len(digest), 64)
        self.assertIn("/.publish-", staged)
        self.assertTrue(self.archive.exists())
        self.assert_no_stage()

    def test_selected_service_and_skip_restart(self):
        self.package()
        self.mock_remote()
        result = self.invoke("--service", "sdk-service", "--skip-restart")
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertEqual(self.args_file.read_text().splitlines()[3:], ["0", "sdk-service", "auto"])
        self.assert_no_stage()

    def test_admin_never_restarts(self):
        self.package()
        self.mock_remote()
        result = self.invoke("--service", "admin")
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertEqual(self.args_file.read_text().splitlines()[3:], ["0", "admin", "auto"])

    def test_remote_failure_preserves_original_upload(self):
        self.package()
        self.mock_remote()
        result = self.invoke(failure=True)
        self.assertEqual(result.returncode, 23)
        self.assertTrue(self.archive.exists())
        self.assert_no_stage()

    def test_rejects_invalid_selector_without_staging(self):
        self.package()
        self.mock_remote()
        result = self.invoke("--service", "not-a-service")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("Unsupported service", result.stderr)
        self.assert_no_stage()

    def test_rejects_wrong_archive_name(self):
        self.archive.write_bytes(b"not a release")
        self.mock_remote()
        renamed = self.uploads / "anything.tar.gz"
        self.archive.rename(renamed)
        self.archive = renamed
        result = self.invoke()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("Invalid archive name", result.stderr)
        self.assert_no_stage()

    def test_rejects_symlinked_archive(self):
        self.package()
        self.mock_remote()
        target = self.uploads / "middle-platform-link-linux-amd64.tar.gz"
        target.symlink_to(self.archive)
        self.archive = target
        result = self.invoke()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("non-symlink", result.stderr)
        self.assert_no_stage()

    def test_env_manifest_passed_to_remote(self):
        self.package()
        envs_dir = self.scripts / "envs"
        envs_dir.mkdir()
        shutil.copy2(PUBLISH / "envs/intranet.json", envs_dir / "intranet.json")
        (self.scripts / "publish-remote.sh").write_text("""#!/usr/bin/env bash
set -euo pipefail
[[ $# -eq 7 ]] || exit 11
[[ -f "$7" ]] || exit 14
printf '%s\\n' "$@" > "$TEST_ARGS"
""", encoding="utf-8")
        result = self.invoke("--env", "intranet")
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        lines = self.args_file.read_text().splitlines()
        self.assertEqual(len(lines), 7)
        self.assertTrue(lines[6].endswith("/env.json"))
        self.assertNoStage = self.assert_no_stage()

    def test_analytics_web_never_restarts(self):
        self.package()
        self.mock_remote()
        result = self.invoke("--service", "analytics-web")
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertEqual(self.args_file.read_text().splitlines()[3:], ["0", "analytics-web", "auto"])


if __name__ == "__main__":
    unittest.main(verbosity=2)
