"""Runs af test against examples/mobile-probe and checks what it answered.

Two questions, one per argument:

  blocked   this machine has no emulator, so every workflow must be blocked and
            af test must not exit zero. A pass here would be a lie.
  verdicts  an emulator is there, so each workflow must get the one verdict the
            application earned, for the reason it earned it, with a recording.

A workflow that is missing from the answer is a failure, and so is one nobody
expected: a proof that ignores what it did not see cannot say no.
"""

import json
import os
import pathlib
import subprocess
import sys

PROBE = pathlib.Path(__file__).resolve().parent.parent / "examples" / "mobile-probe"

# The verdict each workflow has to reach, and words its detail has to carry, so
# a failure for some other reason is not counted as the right answer.
EXPECTED = {
    "sign-in": ("pass", ""),
    "check-connection": ("pass", ""),
    "fresh-start": ("pass", ""),
    "long-list": ("pass", ""),
    "delete-account": ("fail", "Something went wrong"),
    "open-report": ("fail", "crashed: java.lang.IllegalStateException: the report has no rows"),
    "order-history": ("unverified", ""),
}


def problems(mode, code, report):
    """Everything wrong with this answer. An empty list is the only pass."""
    out = []
    results = {r["workflow"]: r for r in report.get("results") or []}
    if set(results) != set(EXPECTED):
        out.append(f"answered about {sorted(results)}, expected {sorted(EXPECTED)}")
    if code == 0:
        out.append("af test exited zero, and neither run may")
    for name, result in results.items():
        outcome = result.get("outcome", {})
        verdict, detail = outcome.get("verdict"), outcome.get("detail", "")
        if mode == "blocked":
            if verdict != "blocked":
                out.append(f"{name}: {verdict} with no emulator, expected blocked")
            if "emulator" not in detail:
                out.append(f"{name}: does not say an emulator is missing: {detail}")
            continue
        want, words = EXPECTED.get(name, (None, ""))
        if verdict != want:
            out.append(f"{name}: {verdict}, expected {want}: {detail}")
        if name == "sign-in" and not any(s.startswith("Type ") and s.endswith(" into Email") for s in result.get("steps") or []):
            out.append(f"{name}: passed without typing into Email")
        if words not in detail:
            out.append(f"{name}: does not quote {words!r}: {detail}")
        video = (result.get("evidence") or {}).get("video")
        if not video:
            out.append(f"{name}: no recording was kept")
        elif not os.path.isfile(video) or os.path.getsize(video) < 10_000:
            out.append(f"{name}: the recording {video} is missing or empty")
    return out


def main(argv):
    if len(argv) != 3 or argv[1] not in ("blocked", "verdicts"):
        print("usage: androidproof.py blocked|verdicts <path to af>", file=sys.stderr)
        return 2
    mode, af = argv[1], argv[2]
    ran = subprocess.run([af, "test", "-o", "json"], cwd=PROBE, capture_output=True, text=True)
    keep = pathlib.Path(os.environ.get("RUNNER_TEMP", "/tmp")) / f"af-test-{mode}.json"
    keep.write_text(ran.stdout)
    try:
        report = json.loads(ran.stdout)
    except ValueError:
        print(f"af test printed no report (exit {ran.returncode}):\n{ran.stdout}\n{ran.stderr}")
        return 1
    for r in report.get("results") or []:
        o = r.get("outcome", {})
        print(f"{r['workflow']}: {o.get('verdict')}\n    {o.get('detail')}")
        for step in r.get("steps") or []:
            print(f"    . {step}")
        print(f"    recording {(r.get('evidence') or {}).get('video')}")
    print(f"af test exited {ran.returncode}")
    wrong = problems(mode, ran.returncode, report)
    for w in wrong:
        print(f"WRONG  {w}")
    if not wrong:
        print(f"every workflow answered as it should ({mode})")
    return 1 if wrong else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
