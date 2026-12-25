"""Runs af test against examples/mobile-probe and checks what it answered.

Three questions, one per argument:

  blocked   this machine has no emulator, so every workflow must be blocked and
            af test must not exit zero. A pass here would be a lie.
  verdicts  an emulator is there, so each workflow must get the one verdict the
            application earned, for the reason it earned it, with a recording,
            and the emulator the run started has to be gone afterwards.
  killed    the runner is killed, with no chance to say anything, while it is
            driving. The emulator it started has to be gone all the same.

A workflow that is missing from the answer is a failure, and so is one nobody
expected: a proof that ignores what it did not see cannot say no.
"""

import json
import os
import pathlib
import signal
import subprocess
import sys
import time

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
        if "could not undo" in detail:
            out.append(f"{name}: something was left on the emulator: {detail}")
        video = (result.get("evidence") or {}).get("video")
        if not video:
            out.append(f"{name}: no recording was kept")
        elif not os.path.isfile(video) or os.path.getsize(video) < 10_000:
            out.append(f"{name}: the recording {video} is missing or empty")
    return out


def running(pattern):
    """The processes whose command line has this in it."""
    found = subprocess.run(["pgrep", "-f", pattern], capture_output=True, text=True)
    return [int(pid) for pid in found.stdout.split()]


EMULATOR = "[q]emu-system"
RUNNER = "[s]trip-types .*runner/src/main.ts"


def until(what, seconds):
    """Waits for something to be true, and says whether it was in time."""
    end = time.monotonic() + seconds
    while time.monotonic() < end:
        if what():
            return True
        time.sleep(1)
    return False


def killed(af):
    """Kills the runner once it is recording, which is as far in as it gets."""
    adb = os.path.join(os.environ["ANDROID_HOME"], "platform-tools", "adb")

    def recording():
        said = subprocess.run([adb, "shell", "pgrep", "-f", "[s]creenrecord"],
                              capture_output=True, text=True, check=False)
        return said.returncode == 0 and said.stdout.strip() != ""

    run = subprocess.Popen([af, "test"], cwd=PROBE, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    try:
        if not until(lambda: running(EMULATOR) and recording(), 400):
            print("WRONG  the run never got as far as recording, so nothing was proved")
            return 1
        runners = running(RUNNER)
        if len(runners) != 1:
            print(f"WRONG  expected one runner and found {runners}")
            return 1
        os.kill(runners[0], signal.SIGKILL)
        if not until(lambda: not running(EMULATOR), 90):
            print("WRONG  the runner was killed and the emulator it started is still running")
            return 1
        print("the runner was killed, and the emulator it started is gone")
        return 0
    finally:
        run.kill()
        run.wait()


def main(argv):
    if len(argv) != 3 or argv[1] not in ("blocked", "verdicts", "killed"):
        print("usage: androidproof.py blocked|verdicts|killed <path to af>", file=sys.stderr)
        return 2
    mode, af = argv[1], argv[2]
    if mode == "killed":
        return killed(af)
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
    if running(EMULATOR):
        wrong.append("the emulator is still running after the run")
    for w in wrong:
        print(f"WRONG  {w}")
    if not wrong:
        print(f"every workflow answered as it should ({mode})")
    return 1 if wrong else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
