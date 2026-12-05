#!/usr/bin/env python3
"""Run the stress test against all nine experiment worktrees."""
import json, os, shutil, subprocess
from pathlib import Path
ROOT = Path(__file__).resolve().parents[2]
EXP = ROOT / "qa" / "prompt-experiment"
GO = Path(r"D:\go-toolchain\go\bin\go.exe")
out = []
for regime in ("full", "domain", "minimal"):
    for i in (1, 2, 3):
        wt = ROOT.parent / ("web2api-prompt-exp/" + regime + "-" + str(i))
        shutil.copyfile(EXP / "zz_stress_test.go.txt", wt / "core" / "zz_stress_test.go")
        env = os.environ | {"GOENV": "off", "GOFLAGS": "-p=1"}
        r = subprocess.run([str(GO), "test", "-count=1", "-run", "TestHiddenStress", "./core"],
                           cwd=wt, env=env, capture_output=True, text=True, timeout=300)
        print(regime, i, "STRESS_PASS" if r.returncode == 0 else "STRESS_FAIL", flush=True)
        out.append({"regime": regime, "run": i, "stress_pass": r.returncode == 0,
                    "output": (r.stdout + r.stderr)[-600:]})
(EXP / "stress-results.json").write_text(json.dumps(out, ensure_ascii=False, indent=2), encoding="utf-8")
