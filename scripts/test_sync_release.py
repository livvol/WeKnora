#!/usr/bin/env python3
"""Failure-path tests for sync-release.py; no real Git commands are executed."""
import importlib.util
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest import mock


SPEC = importlib.util.spec_from_file_location(
    "sync_release", Path(__file__).with_name("sync-release.py")
)
sync_release = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(sync_release)


class SyncReleaseTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.old_cwd = os.getcwd()
        os.chdir(self.temp.name)
        Path(".git").mkdir()
        Path("VERSION").write_text("0.9.2\n", encoding="utf-8")
        wails = Path("cmd/desktop/wails.json")
        wails.parent.mkdir(parents=True)
        wails.write_text('{"productVersion": "0.9.2"}\n', encoding="utf-8")

    def tearDown(self):
        os.chdir(self.old_cwd)
        self.temp.cleanup()

    def run_script(self, fail_on=None, commit_needed=False):
        commands = []
        fail_on = tuple(fail_on or ())

        def fake_run(cmd, **kwargs):
            args = tuple(cmd[1:])
            commands.append(args)
            returncode = 1 if args == fail_on else 0
            stdout = ""
            if args == ("rev-parse", "--abbrev-ref", "HEAD"):
                stdout = "main\n"
            elif args == ("rev-parse", "-q", "--verify", "refs/tags/win-v0.9.2"):
                returncode = 1
            elif args[:3] == ("ls-remote", "--exit-code", "--tags"):
                returncode = 1
            elif args == ("diff", "--cached", "--quiet"):
                returncode = 1 if commit_needed else 0
            result = subprocess.CompletedProcess(cmd, returncode, stdout=stdout, stderr="")
            if returncode and kwargs.get("check"):
                raise subprocess.CalledProcessError(returncode, cmd)
            return result

        exit_code = None
        with mock.patch.object(sync_release.subprocess, "run", side_effect=fake_run):
            with mock.patch.object(sys, "argv", ["sync-release.py", "-y"]):
                try:
                    sync_release.main()
                except SystemExit as exc:
                    exit_code = exc.code
        return commands, exit_code

    def test_noop_version_completes_and_pushes_tag(self):
        commands, exit_code = self.run_script()
        self.assertIsNone(exit_code)
        self.assertNotIn(("commit", "-m", "chore: bump version to 0.9.2"), commands)
        self.assertIn(("push", "origin", "main"), commands)
        self.assertIn(("push", "origin", "win-v0.9.2"), commands)

    def test_fetch_failure_stops_before_merge(self):
        commands, exit_code = self.run_script(fail_on=("fetch", "upstream"))
        self.assertEqual(exit_code, 1)
        self.assertFalse(any(args and args[0] == "merge" for args in commands))

    def test_commit_failure_stops_before_push(self):
        commands, exit_code = self.run_script(
            fail_on=("commit", "-m", "chore: bump version to 0.9.2"),
            commit_needed=True,
        )
        self.assertEqual(exit_code, 1)
        self.assertFalse(any(args and args[0] == "push" for args in commands))

    def test_origin_fetch_failure_stops_before_push_or_tag(self):
        commands, exit_code = self.run_script(fail_on=("fetch", "origin", "main"))
        self.assertEqual(exit_code, 1)
        self.assertFalse(any(args and args[0] in ("push", "tag") for args in commands))

    def test_main_push_failure_never_pushes_tag(self):
        commands, exit_code = self.run_script(fail_on=("push", "origin", "main"))
        self.assertEqual(exit_code, 1)
        self.assertNotIn(("push", "origin", "win-v0.9.2"), commands)

    def test_tag_push_failure_is_not_reported_as_success(self):
        _, exit_code = self.run_script(fail_on=("push", "origin", "win-v0.9.2"))
        self.assertEqual(exit_code, 1)


if __name__ == "__main__":
    unittest.main()
