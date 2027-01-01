"""AF_BIN=/absolute/path/to/af python3 tools/test_stack_replay.py -v

Use one CLI and matching runner checkout. Browser cases need Linux Docker,
Node, runner dependencies and Playwright Chromium. The gateway needs none
of those: it runs local HTTP servers and SQLite, not Terraform.
"""

import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[1]


class StackReplay(unittest.TestCase):
    def exercise(self, source, feature, setting, healthy, broken):
        for scope in ("change", "feature:" + feature, "app"):
            with self.subTest(scope=scope), tempfile.TemporaryDirectory() as folder:
                home = Path(folder)
                project = home / source.name
                shutil.copytree(source, project)
                config = project / setting
                if feature == "order":
                    config.write_text("noworker")
                for args in (["init", "-qb", "main"], ["add", "."],
                             ["commit", "-qm", "Initial copy"], ["switch", "-qc", "candidate-" + home.name]):
                    subprocess.run(["git", *args], cwd=project, check=True)
                config.write_text(healthy)
                subprocess.run(["git", "commit", "-qam", "Change configuration"],
                               cwd=project, check=True)
                baseline = home / "healthy.json"
                failure = home / "failure.json"
                # The cloud scanner warns that it cannot inspect Terraform JSON.
                # The gateway still reads the deadline and exercises it over HTTP.
                normal = "warn" if feature == "gateway" and scope != "feature:gateway" else "pass"
                self.record(project, scope, baseline, normal)
                config.write_text(broken)
                self.record(project, scope, failure, "fail")
                before, after = [json.loads(p.read_text()) for p in (baseline, failure)]
                for trace in (before, after):
                    self.assertEqual(trace["scope"], hashlib.sha256(scope.encode()).hexdigest())
                if feature == "gateway":
                    self.gateway(scope, before, after)
                else:
                    self.receipts(before, after)
                self.check_normal_run(project, scope, after)

                # Matching a failure must not turn it into a successful run.
                self.compare(project, scope, failure, "fail")
                changed = self.compare(project, scope, baseline, "fail", different=True)
                self.assertIn("follow-up" if feature == "gateway" else "expected single, got duplicate",
                              changed["firstDifference"])
                config.write_text(healthy)
                self.compare(project, scope, baseline, normal)
                print(source.name, scope, changed["firstDifference"], "-> restored", flush=True)

    def af(self, project, *args):
        env = dict(HOME=str(project.parent), PATH=os.environ["PATH"], AF_ARTIFACTS="local",
                   PLAYWRIGHT_BROWSERS_PATH=os.getenv(
                       "PLAYWRIGHT_BROWSERS_PATH", str(Path.home() / ".cache/ms-playwright")))
        command = [os.environ["AF_BIN"], *args]
        if args[0] == "test" and project.name == "receipts":
            command.extend(["--runner", str(ROOT / "runner/src/main.ts")])
        return subprocess.run(command, cwd=project, env=env, capture_output=True,
                              text=True, timeout=300)

    def run_test(self, project, scope, *extra):
        return self.af(project, "test", "--scope", scope, "--attempts", "1",
                       "--concurrency", "1", "-o", "json", *extra)

    def check_normal_run(self, project, scope, failure):
        # Saving decisions must not change the actions or the reasons for them.
        try:
            run = self.run_test(project, scope)
            self.assertEqual(run.returncode, 8, run.stderr + run.stdout)
            report = json.loads(run.stdout)
            self.assertEqual(report["scope"], scope)
            names = {c["name"] for c in report["checks"]}
            actual = []
            for step in report["decisions"]:
                name, separator, action = step["action"].partition(": ")
                if not separator or name not in names:
                    continue
                if not failure["browser"]:
                    name = hashlib.sha256(name.encode()).hexdigest()
                actual.append(dict(step, action=name + separator + action))
            expected = [step for step in failure["follow"] if ": " in step["action"]]
            self.assertTrue(expected)
            self.assertEqual(actual, expected)
        finally:
            if project.name == "receipts":
                self.af(project, "down").check_returncode()

    def invoke(self, project, scope, flag, path, verdict, comparison):
        run = self.run_test(project, scope, flag, str(path))
        self.assertEqual(run.returncode, 8 if verdict == "fail" else 0, run.stderr + run.stdout)
        report = json.loads(run.stdout)
        self.assertEqual(report["verdict"], verdict, report)
        self.assertEqual(report["comparison"], comparison, report)
        return report

    def record(self, project, scope, path, verdict):
        self.invoke(project, scope, "--save-decisions", path, verdict, "Saved decisions")

    def compare(self, project, scope, path, verdict, different=False):
        return self.invoke(project, scope, "--replay-decisions", path, verdict,
                           "different" if different else "Decisions match")

    def gateway(self, scope, before, after):
        self.assertTrue(all(c.endswith(" pass 0") for c in before["checks"]))
        for trace in (before, after):
            self.assertFalse(trace["browser"])
            self.assertEqual(len(trace["checks"]), 1 if scope == "feature:gateway" else 5)
        self.assertFalse(any(step["action"].endswith("inspect-write / retry")
                             for step in before["follow"]))
        self.assertTrue(any("timeout, no-row" in step["why"] for step in after["follow"]))
        self.assertTrue(any("committed, late. Next retry" in step["why"] for step in after["follow"]))
        retry, = [step for step in after["follow"]
                  if step["action"].endswith("submit / inspect-write / retry")]
        self.assertIn("accepted", retry["why"])
        self.assertTrue(any(step["action"].endswith("retry / inspect-worker")
                            and "duplicate (fail)" in step["why"] for step in after["follow"]))

    def receipts(self, before, after):
        self.assertTrue(before["browser"])
        self.assertEqual(before["browser"], after["browser"])
        self.assertEqual(before["writes"], after["writes"])
        write, = before["writes"]
        self.assertTrue(write["settled"])
        self.assertNotEqual(write["before"], write["observed"])
        for trace, count in ((before, 1), (after, 2)):
            self.assertTrue(any("job=" + str(count) + ", posts=1, retries=0, rows=1" in step["why"]
                                for step in trace["follow"]))
            self.assertTrue(any("direct PostgreSQL" in step["why"]
                                and "pending=0 delivered=1" in step["why"] for step in trace["follow"]))

    def test_migration_replay(self):
        for scope in ("change", "app"):
            with self.subTest(scope=scope), tempfile.TemporaryDirectory() as folder:
                home = Path(folder)
                project = home / "receipts"
                shutil.copytree(ROOT / "tools/internal/testdata/receipts", project)
                manifest = project / "antifailure.yaml"
                manifest.write_text(manifest.read_text().replace(
                    "version: 17}", "version: 17, migrations: {dir: migrations}}"))
                for args in (["init", "-qb", "main"], ["add", "."], ["commit", "-qm", "Orders"],
                             ["switch", "-qc", "candidate-" + home.name]):
                    subprocess.run(["git", *args], cwd=project, check=True)
                migration = project / "migrations/001.sql"
                migration.parent.mkdir()
                healthy = "CREATE TABLE synthetic_event (id int);\n"
                migration.write_text(healthy)
                subprocess.run(["git", "add", "."], cwd=project, check=True)
                subprocess.run(["git", "commit", "-qm", "Add table"], cwd=project, check=True)
                saved = home / "healthy.json"
                self.record(project, scope, saved, "pass")
                self.assertIn("completed", json.loads(saved.read_text())["migration"])
                migration.write_text(healthy + "SELECT 1/0;\n")
                changed = self.compare(project, scope, saved, "fail", different=True)
                self.assertIn("migration rehearsal", changed["firstDifference"])
                migration.write_text(healthy)
                self.compare(project, scope, saved, "pass")

    def test_feature_migration(self):
        with tempfile.TemporaryDirectory() as folder:
            home = Path(folder)
            project = home / "receipts"
            shutil.copytree(ROOT / "tools/internal/testdata/receipts", project)
            manifest = project / "antifailure.yaml"
            source = manifest.read_text()
            delivery = source[source.index("  - name: order-delivery"):source.index("policy:")]
            manifest.write_text(source.split("personas:")[0].replace(
                "version: 17}", "version: 17, migrations: {dir: migrations}}") +
                "checks:\n" + delivery + "  - {name: docs-format, command: grep, args: [Orders, README.md]}\n"
                "ui: {enabled: false}\n")
            (project / "README.md").write_text("Orders\n")
            for args in (["init", "-qb", "main"], ["add", "."], ["commit", "-qm", "Base"],
                         ["switch", "-qc", "candidate-" + home.name]):
                subprocess.run(["git", *args], cwd=project, check=True)
            migration = project / "migrations/001.sql"
            migration.parent.mkdir()
            healthy = "CREATE TABLE IF NOT EXISTS orders(id integer primary key, recipient text);"
            migration.write_text(healthy)
            # Bootstrap the copy from the working schema. The worker reads
            # orders.recipient, but cannot tell whether a fresh install works.
            app = project / "app.py"
            app.write_text(app.read_text().replace(
                "create table if not exists orders(id integer primary key, recipient text);",
                migration.read_text()).replace("        HTTPServer(",
                """        sql("insert into orders values(37, 'synthetic-target'); insert into pending values(37)")
        HTTPServer("""))
            subprocess.run(["git", "add", "."], cwd=project, check=True)
            subprocess.run(["git", "commit", "-qm", "Create orders"], cwd=project, check=True)
            scope = "feature:order"
            good, bad = home / "good.json", home / "bad.json"
            self.record(project, scope, good, "pass")
            self.assertIn("completed", json.loads(good.read_text())["migration"])
            migration.write_text(healthy.replace("recipient text", "recipient text NOT INVALID"))
            control = self.run_test(project, "feature:docs")
            self.assertEqual(control.returncode, 0, control.stdout + control.stderr)
            docs = json.loads(control.stdout)
            self.assertFalse(docs["started"])
            self.assertEqual([c["name"] for c in docs["checks"]], ["docs-format"])
            try:
                run = self.run_test(project, scope)
                self.assertEqual(run.returncode, 8, run.stdout + run.stderr)
                result = json.loads(run.stdout)
                self.assertEqual([c["name"] for c in result["checks"]], ["order-delivery"])
                self.assertEqual(result["checks"][0]["verdict"], "pass")
                self.assertIn("migration_failed", [f["rule"] for f in result["findings"]])
            finally:
                self.af(project, "down").check_returncode()
            self.record(project, scope, bad, "fail")
            self.assertEqual(json.loads(bad.read_text())["migration"], "failed")
            self.assertIn("notification=matched", bad.read_text())
            changed = self.compare(project, scope, good, "fail", different=True)
            self.assertIn("migration rehearsal", changed["firstDifference"])
            self.compare(project, scope, bad, "fail")
            migration.write_text(healthy)
            self.compare(project, scope, good, "pass")
            # Without the column supplied by the migration, the delivery
            # check itself cannot verify the recipient.
            app.write_text(app.read_text().replace("        HTTPServer(",
                '        sql("alter table orders drop column recipient")\n        HTTPServer('))
            missing = self.run_test(project, scope, "--save-decisions", str(home / "missing.json"))
            self.assertEqual(missing.returncode, 9, missing.stdout + missing.stderr)
            self.assertEqual(json.loads(missing.stdout)["verdict"], "blocked")
            self.assertIn("notification=unverified", (home / "missing.json").read_text())

    def test_notification_target(self):
        with tempfile.TemporaryDirectory() as folder:
            home = Path(folder)
            project = home / "receipts"
            shutil.copytree(ROOT / "tools/internal/testdata/receipts", project)
            app = project / "app.py"
            # Deliberately keep a global count and the same view across all runs.
            healthy = app.read_text().replace("notifications where id=o.id", "notifications")
            app.write_text(healthy)
            for args in (["init", "-qb", "main"], ["add", "."], ["commit", "-qm", "Synthetic orders"],
                         ["switch", "-qc", "candidate-" + home.name]):
                subprocess.run(["git", *args], cwd=project, check=True)
            baseline = home / "healthy.json"
            self.record(project, "app", baseline, "pass")
            for target, label in (("81, recipient", "wrong order"),
                                  ("id, 'synthetic-other'", "wrong recipient"),
                                  ("id, null", "unverified")):
                app.write_text(healthy.replace("select id, recipient from claimed",
                                               f"select {target} from claimed"))
                try:
                    run = self.run_test(project, "app")
                    self.assertEqual(run.returncode, 9 if label == "unverified" else 8)
                    self.assertIn("single, job=1, posts=1, retries=0, rows=1", run.stdout)
                    self.assertIn("pending=0 delivered=1", run.stdout)
                    self.assertIn("notification=" + label, run.stdout)
                finally:
                    self.af(project, "down").check_returncode()
                replay = self.run_test(project, "app", "--replay-decisions", str(baseline))
                self.assertEqual(replay.returncode, 8)
                report = json.loads(replay.stdout)
                self.assertEqual(report["verdict"], "blocked" if label == "unverified" else "fail")
                self.assertIn("expected matched, got " + label, report["firstDifference"])
                for output in (run.stdout, run.stderr, replay.stdout, replay.stderr, baseline.read_text()):
                    self.assertFalse("synthetic-" in output, "recipient key in output")
                print("One notification:", label, report["verdict"], flush=True)
            app.write_text(healthy)
            self.compare(project, "app", baseline, "pass")
            print("Restored: decisions match, pass", flush=True)

    def test_worker_without_tasks(self):
        for scope in ("change", "feature:order", "app"):
            with self.subTest(scope=scope), tempfile.TemporaryDirectory() as folder:
                home = Path(folder)
                project = home / "receipts"
                shutil.copytree(ROOT / "tools/internal/testdata/receipts", project)
                manifest = project / "antifailure.yaml"
                source = manifest.read_text()
                delivery = source[source.index("  - name: order-delivery"):source.index("policy:")]
                manifest.write_text(source.split("personas:")[0] + "checks:\n" + delivery +
                                    "ui: {enabled: false}\n")
                app = project / "app.py"
                original = app.read_text()
                for args in (["init", "-qb", "main"], ["add", "."], ["commit", "-qm", "Orders"],
                             ["switch", "-qc", "candidate-" + home.name]):
                    subprocess.run(["git", *args], cwd=project, check=True)
                # Seed one order at startup. Only the engine can run the consumer.
                healthy = original.replace("        HTTPServer(",
                    """        sql("insert into orders values(37, 'synthetic-target'); insert into pending values(37)")
        HTTPServer(""")
                app.write_text(healthy)
                baseline = home / "healthy.json"
                self.record(project, scope, baseline, "pass")
                good = json.loads(baseline.read_text())
                self.assertFalse(good["browser"])
                self.assertIn("notification=matched", baseline.read_text())
                self.compare(project, scope, baseline, "pass")
                for target, label, verdict in (("id, 'synthetic-other'", "wrong recipient", "fail"),
                                               ("id, null", "unverified", "blocked")):
                    app.write_text(healthy.replace("select id, recipient from claimed",
                                                   f"select {target} from claimed"))
                    broken = home / (verdict + ".json")
                    saved = self.run_test(project, scope, "--save-decisions", str(broken))
                    self.assertEqual(saved.returncode, 8 if verdict == "fail" else 9, saved.stdout + saved.stderr)
                    self.assertEqual(json.loads(saved.stdout)["verdict"], verdict)
                    steps = json.loads(broken.read_text())["follow"]
                    actions = [step["action"] for step in steps]
                    self.assertIn("pending=0 delivered=1", broken.read_text())
                    self.assertNotIn("synthetic-", broken.read_text())
                    if scope == "app":
                        self.assertIn("Rehearse migrations", actions)
                        self.assertEqual(json.loads(broken.read_text())["migration"], "none")
                        try:
                            ordinary = self.run_test(project, scope)
                            self.assertEqual(ordinary.returncode, saved.returncode)
                            phases = [step["phase"] for step in json.loads(ordinary.stdout)["phases"]]
                            self.assertIn("db-insights", phases)
                            self.assertNotIn("query-statistics", phases)
                        finally:
                            self.af(project, "down").check_returncode()
                    else:
                        self.assertIn("Read query statistics after command checks", actions)
                    self.assertEqual("Skip the optional traffic comparison" in actions, scope != "feature:order")
                    replay = self.run_test(project, scope, "--replay-decisions", str(baseline))
                    self.assertEqual(replay.returncode, 8, replay.stdout + replay.stderr)
                    report = json.loads(replay.stdout)
                    self.assertEqual(report["verdict"], verdict)
                    self.assertIn("expected matched, got " + label, report["firstDifference"])
                    print(scope, report["firstDifference"], verdict, actions, flush=True)
                app.write_text(healthy)
                self.compare(project, scope, baseline, "pass")

    def test_no_ui(self):
        self.exercise(ROOT / "examples/stack-journeys", "gateway", "gateway.auto.tfvars.json",
                      '{"timeout_ms": 900}', '{"timeout_ms": 15}')

    def test_browser_worker(self):
        self.exercise(ROOT / "tools/internal/testdata/receipts", "order", "mode", "working", "duplicate")


if __name__ == "__main__":
    unittest.main()
