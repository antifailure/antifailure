"""Run AF_BIN=/absolute/path/to/af python3 tools/test_feature_paths.py.

Needs Linux Docker, Git, Node and the matching runner with Chromium installed.
Each case creates a fresh local project, web service and Postgres database.
"""

import json
import os
import re
import shutil
import subprocess
import tempfile
import time
import unittest
from pathlib import Path

TOOLS = Path(__file__).resolve().parent
RUNNER = TOOLS.parent / "runner/src/main.ts"


class FeaturePaths(unittest.TestCase):
    def exercise(self, scope, mode):
        with tempfile.TemporaryDirectory() as folder:
            home = Path(folder)
            project = home / "settings"
            shutil.copytree(TOOLS / "internal/testdata/settings", project)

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

                def read_logs():
                    logs = af("logs", "web", "--tail", "1000")
                    self.assertEqual(logs.returncode, 0, logs.stderr)
                    return logs.stdout + logs.stderr

                report = json.loads(run.stdout)
                logs = read_logs()
                self.verify_redirects(report, mode, logs, read_logs)
                self.verify(report, scope, mode, logs)
            finally:
                down = af("down")
                self.assertEqual(down.returncode, 0, down.stderr)

    def verify_redirects(self, report, mode, logs, read_logs):
        for task in report["results"]:
            feature, _, action = task["workflow"].partition("-")
            if action != "submit":
                continue
            offline = feature == "profile" and mode == "offline"
            path = f"/{feature}/" + ("retry" if offline else "saved")
            status = 503 if offline else 200
            pattern = rf'GET {path} HTTP/\S+\s+{status}\b'
            browser = any(r["method"] == "GET" and r["path"] == path
                          for r in task.get("requests", []))
            logged = bool(re.search(pattern, logs))
            if browser and logged:
                continue
            # A second read diagnoses late logs, never replaces the first observation.
            time.sleep(1)
            later = bool(re.search(pattern, read_logs()))
            self.fail(f"{task['workflow']} {task['outcome']}: expected GET {path} "
                      f"({status}); browser request={browser}, service log={logged}, "
                      f"service log after 1s={later}; requests={task.get('requests')}; "
                      f"failed={task.get('evidence', {}).get('failed')}")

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
        self.verify_order(report, tasks, logs)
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

    def verify_order(self, report, tasks, logs):
        # Only the independent follow-ups use ?check=1. The redirect before
        # them tells us which page the browser visited and whether it failed.
        requests = re.findall(r"GET /(profile|theme)/(retry|saved)([?]check=1)? HTTP/\S+\s+(\d+)", logs)
        order = [(feature, view) for feature, view, check, _ in requests if check]
        reasons = [step for step in report["decisions"] if step["action"].startswith("Start task ")]
        independent = [(i, task) for i, task in enumerate(tasks, 1)
                       if not task["workflow"].endswith("-submit")]
        self.assertEqual(len(reasons), len(independent))
        self.assertEqual(len(order), len(independent))
        for (position, task), (feature, view), step in zip(independent, order, reasons):
            follow_up = "recover" if view == "retry" else "confirm"
            self.assertEqual(task["workflow"], f"{feature}-{follow_up}")
            number = report["results"].index(task) + 1
            self.assertEqual(step["action"], f"Start task {number} in position {position}")
            _, visited, _, status = next(r for r in requests if r[0] == feature and not r[2])
            if view != visited:
                rank, why = 4, "project order"
            elif status == "503":
                rank, why = 0, "server error"
            else:
                rank, why = 2, "visited"
            self.assertEqual(task["scheduling"], {"start": position, "rank": rank})
            self.assertIn(why, step["why"])

    def test_settings(self):
        for scope in ("feature:profile", "app", "change"):
            for mode in ("online", "offline", "discard"):
                with self.subTest(scope=scope, mode=mode):
                    self.exercise(scope, mode)


if __name__ == "__main__":
    unittest.main()
