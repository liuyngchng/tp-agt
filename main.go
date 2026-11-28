// tp-agt — 内网 Claude Agent 单二进制 CLI 工具
//
// 一个 Go 单文件可执行程序：
//  1. 内置 Anthropic→OpenAI 协议转换服务（监听 127.0.0.1 随机端口）
//  2. 内嵌 Claude Code 引擎（go:embed，293MB 原生二进制）
//  3. 启动时解压引擎 → exec claude，ANTHROPIC_BASE_URL 指向内置转换服务
//
// 效果：直接调用内网 OpenAI 兼容 LLM API，无需部署 api-gate、无需 Docker。
package main

import (
	"embed"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"

	"tp-agt/config"
	"tp-agt/handler"
)

//go:embed engine/claude
var engineFS embed.FS

func main() {
	// 1. 加载配置
	cfg, err := config.Load(config.FindPath())
	if err != nil {
		fmt.Fprintf(os.Stderr, "[tp-agt] 配置错误: %v\n", err)
		os.Exit(1)
	}

	// 2. 解压内嵌 claude 引擎到临时目录
	enginePath, tmpDir, err := extractEngine()
	if err != nil {
		fmt.Fprintf(os.Stderr, "[tp-agt] 解压引擎失败: %v\n", err)
		os.Exit(1)
	}
	defer os.RemoveAll(tmpDir)

	// 3. 启动内置 Anthropic→OpenAI 转换服务（监听 127.0.0.1 随机端口）
	adapterPort, err := startAdapter(cfg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[tp-agt] 启动内置转换服务失败: %v\n", err)
		os.Exit(1)
	}

	// 4. 构造 claude 引擎环境变量：base_url 指向内置转换服务
	env := buildEngineEnv(cfg, adapterPort)

	// 5. exec claude，stdin/stdout/信号完全透传
	cmd := exec.Command(enginePath, os.Args[1:]...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Env = env

	sigCh := make(chan os.Signal, 16)
	signal.Notify(sigCh)
	go func() {
		for sig := range sigCh {
			if cmd.Process != nil {
				_ = cmd.Process.Signal(sig)
			}
		}
	}()

	if err := cmd.Run(); err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			os.Exit(exitErr.ExitCode())
		}
		fmt.Fprintf(os.Stderr, "[tp-agt] 启动 claude 失败: %v\n", err)
		os.Exit(1)
	}
}

// startAdapter 在 127.0.0.1 上启动内置转换服务，返回监听端口。
// 只监听本机回环地址，不对外暴露。
func startAdapter(cfg *config.Config) (int, error) {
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
			fmt.Fprintf(os.Stderr, "[tp-agt] 内置转换服务异常: %v\n", err)
		}
	}()

	return port, nil
}

// buildEngineEnv 构造 claude 引擎环境变量。
//
// 所有 LLM 相关环境变量强制来自 cfg.yml（或程序内置默认值），
// 彻底屏蔽宿主机已有的 ANTHROPIC_* 干扰——否则单二进制换个服务器跑，
// 宿主机残留的 ANTHROPIC_BASE_URL / ANTHROPIC_MODEL 会把引擎导向别处，
// 绕过内置协议转换。
func buildEngineEnv(cfg *config.Config, adapterPort int) []string {
	env := os.Environ()

	force := func(k, v string) {
		env = append(env, k+"="+v)
	}

	llm := cfg.LLM
	// 关键：claude 引擎走内置转换服务（回环地址），而不是直连 OpenAI
	force("ANTHROPIC_BASE_URL", "http://127.0.0.1:"+strconv.Itoa(adapterPort))
	// 内置转换服务不校验 key，但 claude 引擎要求有 token 才走私有网关模式，给个占位
	force("ANTHROPIC_AUTH_TOKEN", "tp-agt-internal")

	// 模型映射：opus/sonnet/haiku 留空时回退到默认 model
	force("ANTHROPIC_MODEL", llm.Model)
	force("ANTHROPIC_DEFAULT_OPUS_MODEL", or(llm.OpusModel, llm.Model))
	force("ANTHROPIC_DEFAULT_SONNET_MODEL", or(llm.SonnetModel, llm.Model))
	force("ANTHROPIC_DEFAULT_HAIKU_MODEL", or(llm.HaikuModel, llm.Model))
	force("CLAUDE_CODE_SUBAGENT_MODEL", or(llm.SubagentModel, llm.Model))
	force("CLAUDE_CODE_EFFORT_LEVEL", llm.EffortLevel)
	force("API_TIMEOUT_MS", strconv.Itoa(llm.TimeoutMS))

	// 私有部署优化
	force("CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", "1")
	force("CLAUDE_CODE_ATTRIBUTION_HEADER", "0")
	force("CLAUDE_CODE_AUTO_MODE_SERVER", "0")

	// 清掉可能让引擎绕过内置转换服务的官方 key
	force("ANTHROPIC_API_KEY", "")

	return env
}

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// extractEngine 把内嵌 claude 引擎解压到临时目录，返回可执行路径和临时目录。
func extractEngine() (enginePath, tmpDir string, err error) {
	src, err := engineFS.Open("engine/claude")
	if err != nil {
		return "", "", err
	}
	defer src.Close()

	dir, err := os.MkdirTemp("", "tp-agt-*")
	if err != nil {
		return "", "", err
	}
	dstPath := filepath.Join(dir, "claude")
	dst, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY, 0o755)
	if err != nil {
		os.RemoveAll(dir)
		return "", "", err
	}
	if _, err := io.Copy(dst, src); err != nil {
		dst.Close()
		os.RemoveAll(dir)
		return "", "", err
	}
	if err := dst.Close(); err != nil {
		os.RemoveAll(dir)
		return "", "", err
	}
	return dstPath, dir, nil
}
