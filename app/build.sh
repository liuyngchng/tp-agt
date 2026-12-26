#!/usr/bin/env bash
# tp-agt Docker 镜像构建脚本
# 用法:
#   ./build.sh                                   # 无代理构建
#   ./build.sh http_proxy=http://127.0.0.1:7890 https_proxy=http://127.0.0.1:7890
#   VERSION=0.1.0 ./build.sh
set -euo pipefail

# 国内网络环境强制走国内 Go 模块代理（可被外部 GOPROXY 覆盖）
export GOPROXY="${GOPROXY:-https://goproxy.cn,direct}"

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# build.sh 与 Dockerfile、engine/ 同在项目根目录；cfg.yml 是运行时配置，构建期不依赖。
PROJECT_ROOT="$SCRIPT_DIR"
IMAGE_NAME="${IMAGE_NAME:-tp-agt}"
TAG_VERSION="${VERSION:-0.1.0}"

# ---- garble 混淆编译（固定版本 v0.14.2，勿升级到最新版）----
GARBLE="${GARBLE:-$HOME/go/bin/garble}"

# ---- 解析代理参数 ----
HTTP_PROXY_VAL=""
HTTPS_PROXY_VAL=""
NO_PROXY_VAL=""
for arg in "$@"; do
  case "$arg" in
    http_proxy=*|HTTP_PROXY=*)   HTTP_PROXY_VAL="${arg#*=}" ;;
    https_proxy=*|HTTPS_PROXY=*) HTTPS_PROXY_VAL="${arg#*=}" ;;
    no_proxy=*|NO_PROXY=*)       NO_PROXY_VAL="${arg#*=}" ;;
    -h|--help)                  echo "用法: ./build.sh [http_proxy=.. https_proxy=.. no_proxy=..]"; exit 0 ;;
    *)                          echo "WARNING: 忽略未知参数 '$arg'" ;;
  esac
done
HTTP_PROXY_VAL="${HTTP_PROXY_VAL:-${HTTP_PROXY:-${http_proxy:-}}}"
HTTPS_PROXY_VAL="${HTTPS_PROXY_VAL:-${HTTPS_PROXY:-${https_proxy:-}}}"
NO_PROXY_VAL="${NO_PROXY_VAL:-${NO_PROXY:-${no_proxy:-}}}"

add_scheme() { local v="$1"; [[ -z "$v" || "$v" == *"://"* ]] && { printf '%s' "$v"; return; }; printf 'http://%s' "$v"; }
HTTP_PROXY_VAL="$(add_scheme "$HTTP_PROXY_VAL")"
HTTPS_PROXY_VAL="$(add_scheme "$HTTPS_PROXY_VAL")"

# 导出给本地 go build / garble 使用（Go 原生读取这些变量；CLI 参数传入的代理同样生效）。
# 空值无害：Go 将空 HTTP_PROXY/HTTPS_PROXY 视为直连。
export http_proxy="$HTTP_PROXY_VAL" https_proxy="$HTTPS_PROXY_VAL" no_proxy="$NO_PROXY_VAL"
export HTTP_PROXY="$HTTP_PROXY_VAL" HTTPS_PROXY="$HTTPS_PROXY_VAL" NO_PROXY="$NO_PROXY_VAL"

FULL_TAG="${IMAGE_NAME}:${TAG_VERSION}"
echo "=== Building ${FULL_TAG} ==="

DOCKER_BUILD_ARGS=()
[[ -n "$HTTP_PROXY_VAL" || -n "$HTTPS_PROXY_VAL" ]] && DOCKER_BUILD_ARGS=(
  --build-arg "HTTP_PROXY=$HTTP_PROXY_VAL"
  --build-arg "HTTPS_PROXY=$HTTPS_PROXY_VAL"
  --build-arg "NO_PROXY=$NO_PROXY_VAL"
)

# ---- 前置检查 ----
# 引擎只有一份根目录拷贝（../engine/claude），构建时硬链接到本模块 engine/，
# 避免 app 与 web 各自维护一份 ~294MB 的重复二进制。go:embed 不支持 symlink，
# 也不允许用 ../ 跨模块引用，所以用同分区硬链接（零额外磁盘）或跨分区复制。
SHARED_ENGINE="$SCRIPT_DIR/../engine/claude"
[[ -f "$SHARED_ENGINE" ]] || { echo "ERROR: 缺少 $SHARED_ENGINE（根目录唯一 claude 引擎，用于 go:embed）" >&2; exit 1; }
mkdir -p "$PROJECT_ROOT/engine"
if ! ln -f "$SHARED_ENGINE" "$PROJECT_ROOT/engine/claude" 2>/dev/null; then
  cp -f "$SHARED_ENGINE" "$PROJECT_ROOT/engine/claude"
fi

command -v go >/dev/null 2>&1 || { echo "ERROR: 未找到 go，请先安装 Go 1.24+" >&2; exit 1; }
[[ -x "$GARBLE" ]] || { echo "ERROR: 未找到 garble，请先安装: go install mvdan.cc/garble@v0.14.2" >&2; exit 1; }

# ---- 编译 linux 二进制（纯静态 + garble 混淆，内嵌 claude 引擎 + 内置协议转换）----
echo "=== 编译 tp-agt-linux-amd64（garble v0.14.2 混淆）==="
(
  cd "$PROJECT_ROOT"
  CGO_ENABLED=0 "$GARBLE" -literals -tiny build -o tp-agt-linux-amd64 .
) || { echo "ERROR: go build 失败" >&2; exit 1; }

if ! docker image inspect ubuntu:24.04 >/dev/null 2>&1; then
  echo "ERROR: 缺少 ubuntu:24.04 基础镜像，先 docker pull ubuntu:24.04" >&2
  exit 1
fi

docker buildx build \
  "${DOCKER_BUILD_ARGS[@]+"${DOCKER_BUILD_ARGS[@]}"}" \
  -t "$FULL_TAG" \
  -f "$SCRIPT_DIR/Dockerfile" \
  --load \
  "$PROJECT_ROOT"

docker image prune -f --filter "dangling=true" || true

BUILD_TS="$(date +%Y%m%d%H%M%S)"
TARBALL="$PROJECT_ROOT/tp-agt-linux-amd64.${BUILD_TS}.tar.gz"
rm -f "$PROJECT_ROOT"/tp-agt-linux-amd64.*.tar.gz
tar -czf "$TARBALL" -C "$PROJECT_ROOT" tp-agt-linux-amd64 cfg.template.yml

echo ""
echo "=== 构建完成: ${FULL_TAG} ==="
echo "导出镜像(拷到内网服务器 docker load):"
echo "  docker save ${FULL_TAG} | gzip > tp-agt-${TAG_VERSION}.tar.gz"
echo "运行（cfg.yml 是运行时配置，需挂载；缺失会启动失败）:"
echo "  docker run -it --rm -v /path/to/workspace:/workspace -v /path/to/cfg.yml:/workspace/cfg.yml:ro ${FULL_TAG}"
echo "  docker run -it --rm -v /path/to/workspace:/workspace -v /path/to/cfg.yml:/workspace/cfg.yml:ro ${FULL_TAG} -p '你的 prompt'"
echo ""
echo "说明: cfg.yml 参照 cfg.template.yml 填写 llm.base_url / api_key / model"
