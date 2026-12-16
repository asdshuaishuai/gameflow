"""把 Core 的 NDJSON 输出汇总成人类可读的十阶段状态表。"""
import json
import sys

snap = None
errs = []
for line in sys.stdin:
    try:
        d = json.loads(line)
    except Exception:
        continue
    if d.get("error"):
        errs.append((d.get("id"), d["error"]["message"][:110]))
    if d.get("id") == 999 and "result" in d:
        snap = d["result"]

if errs:
    print("错误:")
    for i, m in errs[:15]:
        print("  id%s: %s" % (i, m))
if snap:
    print("--- 阶段状态 ---")
    for s in snap["stages"]:
        gate = (s.get("currentGate") or {}).get("overall", "-")
        print("  阶段 %2d %-12s %-10s gate=%s" % (
            s["id"], s["name"][:10], s["status"], gate))
