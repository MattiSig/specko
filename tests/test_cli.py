"""Integration tests with real Git repositories and an isolated user identity."""
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest


class Companion(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.app = self.root / "app"
        self.app.mkdir()
        self.remote = self.root / "shared.git"
        self.env = {k: v for k, v in os.environ.items() if not k.startswith("GIT_")}
        self.env.update(
            PYTHONPATH=str(Path(__file__).resolve().parents[1]),
            GIT_CONFIG_GLOBAL=os.devnull, GIT_CONFIG_NOSYSTEM="1",
            GIT_AUTHOR_NAME="Tester", GIT_COMMITTER_NAME="Tester",
            GIT_AUTHOR_EMAIL="test@example.org", GIT_COMMITTER_EMAIL="test@example.org",
        )
        self.git("init", "-b", "main")
        self.git("commit", "--allow-empty", "-m", "base")
        self.base = self.git("rev-parse", "HEAD")
        self.git("init", "--bare", "-b", "main", self.remote)
        self.cli("init", "--remote", self.remote)
        self.note = self.app / ".specko/spec.md"
        self.note.write_text("original\n")
        self.cli("checkpoint", "-m", "first")

    def call(self, *args, fail=False):
        result = subprocess.run(args, cwd=self.app, env=self.env,
                                text=True, capture_output=True)
        self.assertEqual(bool(result.returncode), fail, result.stderr + result.stdout)
        return (result.stderr if fail else result.stdout).strip()

    def git(self, *args):
        return self.call("git", *args)

    def cli(self, *args, **kwargs):
        return self.call(sys.executable, "-m", "specko", *args, **kwargs)

    def test_isolation_and_correction(self):
        self.cli("init", fail=True)
        self.note.write_text("correction")
        self.cli("checkpoint", "-m", "fix wording")
        self.assertEqual(self.cli("show", "HEAD", "spec.md"), "correction")
        self.assertEqual(self.git("rev-parse", "HEAD"), self.base)
        self.assertEqual(self.git("status", "--porcelain"), "")
        self.git("commit", "--allow-empty", "-m", "new code")
        self.assertIn("No exact", self.cli("show", fail=True))

    def test_dirty_and_branch_switch(self):
        self.git("switch", "-c", "feature/demo")
        self.cli("checkpoint", "-m", "wrong", fail=True)
        self.cli("switch", "--from", "main")
        self.note.write_text("draft")
        self.git("switch", "main")
        self.cli("switch", fail=True)
        self.assertEqual(self.note.read_text(), "draft")
        self.git("switch", "feature/demo")
        self.cli("checkpoint", "-m", "draft")
        self.git("switch", "main")
        self.cli("switch")
        self.assertEqual(self.note.read_text(), "original\n")

    def test_two_writers(self):
        self.cli("sync")
        first = self.app
        second = self.root / "second"
        self.git("clone", first, second)
        self.app = second
        self.cli("init", "--remote", self.remote)
        self.assertEqual(self.cli("show"), "spec.md")
        self.app = first
        self.note.write_text("first update")
        self.cli("checkpoint", "-m", "first update")
        self.cli("sync")
        self.app = second
        self.cli("sync")
        other = second / ".specko/spec.md"
        self.assertEqual(other.read_text(), "first update")
        other.write_text("other")
        self.cli("checkpoint", "-m", "diverge")
        self.app = first
        self.note.write_text("mine")
        self.cli("checkpoint", "-m", "mine")
        self.cli("sync")
        self.app = second
        self.cli("sync", fail=True)
        self.assertEqual(other.read_text(), "other")
        self.assertEqual(self.git("--git-dir", self.remote, "show", "main:spec.md"), "mine")

    def test_deploy_repeat_and_rollback(self):
        def deploy(rev):
            self.cli("deploy", rev, "--env", "production")
            return self.git("--git-dir", self.remote, "rev-parse", "specko-env/production")
        self.cli("deploy", "HEAD", "--env", "production", fail=True)
        self.cli("sync")
        first = deploy(self.base)
        self.assertEqual(first, deploy(self.base))
        self.git("commit", "--allow-empty", "-m", "new")
        self.cli("deploy", "HEAD", "--env", "production", fail=True)
        self.note.write_text("new")
        self.cli("checkpoint", "-m", "new")
        self.assertIn("+new", self.cli("diff", self.base))
        self.cli("sync")
        second = deploy("HEAD")
        rollback = deploy(self.base)
        self.assertEqual(self.git("-C", ".specko", "rev-parse", rollback + "^"), second)
        self.assertEqual(self.git("-C", ".specko", "show", rollback + ":spec.md"), "original")

    def test_local_worktree(self):
        second = self.root / "worktree"
        self.git("worktree", "add", "-b", "local", second)
        self.app = second
        self.cli("init")
        (second / ".specko/test.md").write_text("only here")
        self.cli("checkpoint", "-m", "local")
        self.cli("deploy", "HEAD", "--env", "staging")
        self.assertEqual(self.cli("show"), "test.md")
        self.assertEqual(self.git("status", "--porcelain"), "")
        self.assertEqual(self.note.read_text(), "original\n")

    def test_feature_branch_sync_and_review(self):
        self.cli("sync")
        self.git("switch", "-c", "expiry")
        self.cli("switch", "--from", "main")
        self.git("commit", "--allow-empty", "-m", "implement")
        self.note.write_text("24 hours")
        self.cli("checkpoint", "-m", "expiry")
        self.cli("sync")
        self.git("switch", "main")
        self.cli("switch")
        self.git("merge", "--no-ff", "-m", "integrate", "expiry")
        self.git("-C", ".specko", "merge", "--no-ff", "-m", "review", "expiry")
        self.cli("show", fail=True)
        self.cli("checkpoint", "-m", "integrated")
        self.assertEqual(self.cli("show", "HEAD", "spec.md"), "24 hours")
        self.cli("sync")

    def test_no_capture_during_unresolved_merge(self):
        self.git("-C", ".specko", "switch", "-c", "other")
        self.note.write_text("other")
        self.git("-C", ".specko", "commit", "-am", "other")
        self.git("-C", ".specko", "switch", "main")
        self.note.write_text("local")
        self.cli("checkpoint", "-m", "local")
        self.call("git", "-C", ".specko", "merge", "other", fail=True)
        self.cli("checkpoint", "-m", "unresolved", fail=True)
        self.assertTrue(self.git("-C", ".specko", "ls-files", "-u"))
