#!/bin/sh
# 构建发布产物（M5 分发）：多平台二进制 + 版本注入 + 校验和。
#
# 用法：
#   ./scripts/build-release.sh [版本号]
#
# 不传版本号时从 git 推导（git describe --tags），再退化为日期版本。
# 产物落在 dist/，同时生成 SHA256SUMS 与 build-info.json。
set -e

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

MODULE="gameflow"
OUT_DIR="${OUT_DIR:-dist}"
# 构建错误日志不写 /tmp（曾经因 /tmp 满导致构建"失败"但看不到原因）。
ERR_LOG_DIR="${ERR_LOG_DIR:-$OUT_DIR}"
mkdir -p "$ERR_LOG_DIR"
TARGETS="${TARGETS:-linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64}"

# —— 版本信息 ——
VERSION="${1:-}"
if [ -z "$VERSION" ]; then
  if git rev-parse --git-dir >/dev/null 2>&1; then
    VERSION="$(git describe --tags --always --dirty 2>/dev/null || echo "")"
  fi
fi
[ -n "$VERSION" ] || VERSION="$(date -u +%Y%m%d)-dev"

COMMIT="unknown"
if git rev-parse --git-dir >/dev/null 2>&1; then
  COMMIT="$(git rev-parse --short HEAD 2>/dev/null || echo unknown)"
  if ! git diff --quiet 2>/dev/null; then
    COMMIT="${COMMIT}-dirty"
  fi
fi
BUILD_TIME="$(date -u +%Y-%m-%dT%H:%M:%SZ)"

LDFLAGS="-s -w \
  -X ${MODULE}/internal/version.Version=${VERSION} \
  -X ${MODULE}/internal/version.Commit=${COMMIT} \
  -X ${MODULE}/internal/version.BuildTime=${BUILD_TIME}"

echo "版本   : ${VERSION}"
echo "提交   : ${COMMIT}"
echo "构建时间: ${BUILD_TIME}"
echo "目标   : ${TARGETS}"
echo

rm -rf "$OUT_DIR"
mkdir -p "$OUT_DIR"

# 要构建的命令（Core 与 MCP 工具是分发必需；mock agent 只在开发用，不打包）
BINARIES="gameflow-core gameflow-tools"

fail=0
for target in $TARGETS; do
  GOOS="${target%/*}"
  GOARCH="${target#*/}"
  ext=""
  [ "$GOOS" = "windows" ] && ext=".exe"

  for bin in $BINARIES; do
    name="${bin}-${VERSION}-${GOOS}-${GOARCH}${ext}"
    if CGO_ENABLED=0 GOOS="$GOOS" GOARCH="$GOARCH" \
       go build -trimpath -ldflags "$LDFLAGS" -o "${OUT_DIR}/${name}" "./cmd/${bin}" 2>"$ERR_LOG_DIR/build-err.txt"; then
      size=$(wc -c < "${OUT_DIR}/${name}" | tr -d ' ')
      printf "  ok  %-56s %8s bytes\n" "$name" "$size"
    else
      echo "  FAIL ${name}"
      head -3 "$ERR_LOG_DIR/build-err.txt"
      fail=1
    fi
  done
done

if [ "$fail" -ne 0 ]; then
  echo
  echo "构建失败：至少一个目标出错" >&2
  exit 1
fi

# —— 校验和 ——
(cd "$OUT_DIR" && sha256sum ./* > SHA256SUMS 2>/dev/null || shasum -a 256 ./* > SHA256SUMS)

# —— 构建信息 ——
cat > "$OUT_DIR/build-info.json" <<EOF
{
  "version": "${VERSION}",
  "commit": "${COMMIT}",
  "buildTime": "${BUILD_TIME}",
  "targets": "$(echo $TARGETS | tr ' ' ',')",
  "binaries": "$(echo $BINARIES | tr ' ' ',')",
  "goVersion": "$(go version | awk '{print $3}')"
}
EOF

echo
echo "产物目录: ${OUT_DIR}/"
ls -1 "$OUT_DIR" | head -20
echo
echo "校验和: ${OUT_DIR}/SHA256SUMS"
echo "构建信息: ${OUT_DIR}/build-info.json"
