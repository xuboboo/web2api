#!/usr/bin/env python3
"""Run 100 independent rounds of the 100-case API call log suite (10000 checks)."""
import argparse
import json
import os
import subprocess
import time
from datetime import datetime
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
HERE = Path(__file__).resolve().parent
GO = Path(os.environ.get("W2A_GO", "C:/Users/YDSD/AppData/Local/Temp/go1.26.11/go/bin/go.exe"))
PY = Path(os.environ.get("W2A_PY", "python"))
SUITE = HERE / "api_calls_100.py"
BIN = Path(os.environ.get("TEMP", "C:/Temp")) / "w2a-apicall-audit.exe"


def build_binary():
    env = os.environ | {"GOENV": "off", "GOMAXPROCS": "2", "GOFLAGS": "-p=1"}
    started = time.time()
    proc = subprocess.run([str(GO), "build", "-trimpath", "-ldflags=-s -w", "-o", str(BIN), "."],
                          cwd=str(ROOT), env=env, capture_output=True, text=True, timeout=600)
    if proc.returncode != 0:
        raise SystemExit("fresh build failed: " + proc.stderr[-2000:])
    return {"binary": str(BIN), "seconds": round(time.time() - started, 2),
            "built_at": datetime.now().astimezone().isoformat(timespec="seconds")}


def kill_strays():
    subprocess.run(["taskkill", "/F", "/IM", BIN.name], capture_output=True, text=True, timeout=30)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--start", type=int, default=1)
    parser.add_argument("--count", type=int, default=100)
    args = parser.parse_args()

    build = build_binary()
    summaries = []
    for i in range(args.start, args.start + args.count):
        run_id = "r%03d" % i
        port_base = 21000 + i * 20
        kill_strays()
        env = os.environ | {
            "W2A_RUN_ID": run_id,
            "W2A_PORT_BASE": str(port_base),
            "W2A_BIN": str(BIN),
            "W2A_ADMIN_PASSWORD": "AuditPassw0rd!2026",
            "GOENV": "off",
        }
        log_path = HERE / ("run-" + run_id + ".log")
        started = datetime.now().astimezone().isoformat(timespec="seconds")
        with log_path.open("w", encoding="utf-8", errors="replace") as log:
            proc = subprocess.run([str(PY), "-u", str(SUITE)], cwd=str(ROOT), env=env,
                                  stdout=log, stderr=subprocess.STDOUT, timeout=900)
        result_path = HERE / ("results-" + run_id + ".json")
        if not result_path.exists():
            raise SystemExit("missing evidence for %s (exit=%d)" % (run_id, proc.returncode))
        data = json.loads(result_path.read_text(encoding="utf-8"))
        summary = {
            "run": i, "run_id": run_id, "port_base": port_base, "started": started,
            "finished": datetime.now().astimezone().isoformat(timespec="seconds"),
            "exit_code": proc.returncode, "total": data["total"], "passed": data["passed"],
            "evidence": str(result_path), "log": str(log_path),
            "failures": [r["name"] for r in data["results"] if not r["pass"]],
        }
        summaries.append(summary)
        print("round %s: %d/%d exit=%d failed=%d" % (
            run_id, summary["passed"], summary["total"], proc.returncode, len(summary["failures"])), flush=True)
        if summary["passed"] != 100 or summary["total"] != 100 or proc.returncode != 0:
            print("FAILURES: %s" % summary["failures"][:20], flush=True)
            break

    out = HERE / "ten-thousand-summary.json"
    out.write_text(json.dumps({"build": build, "rounds": summaries,
                               "total_checks": sum(s["total"] for s in summaries),
                               "total_passed": sum(s["passed"] for s in summaries)},
                              ensure_ascii=False, indent=2), encoding="utf-8")
    ok = len(summaries) == args.count and all(
        s["passed"] == 100 and s["total"] == 100 and s["exit_code"] == 0 for s in summaries)
    print("FINAL %s rounds=%d checks=%d passed=%d evidence=%s" % (
        "ALL_PASS" if ok else "FAILED", len(summaries),
        sum(s["total"] for s in summaries), sum(s["passed"] for s in summaries), out), flush=True)
    raise SystemExit(0 if ok else 1)


if __name__ == "__main__":
    main()
