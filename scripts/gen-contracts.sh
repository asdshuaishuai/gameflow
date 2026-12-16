#!/bin/sh
# 从 Go 契约重新生成前端类型（M5：消除手写镜像）。
#
# 什么时候要跑：改了 internal/contract/commands.go 之后。
# 忘了跑会被测试抓住（TestGeneratedTSIsUpToDate）。
set -e
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

OUT="frontend/src/bridge/generated.ts"
go run ./cmd/gameflow-core --dump-contract ts > "$OUT.tmp"
mv "$OUT.tmp" "$OUT"
echo "已生成 $OUT（$(grep -c '": {' "$OUT") 条命令）"
