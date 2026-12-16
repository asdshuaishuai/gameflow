#!/bin/sh
# 真实全链路冒烟（M2）：产出 → 门禁 → 独立审查 → 签署 → 改产出 → 影响分析撤销。
#
# 前置：本机已装 claude 且能登录；有网络拉 npx 包。
# 用法：./scripts/real-full-loop.sh [项目目录]
#
# --permission-policy allow_contract 是无人值守的推荐档位：
# 只读工具 + gameflow_* 契约工具放行，任意文件写/shell 仍拒绝。
set -e
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

# 不依赖 /tmp（可能被其他项目占满，实测会让脚本以误导性方式失败）。
# WORK 必须按项目隔离：共享目录会让并发运行的多个脚本互相覆盖
# $WORK/gf-core / $WORK/gf-tools 二进制，导致"跑着跑着换了版本"——
# 表现为状态被推进、但对应版本的代码路径完全不同，极难排查（实测踩到过）。
WORK="${GAMEFLOW_WORK:-$ROOT/.tmpbuild/real/$$-$(date +%s)}"
mkdir -p "$WORK"
export TMPDIR="$WORK"
PROJ="${1:-$WORK/gameflow-real-loop}"
AGENT_CMD="${AGENT_CMD:-npx -y @agentclientprotocol/claude-agent-acp@0.114.0}"

go build -o "$WORK/gf-core" ./cmd/gameflow-core
go build -o "$WORK/gf-tools" ./cmd/gameflow-tools
CORE="$WORK/gf-core"
TOOLS="$WORK/gf-tools"
rm -rf "$PROJ"; mkdir -p "$PROJ"

AGENT_JSON="["
first=1
for w in $AGENT_CMD; do
  [ $first -eq 1 ] || AGENT_JSON="$AGENT_JSON,"
  AGENT_JSON="$AGENT_JSON\"$w\""
  first=0
done
AGENT_JSON="$AGENT_JSON]"

# 驱动器要的是 `|` 分隔的命令行（它自己 split），与上面的 JSON 数组等价。
AGENT_CMD_JSON=$(printf '%s' "$AGENT_CMD" | tr ' ' '|')

# 事件驱动推进（不再用固定 sleep）。
#
# 早期这里是 sleep 15 / 2 / 180 / 180——两个问题：
#   1. agent 快时白等（浪费额度与时间）
#   2. agent 慢时提前发下一条（第 98 轮实测：审查者没跑完就报 reviewing）
# 现在由 real_loop_driver.py 监听 Core 的事件流：等 agent.turn / gate.reported /
# review.completed 真正发生才推进。
if ! python3 "$ROOT/scripts/real_loop_driver.py" \
     --core "$CORE" --tools "$TOOLS" --project "$PROJ" \
     --agent-cmd "$AGENT_CMD_JSON" --timeout "${STEP_TIMEOUT:-600}"; then
  echo "（链路未在超时内到达签署点，见上方诊断）" >&2
fi

echo "--- 签署前状态 ---"
python3 - "$PROJ" <<'PY'
import json,os,sys
p=os.path.join(sys.argv[1],"gameflow","stages","01.json")
d=json.load(open(p)); print("stage1:", d["status"], "| review:", (d.get("currentReview") or {}).get("verdict"))
rp=os.path.join(sys.argv[1],"gameflow","reviews","1")
print("审查报告:", os.listdir(rp) if os.path.isdir(rp) else "(无)")
PY
echo "（下一步：人工在前端审阅警告并签署；或脚本继续追签）"
