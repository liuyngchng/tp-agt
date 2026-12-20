# tp-agt-web

内网 **Claude Agent Web 终端工具** —— 单二进制，浏览器里获得与 CLI 完全一致的交互式终端体验，直接调 OpenAI 兼容 LLM API，**无需部署 api-gate**。

与 `../app`（CLI 版）共用同一套引擎 + 协议转换，区别仅在于：CLI 版 `exec claude` 透传宿主终端，本版把 claude 跑在 PTY 里、通过 WebSocket 桥接到浏览器 xterm.js。

## 核心特性

- **浏览器即终端**：内置 xterm.js，Claude Code 的 TUI（多行输入、diff 确认、权限弹窗、工具调用回显）100% 复刻，无需 ssh 进服务器
- **单二进制交付**：Go 编译，内嵌 claude 引擎 + 前端静态资源 + Anthropic→OpenAI 协议转换，一个文件跑起来
- **端口可配置**：命令行 `-port`（或 `-listen`），或环境变量 `PORT`
- **会话保活**：浏览器关闭/刷新后重连复用同一引擎会话（`-once` 可改为会话结束即退出）

## 快速开始（Linux 裸机）

```bash
# 1. 准备引擎（与 app 版相同，从 SDK 复制）
cp /path/to/claude-agent-sdk-linux-x64/claude engine/claude

# 2. 填写配置
cp cfg.template.yml cfg.yml   # 填 base_url / api_key / model

# 3. 编译（静态链接，无任何 OS 动态库依赖）
./build.sh                    # 或 ./build.sh garble（混淆）

# 4. 部署运行
./dist/tp-agt-web-linux-amd64                       # 默认 0.0.0.0:21005
./dist/tp-agt-web-linux-amd64 -port 18080           # 指定端口
./dist/tp-agt-web-linux-amd64 -listen 127.0.0.1:8080 # 仅本机访问
./dist/tp-agt-web-linux-amd64 -workdir /data/ws     # 指定 agent 工作目录
```

浏览器打开 `http://<服务器IP>:21005` 即可。

## 命令行参数

| 参数 | 说明 | 默认 |
|------|------|------|
| `-port` | HTTP 监听端口，如 `18080`（等价于 `-listen :18080`） | —（未指定时用 `-listen` 或默认地址） |
| `-listen` | HTTP 监听地址，如 `:21005` 或 `127.0.0.1:21005`（不能与 `-port` 同用） | `0.0.0.0:21005`（可用 `PORT` 环境变量覆盖） |
| `-config` | cfg.yml 路径 | 自动查找（`DP_CLI_CONFIG` → `./cfg.yml` → `./data/cfg.yml`） |
| `-workdir` | agent 工作目录 | exe 所在目录 |
| `-once` | 会话结束后退出进程 | `false`（保持运行） |
| `-log-level` | 日志级别 | `info` |

## 配置（cfg.yml）

与 app 版完全一致：

```yaml
llm:
  base_url: "http://192.168.1.104:17001"   # OpenAI 兼容 API 地址【必填】
  api_key: "sk-xxx"
  model: "deepseek-v4-pro"
  # opus_model / sonnet_model / haiku_model / subagent_model 可留空
  effort_level: "max"
  timeout_ms: 600000
```

## 工作原理

```
浏览器 xterm.js
   │  WebSocket /ws（输入/输出/尺寸）
   ▼
tp-agt-web（单二进制）
   ├─ PTY 会话：exec claude（ANTHROPIC_BASE_URL → 内置转换服务）
   ├─ 内置协议转换服务（127.0.0.1 随机端口，Anthropic→OpenAI）
   └─ 静态资源（xterm.js / index.html，go:embed）
```

## 目录结构

```
web/
├── main.go            # 入口：起转换服务 + HTTP/WebSocket + PTY 会话
├── pty_session/       # PTY 会话管理（引擎进程桥接）
├── agent/             # 与 app 版共用的引擎粘合逻辑
├── config/            # cfg.yml 加载
├── converter/         # Anthropic↔OpenAI 协议转换
├── handler/           # /v1/messages 等 HTTP 端点
├── static/            # xterm.js + index.html（go:embed）
├── engine/claude      # claude 引擎（.gitignore 忽略）
├── cfg.template.yml
├── build.sh
└── README.md
```

## ⚠️ 安全注意

- **默认无认证**，`0.0.0.0` 监听意味着任何能访问该端口的人都能让 agent 执行任意命令。仅建议在可信内网使用；如需限制，用 `-listen 127.0.0.1:PORT` 或加一层内网防火墙/VPN。
- 工具以 **bypass 权限** 运行，agent 可执行机器内任意命令、读写工作目录任意文件。
- 敏感凭据走环境变量，别写进 cfg.yml 或 prompt。
