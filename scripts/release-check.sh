#!/bin/sh
# 发布前检查（M5）：一键跑全量回归 + 构建并验证产物。
#
# 用法：./scripts/release-check.sh [版本号]
#
# 检查项：
#   0. 环境健康（磁盘空间）——先跑，否则后面的失败会伪装成代码问题
#   1. gofmt / go vet / go test -race
#   2. 前端 tsc + vitest + build
#   3. 多平台构建 + 版本注入验证 + 产物可执行
#   4. 契约一致性（事件封闭集、命令契约）
#
# 任何一项失败即退出非零。
set -e

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

# 所有临时文件都放在仓库内，**完全不依赖 /tmp**。
#
# 为什么（第 86–87 轮实测）：/tmp 是 tmpfs，被其他项目占满到 99% 时
# 连 `bash -c` 都起不来（ENOSPC），而本脚本原本有 15 处往 /tmp 写日志——
# 于是"磁盘满"被报成"gofmt 失败/测试失败"，排查方向完全错了。
BUILD_TMP="$ROOT/.tmpbuild"
mkdir -p "$BUILD_TMP"
export TMPDIR="$BUILD_TMP"
LOG="$BUILD_TMP/logs"
mkdir -p "$LOG"
SMOKE="$BUILD_TMP/smoke"
VERSION="${1:-0.1.0}"

pass=0
fail=0
step() { printf '\n=== %s ===\n' "$1"; }
ok()   { printf '  \033[32mok\033[0m   %s\n' "$1"; pass=$((pass+1)); }
# skip 必须被计数并显式列出——否则"16 项全过"会掩盖"其中 2 项没跑"。
# 这是第 71 轮教训的延伸：允许跳过，但不允许悄悄跳过。
skipped=""
bad()  { printf '  \033[31mFAIL\033[0m %s\n' "$1"; fail=$((fail+1)); }

step "0. 环境健康（能否 fork + 磁盘空间）"
# 最直接的判据：能不能起一个子进程。
#
# 为什么先测这个（第 86–94 轮惨痛教训）：ENOSPC 的真实原因是
# 宿主进程虚拟地址空间膨胀到 1.41TB，导致 fork 被 overcommit 启发式拒绝。
# 此时 df 显示磁盘充足、MemAvailable 有 14GB、swap 有 400KB——
# 所有"间接指标"都正常，但任何子进程都起不来。
# 只查 df/swap 会得到"环境健康"的结论，然后所有后续检查都以
# 误导性方式失败（报成 gofmt 失败/测试失败）。
if sh -c 'exit 0' 2>/dev/null; then
  ok "能创建子进程（fork 可用）"
else
  bad "无法创建子进程（ENOSPC）——后续所有检查结果不可信，先解决环境问题"
fi

# 磁盘空间（次要，但构建 10 个产物 + 测试缓存约需 2GB）。
MIN_FREE_MB=2048
avail_kb=$(df -Pk "$ROOT" 2>/dev/null | awk 'NR==2{print $4}')
if [ -n "$avail_kb" ]; then
  avail_mb=$((avail_kb / 1024))
  if [ "$avail_mb" -ge "$MIN_FREE_MB" ]; then
    ok "磁盘空间 ${avail_mb}MB（≥ ${MIN_FREE_MB}MB）"
  else
    bad "磁盘空间不足：${avail_mb}MB < ${MIN_FREE_MB}MB（后续检查结果不可信）"
  fi
else
  bad "无法读取磁盘空间（df 失败）"
fi
# /tmp 也要看一眼：它不是本项目的依赖，但历史上把 shell 都拖死过。
tmp_avail_kb=$(df -Pk /tmp 2>/dev/null | awk 'NR==2{print $4}')
if [ -n "$tmp_avail_kb" ]; then
  tmp_mb=$((tmp_avail_kb / 1024))
  if [ "$tmp_mb" -ge 256 ]; then
    ok "/tmp 可用 ${tmp_mb}MB"
  else
    printf '  \033[33mskip\033[0m  /tmp 仅剩 %sMB（本项目不依赖它，但 shell 工具可能需要）\n' "$tmp_mb"
    skipped="${skipped}/tmp 空间偏低（${tmp_mb}MB）\n"
  fi
else
  # df 失败时不静默放过：读不到就是读不到，要让人看见。
  printf '  \033[33mskip\033[0m  无法读取 /tmp 空间（df 失败；本项目已不依赖 /tmp，但 shell 工具可能受影响）\n'
  skipped="${skipped}/tmp 空间不可读\n"
