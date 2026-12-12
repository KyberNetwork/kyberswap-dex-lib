"""Run from the module root. Pass optional package patterns to narrow the sweep.

Wrap simulator methods only in the test build. This reuses package-local fixtures,
including simulators with custom constructors, without copying snapshot data.
"""
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile

signature = re.compile(
    r"func \((\w+) \*PoolSimulator\) CalcAmountOut\(\s*(\w+) (\w+)\.CalcAmountOutParams,?\s*\)"
    r"\s*\([^)]*\) \{"
)


def wrap(match):
    receiver, arg, pool = match.groups()
    header = match.group()
    return f"""{header}
    result, quoteErr := {receiver}.quoteForCloneCheck({arg})
    if quoteErr == nil {{
        {pool}.CheckClone({receiver}, {arg}, result)
    }}
    return result, quoteErr
}}

{header.replace(' CalcAmountOut(', ' quoteForCloneCheck(')}"""


# Do not run live RPC tests while replaying local fixtures.
os.environ["CI"] = "true"

with tempfile.TemporaryDirectory() as tmp:
    files = {}
    implementations = set()
    packages = {"./pkg/pooltypes"}
    for file in Path("pkg").rglob("*.go"):
        if file.name.endswith("_test.go"):
            continue
        source = file.read_text()
        if re.search(r"\b(?:pool|poolpkg)\.RegisterFactory", source):
            packages.add("./" + str(file.parent))
        code, count = signature.subn(wrap, source)
        if count:
            implementations.add(str(file.parent))
            packages.add("./" + str(file.parent))
            target = Path(tmp) / f"sim{len(files)}.go"
            target.write_text(code)
            files[str(file.resolve())] = str(target)
    overlay = Path(tmp) / "overlay.json"
    overlay.write_text(json.dumps({"Replace": files}))
    print(f"Checking {len(files)} implementations in {len(packages)} packages", flush=True)
    cmd = ["go", "test", "-race", "-tags=clonecheck", f"-overlay={overlay}", "-count=1", "-v"]
    seen = set()
    with subprocess.Popen(cmd + (sys.argv[1:] or sorted(packages)), stdout=subprocess.PIPE, text=True) as run:
        for line in run.stdout:
            print(line, end="")
            if line.startswith("clonecheck passed "):
                seen.add("pkg/" + line.strip().split("/pkg/", 1)[1])
    if run.returncode:
        sys.exit(run.returncode)
    if not sys.argv[1:]:
        missing = implementations - seen
        if missing:
            sys.exit("No successful clone check for " + ", ".join(sorted(missing)))
        print(f"Verified {len(implementations)} simulator implementations")
