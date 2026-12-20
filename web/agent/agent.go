// Package agent 提供 CLI 与 Web 版本共用的引擎运行粘合逻辑：
// 内置协议转换服务启动、引擎环境变量构造、引擎解压、配置/日志目录管理。
package agent

import (
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"tp-agt-web/config"
	"tp-agt-web/handler"
)

// ExeDir 返回当前可执行文件所在目录（符号链接已解析）。
// 引擎与配置目录都放在这里，避免依赖当前工作目录与 /tmp 的挂载特性。
func ExeDir() string {
	exe, err := os.Executable()
	if err != nil {
		// 兜底：定位失败时退回当前工作目录
		return "."
	}
	return filepath.Dir(exe)
}

// StartAdapter 在 127.0.0.1 上启动内置转换服务，返回监听端口。
// 只监听本机回环地址，不对外暴露。
func StartAdapter(cfg *config.Config) (int, error) {
	llm := cfg.LLM

	// 模型映射：请求里没指定 model 时，用配置的默认 model
	msgHandler := handler.NewMessagesHandler(llm.BaseURL, llm.APIKey, llm.Model, llm.TimeoutMS)
	modelsHandler := &handler.ModelsHandler{ModelName: llm.Model}

	mux := http.NewServeMux()
	mux.Handle("POST /v1/messages", msgHandler)
	mux.HandleFunc("POST /v1/messages/count_tokens", modelsHandler.CountTokens)
	mux.HandleFunc("GET /v1/models", modelsHandler.ListModels)
	mux.HandleFunc("GET /v1/models/{model_id}", modelsHandler.GetModel)
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		handler.Health(w, r, llm.Model, llm.BaseURL)
	})
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			handler.WriteError(w, http.StatusNotFound, "invalid_request_error", "not found")
			return
		}
		handler.Welcome(w, r, llm.Model, llm.BaseURL)
	})

	app := handler.CORSMiddleware(mux)

	// 绑定到 127.0.0.1 的随机可用端口
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("监听回环地址失败: %w", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port

	server := &http.Server{
		Handler:      app,
		ReadTimeout:  0,
		WriteTimeout: 0,
		IdleTimeout:  120_000_000_000, // 0 值更简单，这里用大值避免长流式被切断
	}

	go func() {
		if err := server.Serve(ln); err != nil && err != http.ErrServerClosed {
			slog.Error("[tp-agt] 内置转换服务异常", "err", err)
		}
	}()

	return port, nil
}

// BuildEngineEnv 构造 claude 引擎环境变量。
//
// 所有 LLM 相关环境变量强制来自 cfg.yml（或程序内置默认值），
// 彻底屏蔽宿主机已有的 ANTHROPIC_* 干扰——否则单二进制换个服务器跑，
// 宿主机残留的 ANTHROPIC_BASE_URL / ANTHROPIC_MODEL 会把引擎导向别处，
// 绕过内置协议转换。
//
// 同时通过 CLAUDE_CONFIG_DIR 把引擎配置目录指向固定持久目录，避免引擎
// 读取宿主 ~/.claude/settings.json 里的 env（settings.json 的 env 会覆盖
// 进程环境变量）。引擎的所有配置/状态（settings.json、.claude.json、
// projects、memory 等）均写到该目录，不使用宿主 ~/.claude 下的任何内容。
func BuildEngineEnv(cfg *config.Config, adapterPort int, configDir string) []string {
	// 1. 从宿主机环境出发，剔除所有 LLM/Claude 相关变量（相当于“清空”它们）
	env := make([]string, 0, len(os.Environ())+16)
	for _, kv := range os.Environ() {
		key := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			key = kv[:i]
		}
		if IsLLMEnvKey(key) {
			continue
		}
		env = append(env, kv)
	}

	force := func(k, v string) {
		env = append(env, k+"="+v)
	}

	llm := cfg.LLM
	// 2. 重新注入 cfg.yml 派生的值
	// 关键：claude 引擎走内置转换服务（回环地址），而不是直连 OpenAI
	force("ANTHROPIC_BASE_URL", "http://127.0.0.1:"+strconv.Itoa(adapterPort))
	// 内置转换服务不校验 key，但 claude 引擎要求有 token 才走私有网关模式，给个占位
	force("ANTHROPIC_AUTH_TOKEN", "tp-agt-internal")

	// 模型映射：给引擎的模型名带 "[1m]" 上下文后缀（上游真正调用时会由转换层剥掉）
	force("ANTHROPIC_MODEL", llm.EngineModel())
	force("ANTHROPIC_DEFAULT_OPUS_MODEL", llm.EngineOpusModel())
	force("ANTHROPIC_DEFAULT_SONNET_MODEL", llm.EngineSonnetModel())
	force("ANTHROPIC_DEFAULT_HAIKU_MODEL", llm.EngineHaikuModel())
	force("CLAUDE_CODE_SUBAGENT_MODEL", llm.EngineSubagentModel())
	force("CLAUDE_CODE_EFFORT_LEVEL", llm.EffortLevel)
	force("API_TIMEOUT_MS", strconv.Itoa(llm.TimeoutMS))

	// 私有部署优化
	force("CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", "1")
	force("CLAUDE_CODE_ATTRIBUTION_HEADER", "0")
	force("CLAUDE_CODE_AUTO_MODE_SERVER", "0")

	// 关键：把引擎配置目录固定到指定目录，不使用宿主 ~/.claude
	force("CLAUDE_CONFIG_DIR", configDir)

	// 清掉可能让引擎绕过内置转换服务的官方 key
	force("ANTHROPIC_API_KEY", "")

	return env
}

