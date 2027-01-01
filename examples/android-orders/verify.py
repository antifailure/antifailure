"""Run only on a disposable local Android emulator with Appium already running."""
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile

HERE = Path(__file__).resolve().parent
PACKAGE = "dev.antifailure.orders"
ADB = ["adb", "-s", "emulator-5554"]
MANIFEST = (HERE / "antifailure.yaml").read_text()
FAILURES = {"missing": 1, "duplicate": 2, "wrong": 3, "unavailable": 1}
PRIVATE = ("Review basket", "Place order", "Order received", "sku=demo-red", "sku=demo-blue")


def run(*command, **kwargs):
    return subprocess.run(command, check=True, **kwargs)


def verify(root, case, replay=None, difference=None):
    verdict = "pass" if case == "ok" else "blocked" if case == "unavailable" else "fail"
    run(*ADB, "shell", "pm", "clear", PACKAGE, stdout=subprocess.DEVNULL)
    if case in ("missing", "duplicate", "wrong"):
        run(*ADB, "shell", "run-as", PACKAGE, "mkdir", "-p", "files")
        run(*ADB, "shell", "run-as", PACKAGE, "touch", "files/" + case)
    manifest = MANIFEST
    if case == "unavailable":
        manifest = manifest.replace("command: /orders", "command: /absent", 1)
    (root / "antifailure.yaml").write_text(manifest)
    path = root.parent / ((replay or case) + ".json")
    command = [os.environ.get("AF", "af"), "test", "--runner", os.environ["AF_RUNNER"],
               "--attempts", "1", "--output", "json",
               "--replay-decisions" if replay else "--save-decisions", path]
    result = subprocess.run(command, cwd=root, capture_output=True, text=True,
                            env=dict(os.environ, AF_ARTIFACTS="local"))
    label = f"{replay} -> {case}" if replay else f"save {case}"
    raw = path.read_text() if path.exists() else ""
    if any(token.lower() in (result.stdout + result.stderr + raw).lower() for token in PRIVATE):
        raise RuntimeError(f"{label}: private data in output")
    expected_exit = 8 if difference else {"pass": 0, "fail": 8, "blocked": 9}[verdict]
    if result.returncode != expected_exit:
        raise RuntimeError(f"{label}: exit {result.returncode}, expected {expected_exit}")
    summary = json.loads(result.stdout)
    if summary["verdict"] != verdict:
        raise RuntimeError(f"{label}: wrong app verdict")
    if difference:
        if not summary.get("firstDifference", "").startswith(f"service check {difference} changed:"):
            raise RuntimeError(f"{label}: wrong first difference")
    elif replay:
        if summary["comparison"] != "Decisions match":
            raise RuntimeError(f"{label}: expected a match")
    else:
        saved = json.loads(raw)
        baseline = json.loads((root.parent / "ok.json").read_text())
        if not saved["platformCallsUnobserved"] or saved["services"]:
            raise RuntimeError(f"{label}: unexpected phone traffic evidence")
        if saved["browser"] != baseline["browser"] or len(saved["browser"]) != 4:
            raise RuntimeError(f"{label}: expected identical UI decisions")
        checks = [entry.split()[1] for entry in saved["checks"]]
        expected = ["pass"] * 3
        if case != "ok":
            expected[FAILURES[case] - 1] = verdict
        if checks != expected:
            raise RuntimeError(f"{label}: unexpected service checks {checks}")
    print(label, verdict, f"check {difference}" if difference else "", flush=True)


def main():
    if "AF_RUNNER" not in os.environ:
        raise SystemExit("Set AF_RUNNER to the absolute path to runner/src/main.ts")
    if subprocess.check_output([*ADB, "shell", "getprop", "ro.kernel.qemu"]).strip() != b"1":
        raise SystemExit("Run only on an Android emulator")
    installed = subprocess.check_output([*ADB, "shell", "pm", "list", "packages", PACKAGE], text=True)
    if installed.strip():
        raise SystemExit("Use a clean emulator without the example installed")
    with tempfile.TemporaryDirectory() as temp:
        root = Path(temp) / "shop"
        service = root / "service"
        service.mkdir(parents=True)
        shutil.copy(HERE / "service/Dockerfile", service)
        run("go", "build", "-o", service / "orders", HERE / "service/main.go",
            env=dict(os.environ, GOOS="linux", CGO_ENABLED="0", GOWORK="off"))
        android = shutil.copytree(HERE / "android", Path(temp) / "android")
        build = shutil.copy(HERE.parent / "mobile-probe/android/build.sh", android)
        run("bash", build)
        run(*ADB, "install", "--no-incremental", android / "build/probe.apk")
        try:
            verify(root, "ok")
            for case, index in FAILURES.items():
                verify(root, case)
                verify(root, case, "ok", index)
            verify(root, "wrong", "missing", 1)
            verify(root, "wrong", "duplicate", 2)
            verify(root, "ok", "ok")
        finally:
            run(*ADB, "uninstall", PACKAGE)


if __name__ == "__main__":
    main()
