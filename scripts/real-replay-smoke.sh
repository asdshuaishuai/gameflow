#!/bin/sh
# 真实三路线确定性回放冒烟（M4）：脚手架 → 剧本 → 阶段 9 门禁。
#
# 前置：本机有 node（>=22，需要 --experimental-strip-types）与 npm。
# 用法：./scripts/real-replay-smoke.sh [项目目录]
set -e
PROJ="${1:-$WORK/gameflow-real-replay}"
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

# 不依赖 /tmp（可能被其他项目占满；曾导致连 bash 都无法启动）。
# WORK 必须按项目隔离：共享目录会让并发运行的多个脚本互相覆盖
# $WORK/gf-core / $WORK/gf-tools 二进制，导致"跑着跑着换了版本"——
# 表现为状态被推进、但对应版本的代码路径完全不同，极难排查（实测踩到过）。
WORK="${GAMEFLOW_WORK:-$ROOT/.tmpbuild/real/$$-$(date +%s)}"
mkdir -p "$WORK"
export TMPDIR="$WORK"
go build -o "$WORK/gf-core" ./cmd/gameflow-core
rm -rf "$PROJ"; mkdir -p "$PROJ/context/05_scenarios"

{
  echo '{"jsonrpc":"2.0","id":1,"method":"core/hello","params":{"protocolVersion":1}}'
  echo '{"jsonrpc":"2.0","id":2,"method":"core/command","params":{"type":"project/init","name":"三路线回放"}}'
  echo '{"jsonrpc":"2.0","id":3,"method":"core/command","params":{"type":"engine/scaffold","engineId":"phaser","engineVersion":"4.2.1"}}'
  sleep 2
} | "$WORK/gf-core" --project "$PROJ" >/dev/null 2>&1

cat > "$PROJ/context/05_scenarios/expert.json" <<'EOF'
{"id":"expert","seed":12345,"inputs":[{"tick":0,"key":"right"}],"maxTicks":600}
EOF
cat > "$PROJ/context/05_scenarios/novice.json" <<'EOF'
{"id":"novice","seed":12345,"inputs":[{"tick":0,"key":"right"},{"tick":30,"key":"-right"},{"tick":70,"key":"right"}],"maxTicks":600}
EOF
cat > "$PROJ/context/05_scenarios/idle.json" <<'EOF'
{"id":"idle","seed":12345,"inputs":[],"maxTicks":600}
EOF

cd "$PROJ/game" && npm install --silent >/dev/null 2>&1 || true
cd "$ROOT"

echo "--- 阶段 9 门禁（含三路线回放）---"
{
  echo '{"jsonrpc":"2.0","id":1,"method":"core/hello","params":{"protocolVersion":1}}'
  echo '{"jsonrpc":"2.0","id":2,"method":"core/command","params":{"type":"gate/run","stageId":9,"requestId":"g9"}}'
  sleep 120
} | timeout 180 "$WORK/gf-core" --project "$PROJ" 2>/dev/null \
  | python3 -c '
import sys, json
for line in sys.stdin:
    try: d = json.loads(line)
    except: continue
    if d.get("id") == 2 and "result" in d:
        r = d["result"]["report"]
        print("overall:", r["overall"])
        for c in r["layers"]["L1"]["checks"]:
            print(f"  {c[\"checkId\"]}: {c[\"status\"]} | {(c.get(\"detail\") or \"\")[:120]}")
'