// IsLLMEnvKey 判断环境变量 key 是否属于 LLM/Claude 相关、需要被清除的范围。
func IsLLMEnvKey(key string) bool {
	up := strings.ToUpper(key)
	return strings.HasPrefix(up, "ANTHROPIC_") ||
		strings.HasPrefix(up, "CLAUDE_") ||
		up == "API_TIMEOUT_MS" ||
		up == "DP_CLI_CONFIG"
}

// EnsureConfigDir 在 dir 下创建固定的持久 Claude 配置目录，返回完整路径。
func EnsureConfigDir(dir, name string) (string, error) {
	d := filepath.Join(dir, name)
	if err := os.MkdirAll(d, 0o755); err != nil {
		return "", err
	}
	return d, nil
}

// OpenLogFile 在 dir 下创建（或覆盖）日志文件，返回写入器和完整路径。
func OpenLogFile(dir, name string) (*os.File, string, error) {
	logPath := filepath.Join(dir, name)
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return nil, "", fmt.Errorf("打开 %s: %w", logPath, err)
	}
	return f, logPath, nil
}

// PrintLLMConfig 把最终生效的 LLM 配置写入日志文件（api_key 脱敏），
// 用于确认 cfg.yml 是否真正被读取、上游 API 与模型名是否符合预期。
func PrintLLMConfig(w io.Writer, cfg *config.Config, adapterPort int, configDir, logPath string) {
	llm := cfg.LLM
	key := llm.APIKey
	masked := "<空>"
	if key != "" {
		if len(key) <= 8 {
			masked = "****"
		} else {
			masked = key[:4] + "****" + key[len(key)-4:]
		}
	}

	fmt.Fprintf(w, "[tp-agt] 配置来源: %s\n", config.FindPath())
	fmt.Fprintf(w, "[tp-agt] Claude 配置目录 (隔离 settings.json env): %s\n", configDir)
	fmt.Fprintf(w, "[tp-agt] 日志文件: %s\n", logPath)
	fmt.Fprintf(w, "[tp-agt] 上游 API 地址 (base_url): %s\n", llm.BaseURL)
	fmt.Fprintf(w, "[tp-agt] 上游 API key: %s\n", masked)
	fmt.Fprintf(w, "[tp-agt] 引擎 ANTHROPIC_BASE_URL: http://127.0.0.1:%d\n", adapterPort)
	fmt.Fprintf(w, "[tp-agt] 默认模型 (model): %s\n", llm.Model)
	fmt.Fprintf(w, "[tp-agt] 引擎模型 (ANTHROPIC_MODEL): %s\n", llm.EngineModel())
	fmt.Fprintf(w, "[tp-agt] 模型映射: opus=%s sonnet=%s haiku=%s subagent=%s\n",
		llm.EngineOpusModel(),
		llm.EngineSonnetModel(),
		llm.EngineHaikuModel(),
		llm.EngineSubagentModel())
	fmt.Fprintf(w, "[tp-agt] effort_level=%s timeout_ms=%d\n", llm.EffortLevel, llm.TimeoutMS)
}

// ExtractEngine 把内嵌 claude 引擎解压到 dir 下的固定 .cache 目录，
// 返回可执行路径。引擎文件名按平台区分：Linux 为 claude，Windows 为 claude.exe。
//
// 复用策略：如果 .cache/<fileName> 已存在且字节数与内嵌引擎一致，直接复用；
// 否则重新写入（覆盖）。这样既能避免每次启动重复解压，又能在引擎二进制
// 随程序更新时自动刷新。
func ExtractEngine(blob []byte, fileName, dir string) (string, error) {
	cacheDir := filepath.Join(dir, ".cache")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return "", err
	}
	dstPath := filepath.Join(cacheDir, fileName)

	// 已存在且大小一致 → 复用，避免无谓的重复写盘。
	if fi, statErr := os.Stat(dstPath); statErr == nil && fi.Size() == int64(len(blob)) {
		return dstPath, nil
	}

	if err := os.WriteFile(dstPath, blob, 0o755); err != nil {
		return "", err
	}
	return dstPath, nil
}

// SetEnv 在 env 切片中设置（或替换）指定 key 的值，返回新切片。
// 用于在 BuildEngineEnv 的基础上追加非 LLM 变量（如 TERM），避免重复。
func SetEnv(env []string, key, value string) []string {
	prefix := key + "="
	for i, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			env[i] = prefix + value
			return env
		}
	}
	return append(env, prefix+value)
}
