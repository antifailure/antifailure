"""Run AF_BIN=/absolute/path/to/af python3 tools/test_feature_paths.py.

Needs Linux Docker, Git, Node and the matching runner with Chromium installed.
Each case creates a fresh local project, web service and Postgres database.
"""

import json
import os
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path

TOOLS = Path(__file__).resolve().parent
RUNNER = TOOLS.parent / "runner/src/main.ts"


class FeaturePaths(unittest.TestCase):
    def exercise(self, scope, mode):
        with tempfile.TemporaryDirectory() as folder:
            home = Path(folder)
            project = home / "settings"
            shutil.copytree(TOOLS / "testdata/settings", project)

            def git(*args):
                subprocess.run(["git", *args], cwd=project, check=True)

            git("init", "-q", "-b", "main")
            profile = project / "profile.txt"
            profile.write_text("initial\n")
            git("add", ".")
            git("commit", "-qm", "Initial settings")
            git("switch", "-qc", "edit-profile-" + home.name)
            profile.write_text(mode + "\n")

            env = {
                "HOME": folder, "PATH": os.environ["PATH"], "AF_ARTIFACTS": "local",
                "PLAYWRIGHT_BROWSERS_PATH": os.getenv(
                    "PLAYWRIGHT_BROWSERS_PATH", str(Path.home() / ".cache/ms-playwright")
                ),
            }

            def af(*args):
                return subprocess.run([os.environ["AF_BIN"], *args], cwd=project,
                                      env=env, text=True, capture_output=True, timeout=300)

            try:
                flags = [] if scope == "change" else ["--scope", scope]
                run = af("test", "--runner", str(RUNNER), "--concurrency", "1",
                         "--attempts", "1", "-o", "json", *flags)
                self.assertEqual(run.returncode, 0 if mode == "online" else 8,
                                 run.stderr + run.stdout)
                logs = af("logs", "web", "--tail", "1000")
                self.assertEqual(logs.returncode, 0, logs.stderr)
                self.verify(json.loads(run.stdout), scope, mode, logs.stdout + logs.stderr)
            finally:
                down = af("down")
                self.assertEqual(down.returncode, 0, down.stderr)

    def verify(self, report, scope, mode, logs):
        self.assertEqual(report["scope"], scope)
        # Reports preserve declaration order, not actual browser order.
        tasks = sorted(report["results"], key=lambda task: task["startedAt"])
        profile = ["profile-confirm", "profile-recover"]
        if mode == "offline":
            profile.reverse()
        expected = ["profile-submit", *profile]
        writes = {"profile-persisted": mode == "online"}
        if scope != "feature:profile":
            expected.extend(["theme-submit", "theme-confirm", "theme-recover"])
            writes["theme-persisted"] = True
        self.assertEqual([task["workflow"] for task in tasks], expected)
        self.assertEqual({row["name"]: row["happened"] for row in report["mustHappen"]}, writes)
        self.assertEqual(tasks[0]["outcome"]["verdict"], "fail" if mode == "offline" else "pass")
        self.assertTrue(all(task["outcome"]["verdict"] == "pass" for task in tasks[1:]))

        # Count the actual page requests, not just the reported decision.
        self.assertEqual(logs.count("POST /profile/save HTTP"), 1)
        self.assertEqual(logs.count("POST /theme/save HTTP"), int(scope != "feature:profile"))
        gets = logs.count("GET /profile HTTP")
        traffic = (report.get("load") or {}).get("TotalSent", 0)
        if mode == "online" and scope != "feature:profile":
            self.assertGreater(traffic, 0)
            self.assertGreater(gets, 1)
        else:
            self.assertEqual(traffic, 0)
            self.assertEqual(gets, 1)
        if mode == "discard":
            self.assertIn("GET /profile/saved HTTP", logs)
            self.assertTrue(any("saved data" in step["why"] for step in report["decisions"]))

    def test_settings(self):
        for scope in ("feature:profile", "app", "change"):
            for mode in ("online", "offline", "discard"):
                with self.subTest(scope=scope, mode=mode):
                    self.exercise(scope, mode)


if __name__ == "__main__":
    unittest.main()
