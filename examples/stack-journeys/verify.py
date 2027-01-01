"""Record and compare fresh runs of the synthetic example. Linux, Python 3.10+."""

import argparse
import hashlib
import itertools
import json
import shutil
import subprocess
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parent
FILES = ["antifailure.yaml", "adapter.py", "gateway.tf", "gateway.auto.tfvars.json", "settings.json"]
FAULTS = {"gateway": "timeout_ms", "queue": "deduplicate", "profile": "persist",
          "appointment": "exclusive", "bank": "idempotent"}


def digest(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def run(binary, feature, mode):
    with tempfile.TemporaryDirectory() as directory:
        work = Path(directory)
        for name in FILES:
            shutil.copyfile(ROOT / name, work / name)
        if mode == "broken":
            config = work / ("gateway.auto.tfvars.json" if feature == "gateway" else "settings.json")
            data = json.loads(config.read_text())
            data[FAULTS[feature]] = 15 if feature == "gateway" else False
            config.write_text(json.dumps(data))
        if mode == "blind":
            config = work / "settings.json"
            data = json.loads(config.read_text())
            data["observable"] = False
            config.write_text(json.dumps(data))
        stats = work / "metrics"
        command = [binary, "test", "--scope", "feature:" + feature, "-o", "json"]
        result = subprocess.run(["/usr/bin/time", "-q", "-f", "%e %U %S %M", "-o", stats,
                                 *command], cwd=work, capture_output=True, timeout=60)
        report = json.loads(result.stdout)
        check, = report["checks"]
        trace = report["decisions"]
        elapsed, user, system, memory = stats.read_text().split()
        capture = {"inputs": {name: digest(work / name) for name in FILES},
                   "decisions": trace, "verdict": check["verdict"], "exit": result.returncode}
        metrics = {"seconds": float(elapsed), "cpu_seconds": round(float(user) + float(system), 3),
                   "peak_kib": int(memory), "report_bytes": len(result.stdout)}
        return capture, metrics


def comparable(step):
    # Older traces carry the same observation without the source label.
    if step is None:
        return None
    why = step["why"]
    for prefix in ("simulation, ", "local HTTP, ", ""):
        label = prefix + "adapter-reported effects, "
        if why.startswith(label):
            return dict(step, why=prefix + why[len(label):])
    return step


def compare(expected, actual):
    for index, (before, after) in enumerate(itertools.zip_longest(
            expected["decisions"], actual["decisions"])):
        if comparable(before) != comparable(after):
            raise ValueError(f"First different decision {index}: {before} -> {after}")
    for key in ("verdict", "exit", "inputs"):
        if actual[key] != expected[key]:
            raise ValueError(f"{key} changed: {expected[key]} -> {actual[key]}")


def verify(args):
    binary = Path(args.af).resolve()
    binary_hash = digest(binary)
    args.output.mkdir(parents=True, exist_ok=True)
    for feature in FAULTS:
        modes = ["working", "broken", "recovered", "blind"]
        baseline = None
        for mode in modes:
            file = args.output / f"{feature}-{mode}.json"
            if file.exists():
                record = json.loads(file.read_text())
            else:
                if args.replay:
                    raise FileNotFoundError(file)
                trace, metrics = run(binary, feature, mode)
                expected = {"blind": "blocked", "broken": "fail"}.get(mode, "pass")
                expected_exit = {"pass": 0, "fail": 8, "blocked": 9}[expected]
                if trace["verdict"] != expected or trace["exit"] != expected_exit or not trace["decisions"]:
                    raise ValueError((feature, mode, trace))
                if mode == "blind":
                    stops = [step["why"] for step in trace["decisions"] if step["action"].endswith(": Stop branch")]
                    branches = 2 if feature in ("bank", "appointment") else 1
                    if stops != ["required evidence unavailable"] * branches:
                        raise ValueError((feature, "unexpected reason for incomplete coverage", stops))
                record = dict(engine=binary_hash, trace=trace, metrics=[metrics])
            if mode == "working":
                baseline = record["trace"]
            if mode == "recovered":
                compare(baseline, record["trace"])
            print(feature, mode, record["trace"]["verdict"], flush=True)
            if args.verbose:
                for step in record["trace"]["decisions"]:
                    print(" ", step["action"], step["why"], flush=True)
            repeats = 1 if args.replay else max(0, 3 - len(record["metrics"]))
            for attempt in range(repeats + 1):
                if attempt:
                    actual, metrics = run(binary, feature, mode)
                    compare(record["trace"], actual)
                    print("  fresh replay matched", flush=True)
                    record["metrics"].append(metrics)
                if not args.replay:
                    if record["engine"] != binary_hash:
                        raise ValueError("Use a fresh output directory for a new engine")
                    temporary = file.with_suffix(".tmp")
                    temporary.write_text(json.dumps(record, indent=2))
                    temporary.replace(file)


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("af")
    parser.add_argument("output", type=Path)
    parser.add_argument("--replay", action="store_true")
    parser.add_argument("--verbose", action="store_true")
    verify(parser.parse_args())
