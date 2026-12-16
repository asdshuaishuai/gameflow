#!/bin/sh
# 真实视觉验收冒烟（M3）：生成拼图 → 真实 Claude 看图打分 → 门禁消费 L2 结论。
#
# 前置：本机已装 claude（需支持图像输入）且能登录。
# 用法：./scripts/real-vision-smoke.sh [项目目录]
#
# 注意：脚本会造 6 张纯色 PNG 作为"假精灵帧"，视觉评审者会（正确地）判 fail——
# 这正是我们想验证的：视觉验收不接受空洞证据。
set -e
PROJ="${1:-$WORK/gameflow-real-vision}"
AGENT_CMD="${AGENT_CMD:-npx -y @agentclientprotocol/claude-agent-acp@0.114.0}"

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
go build -o "$WORK/gf-tools" ./cmd/gameflow-tools
rm -rf "$PROJ"
mkdir -p "$PROJ/context/08_sprites" "$PROJ/context/08_reports"

python3 - "$PROJ" <<'PY'
import struct, zlib, pathlib, sys
root = pathlib.Path(sys.argv[1])
def png(path, w, h, rgb):
    raw = b"".join(b"\x00" + bytes(rgb) * w for _ in range(h))
    def chunk(t, d):
        c = t + d
        return struct.pack(">I", len(d)) + c + struct.pack(">I", zlib.crc32(c) & 0xffffffff)
    path.write_bytes(b"\x89PNG\r\n\x1a\n"
        + chunk(b"IHDR", struct.pack(">IIBBBBB", w, h, 8, 2, 0, 0, 0))
        + chunk(b"IDAT", zlib.compress(raw)) + chunk(b"IEND", b""))
for i in range(6):
    png(root / "context/08_sprites" / f"f{i}.png", 32, 32, (200 - i * 20, 60 + i * 10, 120))
(root / "context/08_动画配置表.json").write_text('{"clips":[{"id":"walk","frames":6}]}')
(root / "context/08_reports/report.json").write_text(
    '{"worst_bg_purity":0.95,"loop_diff":0.05,"baseline_drift_px":1.0}')
PY

AGENT_JSON="["; first=1
for w in $AGENT_CMD; do
  [ $first -eq 1 ] || AGENT_JSON="$AGENT_JSON,"
  AGENT_JSON="$AGENT_JSON\"$w\""; first=0
done
AGENT_JSON="$AGENT_JSON]"

{
  echo '{"jsonrpc":"2.0","id":1,"method":"core/hello","params":{"protocolVersion":1}}'
  echo '{"jsonrpc":"2.0","id":2,"method":"core/command","params":{"type":"project/init","name":"真实视觉验收"}}'
  echo "{\"jsonrpc\":\"2.0\",\"id\":3,\"method\":\"core/command\",\"params\":{\"type\":\"agent/connect\",\"id\":\"claude\",\"command\":$AGENT_JSON}}"
  sleep 16
  echo '{"jsonrpc":"2.0","id":4,"method":"core/command","params":{"type":"vision/request","stageId":8,"agentId":"claude"}}'
  sleep 320
  echo '{"jsonrpc":"2.0","id":5,"method":"core/command","params":{"type":"gate/run","stageId":8,"requestId":"g1"}}'
  sleep 2
} | "$WORK/gf-core" --project "$PROJ" --tools-bin "$WORK/gf-tools" --permission-policy allow_contract 2>/dev/null \
  | grep -E '"type":"(agent.turn|gate.reported)"' || true

echo "--- 结果 ---"
python3 - "$PROJ" <<'PY'
import json, os, sys
root = sys.argv[1]
card = os.path.join(root, "gameflow", "evidence", "stage-8", "L2", "s8.frame.continuity.json")
if os.path.exists(card):
    d = json.load(open(card))
    print("评分卡:", d["verdict"], "| 维度:", d["dimensions"], "| 异常:", len(d.get("anomalies") or []))
else:
    print("评分卡: (无)")
sheet = os.path.join(root, "evidence", "stage-8", "frames_continuity.png")
print("拼图:", "已生成" if os.path.exists(sheet) else "(无)")
PY
