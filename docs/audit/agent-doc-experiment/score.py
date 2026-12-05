#!/usr/bin/env python3
"""Objective scoring for the instruction-regime experiment."""
import json, os, shutil, subprocess
from pathlib import Path
ROOT = Path(__file__).resolve().parents[2]
EXP = ROOT / "qa" / "prompt-experiment"
HIDDEN = EXP / "zz_hidden_test.go.txt"
GO = Path(r"D:\go-toolchain\go\bin\go.exe")
GOFMT = Path(r"D:\go-toolchain\go\bin\gofmt.exe")
runs = []
for regime in ("full", "domain", "minimal"):
    for i in (1, 2, 3):
        wt = ROOT.parent / ("web2api-prompt-exp/" + regime + "-" + str(i))
        target = wt / "core" / "zz_hidden_test.go"
        shutil.copyfile(HIDDEN, target)
        env = os.environ | {"GOENV": "off", "GOFLAGS": "-p=1"}
        test = subprocess.run([str(GO), "test", "-count=1", "./core"], cwd=wt, env=env,
                              capture_output=True, text=True, timeout=300)
        changed = subprocess.run(["git", "-C", str(wt), "status", "--short"],
                                 capture_output=True, text=True, timeout=30)
        fmt = subprocess.run([str(GOFMT), "-l", "core/index_job_summary.go"], cwd=wt,
                             capture_output=True, text=True, timeout=30)
        runs.append({
            "regime": regime, "run": i, "worktree": str(wt),
            "hidden_pass": test.returncode == 0,
            "hidden_output": (test.stdout + test.stderr)[-1000:],
            "gofmt_clean": fmt.stdout.strip() == "",
            "changed": changed.stdout.strip().splitlines(),
        })
        print(regime, i, "PASS" if test.returncode == 0 else "FAIL", "fmt", fmt.stdout.strip() == "", flush=True)
(EXP / "objective-results.json").write_text(json.dumps(runs, ensure_ascii=False, indent=2), encoding="utf-8")
