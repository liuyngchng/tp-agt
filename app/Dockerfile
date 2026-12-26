# ============================================================================
# tp-agt 镜像：内网 Claude Agent 交互式 CLI 工具
# 内置 claude 引擎(go:embed) + Anthropic→OpenAI 协议转换 + Python + 数据库驱动
# 直接调 OpenAI 兼容 LLM API，无需部署 api-gate
#
# 构建前需先在宿主机编译出 tp-agt 二进制（go build），本 Dockerfile 只打包运行时。
# ============================================================================

FROM ubuntu:24.04

ARG HTTP_PROXY=""
ARG HTTPS_PROXY=""
ARG NO_PROXY=""
ARG http_proxy="$HTTP_PROXY"
ARG https_proxy="$HTTPS_PROXY"
ARG no_proxy="$NO_PROXY"

# ---- APT 代理（仅构建时）----
RUN if [ -n "$HTTP_PROXY" ]; then \
        echo 'Acquire::http::Proxy "'$HTTP_PROXY'";' > /etc/apt/apt.conf.d/01proxy; \
    fi; \
    if [ -n "$HTTPS_PROXY" ]; then \
        echo 'Acquire::https::Proxy "'$HTTPS_PROXY'";' >> /etc/apt/apt.conf.d/01proxy; \
    fi

ENV LANG=C.UTF-8 \
    LC_ALL=C.UTF-8 \
    TZ=Asia/Shanghai

# ---- 系统依赖 + 工具链 ----
# 这些是 agent 通过 Bash 工具能直接调用的东西，内网办公常用
RUN --mount=type=cache,target=/var/cache/apt,sharing=locked \
    --mount=type=cache,target=/var/lib/apt,sharing=locked \
    apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates \
    curl \
    git \
    jq \
    ripgrep \
    sqlite3 \
    unzip \
    vim-tiny \
    xz-utils \
    python3 \
    python3-pip \
    python3-venv \
    build-essential \
    libpq-dev \
    && rm -f /etc/apt/apt.conf.d/01proxy

# ---- Python 依赖 ----
WORKDIR /opt/tp-agt
COPY requirements.txt ./
RUN --mount=type=cache,target=/root/.cache/pip \
    pip3 install --no-cache-dir --break-system-packages -r requirements.txt

# ---- tp-agt 二进制（宿主机已编译好，内嵌 claude 引擎 + 内置协议转换）----
COPY tp-agt-linux-amd64 /usr/local/bin/tp-agt
RUN chmod +x /usr/local/bin/tp-agt

# ---- 配置（cfg.yml 是运行时配置，不打进镜像）----
# 运行时通过 -v /path/to/cfg.yml:/workspace/cfg.yml:ro 挂载；
# 程序启动时读不到 cfg.yml 会直接报错退出（见 config.Load）。

# ---- 工作目录：agent 的任务产物、会话历史落在这里，可挂载持久化 ----
WORKDIR /workspace
RUN mkdir -p /workspace

# ---- 环境 ----
# CLAUDE_CONFIG_DIR 指向工作目录内的持久配置（屏蔽宿主 ~/.claude）。
# 注意：不设 DP_CLI_CONFIG，让程序按 FindPath 默认顺序找 ./cfg.yml（即 /workspace/cfg.yml）。
ENV CLAUDE_CONFIG_DIR=/workspace/.claude-config

# ---- 入口：tp-agt 启动时自动起内置转换服务并 exec claude ----
# 默认进入交互式 REPL；非交互用 -p "prompt"
ENTRYPOINT ["/usr/local/bin/tp-agt"]
CMD []
