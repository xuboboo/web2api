#!/usr/bin/env python3
"""Derive authoritative pacing gaps from the versioned server log."""
import json, re, sys
from datetime import datetime
from pathlib import Path
HERE = Path(__file__).resolve().parent
LOG = HERE / "browser-server.log"
pat = re.compile(r"\[(\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2})\].*latency_ms=(\d+).*path=/web-tool/api/playground/check.*status=200")
events = []
for line in LOG.read_text(encoding="utf-8", errors="replace").splitlines():
    m = pat.search(line)
    if not m:
        continue
    end = datetime.strptime(m.group(1), "%Y-%m-%d %H:%M:%S")
    latency = int(m.group(2)) / 1000.0
    from datetime import timedelta
    start = end - timedelta(seconds=latency)
    events.append({"end": end.isoformat(), "start": start.isoformat(), "latency_s": latency})
if len(events) < 2:
    raise SystemExit("need at least two playground requests")
start_gap = (datetime.fromisoformat(events[1]["start"]) - datetime.fromisoformat(events[0]["start"])).total_seconds()
finish_start_gap = (datetime.fromisoformat(events[1]["start"]) - datetime.fromisoformat(events[0]["end"])).total_seconds()
result = {
  "source": "docs/audit/pace-checks/browser-server.log",
  "events": events,
  "start_to_start_s": round(start_gap, 2),
  "finish_to_start_s": round(finish_start_gap, 2),
  "policy": "120-300 seconds between Baidu calls",
  "pass": 120 <= finish_start_gap <= 300 and 120 <= start_gap <= 300,
}
(HERE / "browser-gap-derived.json").write_text(json.dumps(result, ensure_ascii=False, indent=2), encoding="utf-8")
print(json.dumps(result, ensure_ascii=False), flush=True)
raise SystemExit(0 if result["pass"] else 1)