fi

step "1. Go 格式与静态检查"
# 注意：gofmt 无输出时 `grep -v` 返回 1，在 `set -e` 下会终止脚本。
# 必须显式 `|| true` 兜住——否则"全部格式正确"这个**好结果**会让脚本中途退出。
unformatted=$(gofmt -l . 2>/dev/null | grep -v '^tools/' | grep -v node_modules || true)
if [ -z "$unformatted" ]; then
  ok "gofmt"
else
  bad "gofmt（以下文件未格式化）"
  printf '%s\n' "$unformatted"
fi
if go vet ./... 2>/dev/null; then ok "go vet"; else bad "go vet"; fi

step "1b. Python 脚本静态检查"
# Go 有 go vet，Python 一直裸奔。第 111 轮实测：`real_loop_driver.py` 缺
# `import os`，直到真实链路跑到**签署那一步**才崩——前面几十分钟的 agent
# 调用全白费。这类错误 py_compile 抓不到（语法是对的），必须做名字解析。
if python3 ./scripts/check-python.py >"$LOG/gf-python.log" 2>&1; then
  ok "$(tail -1 "$LOG/gf-python.log")"
else
  bad "Python 脚本存在未定义名称（见下）"
  grep -E 'FAIL|第[0-9]+行' "$LOG/gf-python.log" | head -8
fi

step "1c. Python 脚本单元测试"
if python3 ./scripts/test_loop_driver.py >"$LOG/gf-pytests.log" 2>&1; then
  n=$(grep -oE 'Ran [0-9]+ tests' "$LOG/gf-pytests.log" | grep -oE '[0-9]+' || echo "?")
  ok "unittest（${n} 个用例）"
else
  bad "Python 单元测试失败"
  tail -8 "$LOG/gf-pytests.log"
fi

step "2. Go 测试（-race）"
if go test -race -count=1 ./... >"$LOG/gf-test.log" 2>&1; then
  n=$(grep -cE '^ok' "$LOG/gf-test.log" || echo 0)
  ok "go test -race（${n} 个包）"
else
  bad "go test -race"
  grep -E '^(FAIL|---)' "$LOG/gf-test.log" | head -10
fi

step "3. 前端"
if [ -d frontend/node_modules ]; then
  # 注意：必须用 `if subshell; then` 而不是 `subshell; if [ $? -eq 0 ]`。
  # 后者在 `set -e` 下：subshell 失败会**直接终止脚本**，
  # 根本走不到下面的 if 判断——"前端测试失败"会变成"脚本静默退出"。
  if ( cd frontend && export PATH="$HOME/.local/bin:$PATH" \
       && export COREPACK_HOME="${COREPACK_HOME:-$HOME/.cache/corepack}" \
       && pnpm test >"$LOG/gf-fe-test.log" 2>&1 ); then
    n=$(grep -oE 'Tests +[0-9]+ passed' "$LOG/gf-fe-test.log" | grep -oE '[0-9]+' | head -1 || true)
    ok "vitest（${n:-?} 个用例）"
  else
    bad "vitest"
    grep -E 'FAIL|Tests ' "$LOG/gf-fe-test.log" | head -8 || true
  fi
  if ( cd frontend && export PATH="$HOME/.local/bin:$PATH" \
       && export COREPACK_HOME="${COREPACK_HOME:-$HOME/.cache/corepack}" \
       && pnpm build >"$LOG/gf-fe-build.log" 2>&1 ); then
    ok "vite build"
  else
    bad "vite build"
    tail -5 "$LOG/gf-fe-build.log"
  fi
else
  # 不静默放过：记为"未验证"，并在汇总里明确列出。
  # 否则本脚本报"全部通过"时，前端两项实际没跑过。
  printf '  \033[33mskip\033[0m  前端依赖未安装（cd frontend && pnpm install）\n'
  skipped="${skipped}前端测试/构建（依赖未安装）\n"
fi

step "4. 多平台构建"
if ./scripts/build-release.sh "$VERSION" >"$LOG/gf-build.log" 2>&1; then
  n=$(grep -c '^  ok' "$LOG/gf-build.log" || echo 0)
  ok "构建 ${n} 个产物"
else
  bad "构建失败"
  tail -10 "$LOG/gf-build.log"
fi

