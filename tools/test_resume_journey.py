"""Run AF_BIN=/absolute/path/to/af python3 tools/test_resume_journey.py from the repository root."""
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile

# Each terminal path leaves one effect inside the service. The last path
# can pass only if earlier effects were rebuilt exactly once on this copy.
inspect = '''
def inspect(path):
    effects = Path("/tmp/effects")
    node = {"facts": ["ready"], "offers": [f"option-{i}" for i in range(1, 9)]}
    if not path:
        assert not effects.exists()
        assert sql("select count(*) from posts") == "1"
        assert sql("select count(*) from orders") == "1"
    if len(path) < 2:
        print(json.dumps([node] * (len(path) + 1)))
        return
    with effects.open("a") as output:
        output.write("/".join(path) + "\\n")
    entries = effects.read_text().splitlines()
    assert len(entries) == len(set(entries))
    assert len(entries) == (int(path[0][7:])-1)*8 + int(path[1][7:])
    print(json.dumps([node, node, {"facts": ["single"], "state": {"job": len(entries)}, "verdict": "pass"}]))
'''

runner = Path.cwd() / "runner/src/main.ts"
with tempfile.TemporaryDirectory() as directory:
    root = Path(directory)
    project = root / "receipts"
    fixture, = Path(__file__).parent.rglob("receipts/antifailure.yaml")
    shutil.copytree(fixture.parent, project)
    manifest = project / "antifailure.yaml"
    manifest.write_text(manifest.read_text().split("  - name: order-delivery")[0] + "ui: {enabled: false}\nload: {enabled: false}\n")
    app = project / "app.py"
    source = app.read_text()
    app.write_text(source[:source.index("def inspect(")] + inspect + source[source.index("if __name__"):])
    (project / "timeout-ms").write_text("5000")
    record = root / "decisions.json"
    env = dict(PATH=os.environ["PATH"], HOME=directory, AF_ARTIFACTS="local", AF_CHECK_CACHE="1",
               PLAYWRIGHT_BROWSERS_PATH=str(Path.home()/".cache/ms-playwright"))
    for mode in ("save", "replay"):
        for batch in range(2):
            result = subprocess.run([os.environ["AF_BIN"], "test", "--runner", str(runner), "--scope", "app",
                                     "--attempts", "1", "-o", "json", f"--{mode}-decisions", str(record)],
                                    cwd=project, env=env, text=True, capture_output=True, timeout=330)
            print(mode, batch, result.returncode, result.stdout[:1000], result.stderr[-500:], flush=True)
            data = json.loads(result.stdout)
            journey, = data["journeys"]
            assert journey["restored"] == 0
            if not batch:
                assert result.returncode != 0 and journey["pending"] == 9
                assert journey["completed"] == 55 and journey["rebuilt"] == 0
                assert record.exists() == (mode == "replay")
            else:
                assert result.returncode == 0 and journey["pending"] == 0
                assert journey["completed"] == 64 and journey["rebuilt"] == 64 and journey["started"] == 9
                assert data["comparison"] == ("Saved decisions" if mode == "save" else "Decisions match")
