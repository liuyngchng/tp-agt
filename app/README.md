# tp-agt

内网 **Claude Agent 交互式 CLI 工具** —— 单二进制 / Docker 镜像，直接调 OpenAI 兼容 LLM API，**无需部署 api-gate**。

## 核心特性

- **内置 Anthropic→OpenAI 协议转换**：把 claude 引擎的 Anthropic 请求实时转成 OpenAI 格式转发上游，不再需要独立的 api-gate 服务
- **单二进制交付**：Go 编译，内嵌 ~384MB claude 引擎 + 协议转换，一个文件跑起来就是完整 CLI
- **可选 Docker 镜像**：带 Python 3 + 数据库驱动（MySQL/PostgreSQL/Oracle）+ 常用工具链，`docker run` 即用

## 工作原理

```
./tp-agt-linux-amd64（或 docker run tp-agt）
        │
        ├─ 启动内置协议转换服务（127.0.0.1 随机端口，Anthropic→OpenAI）
        ├─ 解压内嵌 claude 引擎到临时目录
        ├─ ANTHROPIC_BASE_URL 指向内置转换服务
        └─ exec claude → 交互式 REPL
             │
             └─ claude 发 Anthropic 请求 → 内置转换 → OpenAI 上游 API
```

一句话：**你在终端跟它聊天，它自己写脚本、查数据库、调接口、处理文件，全程只依赖一个 OpenAI 兼容的 LLM API。**

## 快速开始

### 方式一：单二进制（裸机）

```bash
# 1. 准备引擎（首次）
cp /home/rd/workspace/dp-agt/node_modules/@anthropic-ai/claude-agent-sdk-linux-x64/claude engine/claude

# 2. 填写配置
# 编辑 cfg.yml，填 llm.base_url（OpenAI 兼容 API 地址）、llm.api_key、llm.model

# 3. 编译（约 1-2 分钟，产出 ~391MB 静态链接单文件，无任何 OS 动态库依赖）
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o tp-agt-linux-amd64 .

# 4. 上传到内网服务器，运行
./tp-agt-linux-amd64              # 交互式 REPL
./tp-agt-linux-amd64 -p "读取 sales.xlsx 并统计"   # 非交互执行
```

### 方式二：Docker 镜像

```bash
# 1. 准备引擎 + 编译二进制
cp /home/rd/workspace/dp-agt/node_modules/@anthropic-ai/claude-agent-sdk-linux-x64/claude engine/claude
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o tp-agt-linux-amd64 .

# 2. 构建镜像（内含 Python + 数据库驱动 + 工具链）
./build.sh

# 3. 导出传到内网
docker save tp-agt:0.1.0 | gzip > tp-agt-0.1.0.tar.gz
docker load < tp-agt-0.1.0.tar.gz

# 4. 运行
docker run -it --rm -v /data/workspace:/workspace tp-agt:0.1.0
docker run -it --rm -v /data/workspace:/workspace tp-agt:0.1.0 -p "读取 db.csv 并统计"
```

## 配置说明（cfg.yml）

```yaml
llm:
  base_url: "http://192.168.1.104:17001"   # OpenAI 兼容 API 地址【必填】
  api_key: "sk-xxx"                          # 上游 API key【必填】
  model: "deepseek-v4-pro"                   # 默认模型【必填】

  # 各档位模型（可留空，留空回退到 model）
  opus_model: ""
  sonnet_model: ""
  haiku_model: ""
  subagent_model: ""

  effort_level: "max"        # low/medium/high/xhigh/max
  timeout_ms: 600000         # 上游单请求超时
```

**关键点**：`base_url` 填 **OpenAI 兼容的 API 地址**（如 `/v1/chat/completions` 的上游），不是 Anthropic 协议的网关。协议转换由 tp-agt 内置完成。

## 数据库 / 凭据怎么传给 agent

**原则：敏感信息走环境变量，不写进 cfg.yml（会打进镜像），不写进 prompt。**

agent 通过 Bash 工具能读到容器内环境变量。`docker run -e` 传入：

```bash
docker run -it --rm \
  -v /data/workspace:/workspace \
  -e MYSQL_HOST=192.168.1.10 \
  -e MYSQL_USER=readonly \
  -e MYSQL_PWD='密码' \
  tp-agt:0.1.0
```

对话里告诉 agent「用环境变量 MYSQL_HOST/MYSQL_USER/MYSQL_PWD 连库」即可。

## 预装能力（Docker 镜像内）

| 类型 | 内容 |
|------|------|
| 数据库驱动 | pymysql（MySQL）、psycopg2-binary（PostgreSQL）、oracledb（Oracle thin） |
| 数据处理 | pandas、openpyxl、xlrd |
| HTTP | requests、curl |
| 工具链 | git、jq、ripgrep、sqlite3、unzip、vim |

agent 通过 Bash 直接调用：`python3 -c "import pymysql; ..."` 或 `python3 /workspace/script.py`。

## 目录结构

```
tp-agt/
├── main.go             # 入口：起转换服务 + exec claude
├── config/             # cfg.yml 加载
├── converter/          # Anthropic↔OpenAI 协议转换（含 SSE 流式、tool use）
├── handler/            # /v1/messages 等 HTTP 端点
├── engine/claude       # claude 引擎（~384MB，.gitignore 忽略）
├── cfg.yml             # OpenAI API 配置
├── Dockerfile          # 镜像定义
├── build.sh            # 镜像构建脚本
├── requirements.txt    # Python 依赖
└── README.md
```

## ⚠️ 安全注意

- 工具以 **bypass 权限** 运行，agent 可执行容器内任意命令、读写挂载目录任意文件
- 只在可信内网、用只读数据库账号运行
- 敏感凭据走 `docker run -e`，别写进 cfg.yml 或 prompt

## 常见问题

**Q: 改了 cfg.yml 要重新构建吗？**
单二进制：改 cfg.yml 后重启即可（二进制读运行目录的 cfg.yml）。Docker：cfg.yml 打进镜像需重打，或 `-v ./cfg.yml:/app/cfg.yml:ro` 挂载覆盖。

**Q: 怎么确认请求走的是内置转换而非别的网关？**
启动后内置转换服务会打印 `forward to <upstream>/chat/completions` 日志，看它指向的是你 cfg.yml 里的 base_url 即可。

**Q: 内网离线怎么构建？**
有网机器 `pip download -d wheels -r requirements.txt` 后拷入内网，Dockerfile 改 `--no-index --find-links`。基础镜像也需 `docker save` 传内网。

**Q: 想换 claude 引擎版本？**
替换 `engine/claude` 后重新 `go build`。