step "5. 产物验证"
CORE_BIN="dist/gameflow-core-${VERSION}-linux-amd64"
if [ -x "$CORE_BIN" ]; then
  ver_out="$("$CORE_BIN" --version 2>&1)"
  case "$ver_out" in
    *"$VERSION"*) ok "版本注入（$ver_out）" ;;
    *) bad "版本未注入：$ver_out" ;;
  esac
  # 冒烟：hello 响应。
  # 注意：不能直接接 `head -1`——管道提前关闭会让进程收到 SIGPIPE，
  # 表现为"产物无响应"的假失败（实测踩到过）。先落到临时文件再取。
  mkdir -p "$SMOKE"
  printf '%s\n' '{"jsonrpc":"2.0","id":1,"method":"core/hello","params":{"protocolVersion":1}}' \
    | timeout 10 "$CORE_BIN" --project "$SMOKE" >"$LOG/gf-smoke-out.json" 2>/dev/null || true
  resp=$(head -1 "$LOG/gf-smoke-out.json")
  case "$resp" in
    *coreVersion*) ok "产物可执行（hello 响应正常）" ;;
    *) bad "产物无法正常响应（前 120 字符）：$(printf '%s' "$resp" | cut -c1-120)" ;;
  esac
  rm -rf "$SMOKE"
else
  bad "缺少产物 $CORE_BIN"
fi

step "6. 崩溃恢复（强杀 → 重开 → 状态一致）"
if ./scripts/crash-recovery-check.sh "$BUILD_TMP/crash" >"$LOG/gf-crash.log" 2>&1; then
  ok "崩溃恢复（4 项）"
else
  bad "崩溃恢复失败"
  grep -E 'FAIL|通过 ' "$LOG/gf-crash.log" | head -6
fi

step "7. 文档与实现一致性"
if python3 ./scripts/verify-manual.py >"$LOG/gf-manual.log" 2>&1; then
  ok "$(tail -1 "$LOG/gf-manual.log")"
else
  bad "用户手册与实现漂移"
  tail -6 "$LOG/gf-manual.log"
fi

step "8. 机器可读契约（--dump-contract）"
CORE_BIN="dist/gameflow-core-${VERSION}-linux-amd64"
if [ -x "$CORE_BIN" ]; then
  if "$CORE_BIN" --dump-contract json >"$LOG/gf-contract.json" 2>/dev/null \
     && python3 -c "import json;d=json.load(open('$LOG/gf-contract.json'));assert len(d['commands'])>30;assert d['schemaVersion']==1" 2>/dev/null; then
    n=$(python3 -c "import json;print(len(json.load(open('$LOG/gf-contract.json'))['commands']))")
    ok "契约导出可用（${n} 条命令）"
  else
    bad "契约导出失败或格式异常"
  fi
  if "$CORE_BIN" --dump-contract md >/dev/null 2>&1; then ok "Markdown 契约导出"; else bad "Markdown 导出失败"; fi
  if "$CORE_BIN" --dump-contract ts >"$LOG/gf-contract.ts" 2>/dev/null && [ -s "$LOG/gf-contract.ts" ]; then
    ok "TS 类型生成（$(grep -c '": {' "$LOG/gf-contract.ts") 条命令）"
  else
    bad "TS 类型生成失败"
  fi
else
  bad "缺少产物用于契约导出"
fi

step "9. 结项报告数据一致性"
if python3 ./scripts/verify-report.py >"$LOG/gf-report.log" 2>&1; then
  ok "$(tail -1 "$LOG/gf-report.log")"
else
  bad "结项报告数据过时（跑 python3 scripts/verify-report.py 看详情）"
  grep FAIL "$LOG/gf-report.log" | head -4
fi

step "10. 契约检查"
if [ -f dist/build-info.json ]; then ok "构建信息齐全"; else bad "缺少 build-info.json"; fi
if [ -s dist/SHA256SUMS ]; then ok "校验和已生成"; else bad "缺少 SHA256SUMS"; fi

printf '\n────────────────────────────\n'
printf '通过 %d 项，失败 %d 项\n' "$pass" "$fail"
if [ -n "$skipped" ]; then
  printf '\033[33m未验证（跳过）:\033[0m\n'
  printf "%b" "$skipped" | while IFS= read -r line; do
    [ -n "$line" ] && printf '  - %s\n' "$line"
  done
fi
if [ "$fail" -ne 0 ]; then
  printf '\033[31m发布检查未通过\033[0m\n'
  exit 1
fi
if [ -n "$skipped" ]; then
  # 有未验证项时不能说"全部通过"——那会让人以为覆盖完整。
  printf '\033[33m发布检查通过（但有未验证项，见上）\033[0m\n'
  exit 0
fi
printf '\033[32m发布检查全部通过\033[0m\n'
