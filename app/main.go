// tp-agt — 内网 Claude Agent 单二进制 CLI 工具
//
// 一个 Go 单文件可执行程序：
//  1. 内置 Anthropic→OpenAI 协议转换服务（监听 127.0.0.1 随机端口）
//  2. 内嵌 Claude Code 引擎（go:embed，原生二进制）
//  3. 启动时解压引擎 → exec claude，ANTHROPIC_BASE_URL 指向内置转换服务
//
// 效果：直接调用内网 OpenAI 兼容 LLM API，无需部署 api-gate、无需 Docker。
package main

import (
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"

	"tp-agt/agent"
	"tp-agt/config"
)

func main() {
	// 1. 加载配置
	cfg, err := config.Load(config.FindPath())
	if err != nil {
		fmt.Fprintf(os.Stderr, "[tp-agt] 配置错误: %v\n", err)
		os.Exit(1)
	}

	// 2. 解压内嵌 claude 引擎到 exe 所在目录下的 .cache（避免 /tmp 的 noexec/tmpfs 限制）。
	//     固定目录 + 复用，避免每次启动重复解压、产生 tp-agt-* 随机目录。
	enginePath, err := agent.ExtractEngine(engineBlob, EngineFileName, agent.ExeDir())
	if err != nil {
		fmt.Fprintf(os.Stderr, "[tp-agt] 解压引擎失败: %v\n", err)
		os.Exit(1)
	}

	// 2.5 使用固定的持久 Claude 配置目录（ELF 所在目录下的 .tp-agt-claude）。
	//     既屏蔽宿主 ~/.claude 的配置（settings.json 的 env 覆盖），
	//     又能持久保存引擎状态（主题、目录信任、onboarding 等）。
	configDir, err := agent.EnsureConfigDir(agent.ExeDir(), ".tp-agt-claude")
	if err != nil {
		fmt.Fprintf(os.Stderr, "[tp-agt] 创建配置目录失败: %v\n", err)
		os.Exit(1)
	}

	// 2.6 把程序自身的日志重定向到 exe 所在目录下的 tp-agt.log，
	//     避免污染 claude 引擎的终端交互；日志持久保留，便于事后排查。
	logWriter, logPath, err := agent.OpenLogFile(agent.ExeDir(), "tp-agt.log")
	if err != nil {
		fmt.Fprintf(os.Stderr, "[tp-agt] 打开日志文件失败: %v\n", err)
		os.Exit(1)
	}
	defer logWriter.Close()
	slog.SetDefault(slog.New(slog.NewTextHandler(logWriter, nil)))

	// 3. 启动内置 Anthropic→OpenAI 转换服务（监听 127.0.0.1 随机端口）
	adapterPort, err := agent.StartAdapter(cfg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[tp-agt] 启动内置转换服务失败: %v\n", err)
		os.Exit(1)
	}

	// 记录最终生效的 LLM 配置到日志文件（key 脱敏），便于排查“配置没生效”的问题
	agent.PrintLLMConfig(logWriter, cfg, adapterPort, configDir, logPath)

	// 4. 构造 claude 引擎环境变量：base_url 指向内置转换服务
	env := agent.BuildEngineEnv(cfg, adapterPort, configDir)

	// 5. exec claude，stdin/stdout/信号完全透传。权限模式不干预，保持引擎默认。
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
