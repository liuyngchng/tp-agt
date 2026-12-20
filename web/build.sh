#!/usr/bin/env bash
# tp-agt-web Linux (amd64) 构建脚本
# 产出单二进制（内嵌 claude 引擎 + 前端静态资源 + 协议转换）
# 用法:
#   ./build.sh                          # 无混淆构建
#   ./build.sh garble                   # garble 混淆构建（需先 go install mvdan.cc/garble@v0.14.2）
#   VERSION=0.1.0 ./build.sh
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$SCRIPT_DIR"

NAME="${NAME:-tp-agt-web-linux-amd64}"
VERSION="${VERSION:-0.1.0}"
OUT="dist/${NAME}"
GARBLE="${GARBLE:-$HOME/go/bin/garble}"

# ---- 前置检查 ----
[[ -f "$SCRIPT_DIR/engine/claude" ]] || { echo "ERROR: 缺少 engine/claude（claude 引擎二进制，用于 go:embed）" >&2; exit 1; }
command -v go >/dev/null 2>&1 || { echo "ERROR: 未找到 go，请先安装 Go 1.24+" >&2; exit 1; }

mkdir -p dist

echo "=== 编译 ${NAME}（GOOS=linux GOARCH=amd64 CGO_ENABLED=0）==="
if [[ "${1:-}" == "garble" ]]; then
  [[ -x "$GARBLE" ]] || { echo "ERROR: 未找到 garble，请先: go install mvdan.cc/garble@v0.14.2" >&2; exit 1; }
  CGO_ENABLED=0 GOOS=linux GOARCH=amd64 "$GARBLE" -literals -tiny build -trimpath -ldflags "-s -w" -o "$OUT" .
else
  CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o "$OUT" .
fi

# 附上配置模板
cp "$SCRIPT_DIR/cfg.template.yml" "$SCRIPT_DIR/dist/cfg.yml"

echo ""
echo "=== 构建完成: ${OUT} ==="
echo "部署到内网 Linux 裸机："
echo "  cp ${NAME} cfg.yml /path/to/deploy/"
echo "  cd /path/to/deploy && ./${NAME}                       # 默认 0.0.0.0:21005"
echo "  cd /path/to/deploy && ./${NAME} -listen :18080        # 指定端口"
echo "  cd /path/to/deploy && ./${NAME} -workdir /data/ws     # 指定 agent 工作目录"
