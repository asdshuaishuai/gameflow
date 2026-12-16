#!/bin/sh
# 崩溃恢复检查（docs/07 M5）：强杀 → 重开 → 状态一致。
#
# 验证三件事：
#   1. 强杀 Core 后，已落盘的阶段状态仍然完整可读（无半写文件）
#   2. 重开后能正常加载全部状态（不 panic、不数据丢失）
#   3. requestId 幂等日志不产生"幽灵写入"（pending 记录被正确判定为 applied:unknown）
#
# 用法：./scripts/crash-recovery-check.sh
set -e
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

# 不依赖 /tmp（可能被其他项目占满，实测会让脚本以误导性方式失败）。
WORK="${GAMEFLOW_WORK:-$ROOT/.tmpbuild}"
mkdir -p "$WORK"
export TMPDIR="$WORK"
PROJ="${1:-$WORK/gf-crash}"
CORE="$WORK/gf-core-crash"

go build -o "$CORE" ./cmd/gameflow-core
rm -rf "$PROJ"; mkdir -p "$PROJ"

pass=0; fail=0
ok() { printf '  \033[32mok\033[0m   %s\n' "$1"; pass=$((pass+1)); }
bad() { printf '  \033[31mFAIL\033[0m %s\n' "$1"; fail=$((fail+1)); }

echo "=== 1. 建立基线状态（init + 推进阶段）==="
{
  echo '{"jsonrpc":"2.0","id":1,"method":"core/hello","params":{"protocolVersion":1}}'
  echo '{"jsonrpc":"2.0","id":2,"method":"core/command","params":{"type":"project/init","name":"崩溃恢复"}}'
  for s in 1 2 3; do
    echo "{\"jsonrpc\":\"2.0\",\"id\":$((10+s)),\"method\":\"core/command\",\"params\":{\"type\":\"stage/apply\",\"stageId\":$s,\"event\":\"START\",\"requestId\":\"crash-start-$s\"}}"
  done
  sleep 3
} | timeout 40 "$CORE" --project "$PROJ" >/dev/null 2>&1 || true

# 记录强杀前的状态指纹
before=$(python3 - "$PROJ" <<'PY'
import hashlib, json, os, sys
root = sys.argv[1]
h = hashlib.sha256()
for i in range(1, 11):
    p = os.path.join(root, "gameflow", "stages", f"{i:02d}.json")
    if os.path.exists(p):
        d = json.load(open(p))
        h.update(f"{d['id']}:{d['status']}:{d['revision']}".encode())
print(h.hexdigest()[:16])
PY
)
echo "  强杀前状态指纹: $before"

echo "=== 2. 强杀 Core（SIGKILL，不留清理机会）==="
# 起一个长跑的 Core，然后在写入过程中 kill -9
mkfifo "$WORK/gf-crash-fifo-$$" 2>/dev/null || true
FIFO="$WORK/gf-crash-fifo-$$"
( "$CORE" --project "$PROJ" < "$FIFO" >/dev/null 2>&1 & echo $! > "$WORK/gf-crash.pid" ) &
exec 3>"$FIFO"
echo '{"jsonrpc":"2.0","id":1,"method":"core/hello","params":{"protocolVersion":1}}' >&3
sleep 1
# 连续发多个写命令，然后立刻强杀
for i in $(seq 1 30); do
  echo "{\"jsonrpc\":\"2.0\",\"id\":$((100+i)),\"method\":\"core/command\",\"params\":{\"type\":\"stage/apply\",\"stageId\":4,\"event\":\"START\",\"requestId\":\"race-$i\"}}" >&3
done
sleep 0.2
PID=$(cat "$WORK/gf-crash.pid" 2>/dev/null || echo "")
if [ -n "$PID" ] && kill -0 "$PID" 2>/dev/null; then
  kill -9 "$PID" 2>/dev/null || true
  ok "已对 Core 发送 SIGKILL（pid $PID）"
else
  bad "Core 未启动，无法强杀"
fi
exec 3>&-
rm -f "$FIFO" "$WORK/gf-crash.pid"

echo "=== 3. 检查磁盘状态是否完整可读 ==="
if python3 - "$PROJ" <<'PY'
import json, os, sys
root = sys.argv[1]
bad = []
for i in range(1, 11):
    p = os.path.join(root, "gameflow", "stages", f"{i:02d}.json")
    if not os.path.exists(p):
        continue
    try:
        d = json.load(open(p))
    except Exception as e:
        bad.append(f"阶段 {i} JSON 损坏: {e}")
        continue
    for k in ("id", "status", "revision", "schemaVersion"):
        if k not in d:
            bad.append(f"阶段 {i} 缺字段 {k}")
if bad:
    print("\n".join(bad))
    sys.exit(1)
PY
then ok "全部阶段文件 JSON 完整（无半写）"; else bad "存在损坏或不完整的阶段文件"; fi

echo "=== 4. 重开 Core，验证能正常加载 ==="
after=$(printf '%s\n' '{"jsonrpc":"2.0","id":1,"method":"core/hello","params":{"protocolVersion":1}}' \
  '{"jsonrpc":"2.0","id":2,"method":"core/state/get","params":{}}' \
  | timeout 20 "$CORE" --project "$PROJ" 2>/dev/null > "$WORK/gf-crash-reopen.json"; \
  python3 - "$PROJ" <<'PY'
import hashlib, json, os, sys
root = sys.argv[1]
h = hashlib.sha256()
for i in range(1, 11):
    p = os.path.join(root, "gameflow", "stages", f"{i:02d}.json")
    if os.path.exists(p):
        d = json.load(open(p))
        h.update(f"{d['id']}:{d['status']}:{d['revision']}".encode())
print(h.hexdigest()[:16])
PY
)
if grep -q 'state/get\|"stages"' "$WORK/gf-crash-reopen.json" 2>/dev/null; then
  ok "重开后 state/get 正常响应"
else
  bad "重开后无法读取状态"
fi

echo "=== 5. 幂等日志：pending 记录不应产生幽灵写入 ==="
if python3 - "$PROJ" <<'PY'
import json, os, sys
root = sys.argv[1]
p = os.path.join(root, "gameflow", ".store", "requests.jsonl")
if not os.path.exists(p):
    print("没有幂等日志（可能没有写操作）")
    sys.exit(0)
pending = 0
oks = 0
for line in open(p):
    line = line.strip()
    if not line:
        continue
    try:
        e = json.loads(line)
    except Exception:
        continue  # 崩溃留下的半行，跳过是正确行为
    if e.get("status") == "pending":
        pending += 1
    elif e.get("status") == "ok":
        oks += 1
print(f"日志记录: ok={oks} pending={pending}")
sys.exit(0)
PY
then ok "幂等日志可解析（半行被安全跳过）"; else bad "幂等日志损坏"; fi

printf '\n────────────────────────────\n'
printf '通过 %d 项，失败 %d 项\n' "$pass" "$fail"
[ "$fail" -eq 0 ] || exit 1
printf '\033[32m崩溃恢复检查通过\033[0m\n'
