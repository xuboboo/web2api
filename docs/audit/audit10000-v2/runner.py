#!/usr/bin/env python3
"""Run 100 rounds of the fresh 100-case suite (10000 checks)."""
import json, os, subprocess, time
from datetime import datetime
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
HERE = Path(__file__).resolve().parent
GO = Path(os.environ.get("W2A_GO", "C:/Users/YDSD/AppData/Local/Temp/go1.26.11/go/bin/go.exe"))
PY = Path(os.environ.get("W2A_PY", "python"))
BIN = Path(os.environ.get("TEMP", "C:/Temp")) / "w2a-audit-v2.exe"
SUITE = HERE / "suite.py"

def build():
    env = os.environ | {"GOENV": "off", "GOMAXPROCS": "2", "GOFLAGS": "-p=1"}
    started = time.time()
    proc = subprocess.run([str(GO), "build", "-trimpath", "-ldflags=-s -w", "-o", str(BIN), "."],
                          cwd=str(ROOT), env=env, capture_output=True, text=True, timeout=600)
    if proc.returncode != 0: raise SystemExit("build failed: " + proc.stderr[-2000:])
    return {"binary": str(BIN), "seconds": round(time.time()-started,2),
            "built_at": datetime.now().astimezone().isoformat(timespec="seconds")}

def main():
    import argparse
    ap = argparse.ArgumentParser(); ap.add_argument("--start", type=int, default=1); ap.add_argument("--count", type=int, default=100)
    args = ap.parse_args()
    built = build()
    summaries = []
    for i in range(args.start, args.start + args.count):
        rid = "r%03d" % i
        port = 23000 + i * 20
        subprocess.run(["taskkill", "/F", "/IM", BIN.name], capture_output=True, text=True, timeout=30)
        data = str(HERE / ("data-" + rid))
        env = os.environ | {"W2A_RUN_ID": rid, "W2A_PORT_BASE": str(port), "W2A_BIN": str(BIN),
                            "W2A_DATA": data, "W2A_PASSWORD": "AuditPassw0rd!2026", "GOENV": "off"}
        out = HERE / ("run-" + rid + ".log")
        started = datetime.now().astimezone().isoformat(timespec="seconds")
        with out.open("w", encoding="utf-8", errors="replace") as fh:
            proc = subprocess.run([str(PY), "-u", str(SUITE)], cwd=str(ROOT), env=env,
                                  stdout=fh, stderr=subprocess.STDOUT, timeout=900)
        ev = HERE / ("results-" + rid + ".json")
        if not ev.exists(): raise SystemExit("missing evidence " + rid)
        d = json.loads(ev.read_text(encoding="utf-8"))
        s = {"run": i, "run_id": rid, "port": port, "started": started,
             "finished": datetime.now().astimezone().isoformat(timespec="seconds"),
             "exit": proc.returncode, "total": d["total"], "passed": d["passed"],
             "evidence": str(ev), "log": str(out),
             "failures": [r["name"] for r in d["results"] if not r["pass"]]}
        summaries.append(s)
        print("round %s %d/%d exit=%d failed=%d" % (rid, s["passed"], s["total"], s["exit"], len(s["failures"])), flush=True)
        if s["passed"] != 100 or s["exit"] != 0:
            print("FAILURES: %s" % s["failures"][:20], flush=True); break
    out = HERE / "summary.json"
    out.write_text(json.dumps({"build": built, "rounds": summaries,
                               "total_checks": sum(s["total"] for s in summaries),
                               "total_passed": sum(s["passed"] for s in summaries)},
                              ensure_ascii=False, indent=2), encoding="utf-8")
    ok = len(summaries) == args.count and all(s["passed"] == 100 and s["exit"] == 0 for s in summaries)
    print("FINAL %s rounds=%d checks=%d passed=%d evidence=%s" % ("ALL_PASS" if ok else "FAILED", len(summaries),
          sum(s["total"] for s in summaries), sum(s["passed"] for s in summaries), out), flush=True)
    raise SystemExit(0 if ok else 1)

if __name__ == "__main__": main()