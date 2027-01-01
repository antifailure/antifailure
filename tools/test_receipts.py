"""From the combined repository run AF_BIN=/absolute/path/to/af python3 tools/test_receipts.py."""
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile

runner = Path.cwd() / "runner/src/main.ts"
with tempfile.TemporaryDirectory() as directory:
    root = Path(directory)
    project = root / "receipts"
    shutil.copytree(Path(__file__).parent / "internal/testdata/receipts", project)
    mode = project / "mode"
    mode.write_text("working")
    for args in [["init", "-qb", "main"], ["add", "."], ["commit", "-qm", "Synthetic orders"], ["switch", "-qc", "check-receipts"]]:
        subprocess.run(["git", *args], cwd=project, check=True)
    env = dict(PATH=os.environ["PATH"], HOME=directory, AF_ARTIFACTS="local",
               PLAYWRIGHT_BROWSERS_PATH=str(Path.home()/".cache/ms-playwright"))
    # Exercise default attempts on a configuration-only change.
    (project / "timeout-ms").write_text("15")
    subprocess.run(["git", "commit", "-qam", "Shorten only the deadline"], cwd=project, check=True)
    for entry in ("test", "ci"):
        command = [os.environ["AF_BIN"], entry, "--runner", str(runner), "-o", "json"]
        try:
            result = subprocess.run(command, cwd=project, env=env, text=True, capture_output=True, timeout=300)
        finally:
            if entry == "test":
                subprocess.run([os.environ["AF_BIN"], "down"], cwd=project, env=env, check=True)
        print(entry, result.returncode, result.stderr[-350:], flush=True)
        assert result.returncode == 8, result.stdout[:500]
        assert "duplicate, job=2, posts=2, retries=1, rows=1" in result.stdout, result.stdout[:1000]
    app = project / "app.py"
    original = app.read_text()
    manifest = project / "antifailure.yaml"
    config = manifest.read_text()
    for case, record, save, expected in [
        ("blind","blind",True,9),
        ("noworker","absent",True,8), ("noworker","absent",False,8),
        ("short","timeout",True,8), ("short","timeout",False,8),
        ("working","timeout",False,8),
        ("working","one",True,0), ("working","one",False,0),
        ("nested","wrapper",True,0), ("nested-global","wrapper",False,8),
        ("exit17","failed",True,8), ("committed17","failed",False,8),
        ("blind17","blind-worker",True,8), ("blind-commit17","blind-worker",False,8),
        ("exit127","started",True,8), ("noexe","missing-program",True,9),
        ("global","one",False,8), ("divert","one",False,8),
        ("noworker","one",False,8),
        ("duplicate","one",False,8), ("missing","one",False,8),
        ("duplicate","two",True,8), ("duplicate","two",False,8),
        ("missing","zero",True,8), ("working","one",False,0)
    ]:
        # Keep the browser and adapter observations identical while changing
        # only the recipient or the scope of the configured delivery view.
        source_code = original
        manifest.write_text(config.replace("command: python3\n    args: [/app/app.py, --af-follow-notification",
                                           "command: absent-worker\n    args: [/app/app.py, --af-follow-notification")
                            if case == "noexe" else config)
        if case in ("exit17", "exit127"):
            source_code = original.replace("slot = int(sys.argv[2])", f"sys.exit({case[4:]})")
        if case == "committed17":
            source_code = original.replace("    elif len(sys.argv) == 1:", "        sys.exit(17)\n    elif len(sys.argv) == 1:")
        if case in ("blind17", "blind-commit17"):
            # The view can still count rows after recipient proof becomes unreadable.
            failure = 'sql("alter table notifications drop column recipient"); sys.exit(17)'
            if case == "blind17":
                source_code = original.replace("slot = int(sys.argv[2])", failure)
            else:
                source_code = original.replace("    elif len(sys.argv) == 1:", f"        {failure}\n    elif len(sys.argv) == 1:")
        if case in ("global", "divert", "nested-global"):
            source_code = original.replace("notifications select id, recipient", "notifications select 81, recipient")
        if case.startswith("nested"):
            source_code = source_code.replace("view af_delivery_state", "view inner_delivery").replace(
                "from orders o where id=37", "from orders o where id=37; create or replace view af_delivery_state as select * from inner_delivery")
        if case in ("global", "nested-global"):
            source_code = source_code.replace("notifications where id=o.id", "notifications")
        app.write_text(source_code)
        mode.write_text("working" if case not in ("blind", "noworker", "duplicate", "missing") else case)
        (project / "timeout-ms").write_text("15" if case == "short" else "1000")
        path = root / record
        command = [os.environ["AF_BIN"], "test", "--runner", str(runner), "--scope", "app",
                   "--attempts", "1", "--concurrency", "1", "-o", "json",
                   "--save-decisions" if save else "--replay-decisions", str(path)]
        result = subprocess.run(command, cwd=project, env=env, text=True, capture_output=True, timeout=300)
        print(case, record, result.returncode, result.stdout[:500], result.stderr[-350:], flush=True)
        source = json.loads(result.stdout)["evidenceSource"]
        assert "adapter-reported effects" in source and "direct database" in source, source
        if save:
            data = json.loads(path.read_text())
            assert data["version"] == 2 and data["browser"] == data["observedBrowser"]
            if case == "blind":
                assert data["verdict"] == "blocked"
            steps = [s for s in data["follow"] if s["action"].startswith("order-receipt:")]
            delivery = [s for s in data["follow"] if s["action"].startswith("order-delivery:")]
            print(data["state"], steps, delivery, flush=True)
            if case in ("exit17", "exit127"):
                assert data["verdict"] == "fail" and f"status {case[4:]}" in delivery[-1]["why"]
                assert "pending=1 delivered=0" in delivery[-1]["why"]
            if case == "noexe":
                assert data["verdict"] == "blocked"
            if case in ("working", "short"):
                count = 2 if case == "short" else 1
                assert [s["action"] for s in delivery] == ["order-delivery: deliver"] * count + ["order-delivery: inspect-worker"]
                assert f"pending={count} delivered=0" in delivery[0]["why"]
                assert f"pending=0 delivered={count}" in delivery[-1]["why"]
                assert "duplicate delivery" in delivery[-1]["why"] if count == 2 else "(pass)" in delivery[-1]["why"]
                assert "direct PostgreSQL" in delivery[-1]["why"]
                assert "view=" in delivery[-1]["why"] and "SELECT " not in delivery[-1]["why"]
                assert "slot=37" not in path.read_text()
            if case == "short":
                assert any("POST 504" in event for event in data["browser"]), data["browser"]
                assert "no-row" in steps[0]["why"] and "committed" in steps[0]["why"]
                assert steps[1]["action"].endswith("retry")
                assert "duplicate, job=2, posts=2, retries=1, rows=1" in steps[2]["why"]
            else:
                replies = [" ".join(e.split()[1:3]) for e in data["observedBrowser"] if e.startswith("reply ")]
                print("Browser responses", replies, flush=True)
                assert replies == ["GET 200", "POST 303", "GET 200"], replies
                if case == "noworker":
                    assert "missing, job=0, posts=1, retries=0, rows=1 (fail)" in steps[1]["why"]
                    assert data["verdict"] == "fail"
                if case == "working":
                    assert "single, job=1, posts=1, retries=0, rows=1" in steps[1]["why"]
                assert steps[1]["action"].endswith("inspect-write" if case == "missing" else "inspect-worker")
        assert result.returncode == expected
        if not save:
            report = json.loads(result.stdout)
            comparison = report["comparison"]
            if case in ("committed17", "blind-commit17"):
                assert report["verdict"] == "fail", report
                assert "expected pending=1 delivered=0, got pending=0 delivered=1" in report["firstDifference"], report
            if case in ("global", "nested-global"):
                assert comparison == "different", report
                assert report["verdict"] == "fail", report
                assert "delivery view definition changed" in report["firstDifference"], report
            if case == "divert":
                assert report["verdict"] == "fail", report
                assert "expected pending=0 delivered=1, got pending=0 delivered=0" in report["firstDifference"], report
            if record == "absent":
                assert report["verdict"] == "fail"
            if record == "one" and case == "noworker":
                assert "expected single, got missing" in report["firstDifference"]
            if record == "one" and case == "duplicate":
                assert "expected single, got duplicate" in report["firstDifference"]
            if record == "one" and case == "missing":
                assert "expected write did not happen" in report["firstDifference"]
            if record == "timeout" and case == "working":
                assert comparison == "different" and report["verdict"] == "pass", report
                assert "POST 504" in report["firstDifference"] and "POST 303" in report["firstDifference"]
                continue
            assert comparison == ("different" if record in ("one", "wrapper", "failed", "blind-worker") and case != "working" else "Decisions match")
