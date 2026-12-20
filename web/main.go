// tp-agt-web — 内网 Claude Agent 单二进制 Web 终端工具
//
// 与 CLI 版本同一套引擎/协议转换，但把「exec claude 透传终端」换成：
//  1. 启动内置 Anthropic→OpenAI 协议转换服务（监听 127.0.0.1 随机端口）
//  2. 解压内嵌 claude 引擎，跑在 PTY 里
//  3. 起一个 HTTP 服务：静态页面 + /ws WebSocket 桥接浏览器 xterm.js 与引擎 PTY
//
// 效果：浏览器里获得与 CLI 完全一致的交互式终端体验，监听端口可用命令行参数配置。
package main

import (
	"embed"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"sync"
	"time"

	"tp-agt-web/agent"
	"tp-agt-web/config"
	"tp-agt-web/pty_session"

	"github.com/gorilla/websocket"
)

//go:embed static
var staticFS embed.FS

// CLI 参数（部分可用环境变量兜底，便于容器编排）
var (
	flagListen   = flag.String("listen", "", "HTTP 监听地址，如 :21005 或 127.0.0.1:21005（默认 "+defaultListen()+")")
	flagPort     = flag.Int("port", 0, "HTTP 监听端口，如 18080（等价于 -listen :18080；不能与 -listen 同时使用）")
	flagConfig   = flag.String("config", "", "cfg.yml 路径（默认自动查找：DP_CLI_CONFIG → ./cfg.yml → ./data/cfg.yml）")
	flagWorkdir  = flag.String("workdir", "", "agent 工作目录（默认 exe 所在目录）")
	flagOnce     = flag.Bool("once", false, "会话结束后退出进程（默认保持运行，可刷新重开会话）")
	flagLogLevel = flag.String("log-level", "info", "日志级别: debug | info | warn | error")
)

const defaultPort = "21005"

// defaultListen 返回默认监听地址：优先 PORT 环境变量，否则 0.0.0.0:21005。
// 默认绑定 0.0.0.0，便于内网其他机器访问；如需仅本机访问，用 -listen 127.0.0.1:21005。
func defaultListen() string {
	if p := os.Getenv("PORT"); p != "" {
		return "0.0.0.0:" + p
	}
	return "0.0.0.0:" + defaultPort
}

func main() {
	flag.Parse()

	// 配置路径：命令行优先，其次环境变量，最后自动查找。
	configPath := *flagConfig
	if configPath == "" {
		configPath = config.FindPath()
	}

	cfg, err := config.Load(configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[tp-agt-web] 配置错误: %v\n", err)
		os.Exit(1)
	}

	// 日志：写 exe 旁 tp-agt-web.log，不污染 stdout。
	level := parseLevel(*flagLogLevel)
	logWriter, logPath, err := agent.OpenLogFile(agent.ExeDir(), "tp-agt-web.log")
	if err != nil {
		fmt.Fprintf(os.Stderr, "[tp-agt-web] 打开日志文件失败: %v\n", err)
		os.Exit(1)
	}
	defer logWriter.Close()
	slog.SetDefault(slog.New(slog.NewTextHandler(logWriter, &slog.HandlerOptions{Level: level})))

	// 解压内嵌引擎到 exe 旁 .cache。
	enginePath, err := agent.ExtractEngine(engineBlob, EngineFileName, agent.ExeDir())
	if err != nil {
		slog.Error("解压引擎失败", "err", err)
		os.Exit(1)
	}

	// 固定持久 Claude 配置目录。
	configDir, err := agent.EnsureConfigDir(agent.ExeDir(), ".tp-agt-web-claude")
	if err != nil {
		slog.Error("创建配置目录失败", "err", err)
		os.Exit(1)
	}

	// 启动内置协议转换服务（127.0.0.1 随机端口）。
	adapterPort, err := agent.StartAdapter(cfg)
	if err != nil {
		slog.Error("启动内置转换服务失败", "err", err)
		os.Exit(1)
	}
	agent.PrintLLMConfig(logWriter, cfg, adapterPort, configDir, logPath)

	// 确定监听地址：-port 等价于 -listen :<port>，二者互斥。
	listen := *flagListen
	if *flagPort != 0 {
		if listen != "" {
			fmt.Fprintln(os.Stderr, "[tp-agt-web] -port 与 -listen 不能同时使用")
			os.Exit(1)
		}
		listen = fmt.Sprintf(":%d", *flagPort)
	}
	if listen == "" {
		listen = defaultListen()
	}

	// 工作目录：命令行优先，否则 exe 所在目录。
	workdir := *flagWorkdir
	if workdir == "" {
		workdir = agent.ExeDir()
	}

	// 会话管理器。
	mgr := newManager(cfg, adapterPort, configDir, enginePath, workdir)

	// 静态资源（go:embed）。
	sub, err := fs.Sub(staticFS, "static")
	if err != nil {
		slog.Error("加载静态资源失败", "err", err)
		os.Exit(1)
	}
	fileServer := http.FileServer(http.FS(sub))

	mux := http.NewServeMux()
	mux.Handle("/static/", http.StripPrefix("/static/", fileServer))
	mux.HandleFunc("/ws", mgr.handleWS)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		b, _ := staticFS.ReadFile("static/index.html")
		_, _ = w.Write(b)
	})

	srv := &http.Server{
		Addr:         listen,
		Handler:      mux,
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 0, // SSE/长连接不断
		IdleTimeout:  120 * time.Second,
	}

	// once 模式：会话结束即退出进程。
	go func() {
		<-mgr.done()
		if *flagOnce {
			slog.Info("会话已结束，once 模式退出进程")
			_ = srv.Close()
		}
	}()

	fmt.Printf("[tp-agt-web] 监听 http://%s （浏览器打开即可）\n", listen)
	fmt.Printf("[tp-agt-web] 工作目录: %s\n", workdir)
	fmt.Printf("[tp-agt-web] 日志文件: %s\n", logPath)
	slog.Info("web 服务启动", "listen", listen, "workdir", workdir)

	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		slog.Error("HTTP 服务异常退出", "err", err)
		os.Exit(1)
	}
}

// parseLevel 解析日志级别，非法值回退 info。
func parseLevel(s string) slog.Level {
	switch s {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

// ---------------------------------------------------------------------------
// 会话管理
// ---------------------------------------------------------------------------

// manager 管理引擎会话与 WebSocket 连接。当前实现为「单会话」：
// 一次只跑一个 claude 引擎，浏览器重连会复用同一会话（关闭刷新不丢上下文）。
type manager struct {
	cfg         *config.Config
	adapterPort int
	configDir   string
	enginePath  string
	workdir     string

	sess     *pty_session.Session
	upgrader websocket.Upgrader

	doneCh chan struct{}
	once   sync.Once
}

func newManager(cfg *config.Config, adapterPort int, configDir, enginePath, workdir string) *manager {
	return &manager{
		cfg:         cfg,
		adapterPort: adapterPort,
		configDir:   configDir,
		enginePath:  enginePath,
		workdir:     workdir,
		upgrader: websocket.Upgrader{
			// 内网工具，允许跨域来源；如需收紧可在此校验 Origin。
			CheckOrigin: func(r *http.Request) bool { return true },
		},
		doneCh: make(chan struct{}),
	}
}

// done 返回「首个会话已结束」的信号（once 模式据此退出进程）。
func (m *manager) done() <-chan struct{} { return m.doneCh }

// handleWS 处理 /ws 连接：建立或复用 PTY 会话并桥接数据。
func (m *manager) handleWS(w http.ResponseWriter, r *http.Request) {
	conn, err := m.upgrader.Upgrade(w, r, nil)
	if err != nil {
		slog.Warn("websocket 升级失败", "err", err)
		return
	}
	defer conn.Close()

	sess, err := m.getOrCreateSession()
	if err != nil {
		slog.Error("启动 claude 引擎失败", "err", err)
		_ = conn.WriteJSON(map[string]interface{}{"type": "exit", "code": 1, "error": err.Error()})
		return
	}

	// 将引擎输出定向到当前连接。
	sess.SetOutput(&wsWriter{conn: conn})

	// 会话结束通知前端。
	done := sess.Done()
	go func() {
		<-done
		_ = conn.WriteJSON(map[string]interface{}{"type": "exit"})
	}()

	// 读取浏览器输入并写入引擎；连接断开即退出读取循环。
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		m.handleClientMessage(sess, data)
	}
}

// getOrCreateSession 返回当前会话，不存在则创建。当前为单会话复用模型。
func (m *manager) getOrCreateSession() (*pty_session.Session, error) {
	if m.sess != nil {
		select {
		case <-m.sess.Done():
			// 旧会话已结束，重建。
			m.sess = nil
		default:
			return m.sess, nil
		}
	}

	env := agent.BuildEngineEnv(m.cfg, m.adapterPort, m.configDir)
	// PTY 里引擎需要 TERM 才能渲染 TUI。
	env = agent.SetEnv(env, "TERM", "xterm-256color")

	sess, err := pty_session.New(m.enginePath, nil, env, m.workdir, 80, 24, func() {
		m.once.Do(func() { close(m.doneCh) })
	})
	if err != nil {
		return nil, err
	}

	m.sess = sess
	return sess, nil
}

// handleClientMessage 解析浏览器发来的消息并处理。
func (m *manager) handleClientMessage(sess *pty_session.Session, data []byte) {
	var msg struct {
		Type string `json:"type"`
		Data string `json:"data"`
		Cols uint16 `json:"cols"`
		Rows uint16 `json:"rows"`
	}
	if err := json.Unmarshal(data, &msg); err != nil {
		_, _ = sess.Write(data)
		return
	}

	switch msg.Type {
	case "input":
		_, _ = sess.Write([]byte(msg.Data))
	case "resize":
		if msg.Cols > 0 && msg.Rows > 0 {
			if err := sess.Resize(msg.Cols, msg.Rows); err != nil {
				slog.Debug("调整 PTY 尺寸失败", "err", err)
			}
		}
	default:
		// 未知类型忽略。
	}
}

// wsWriter 把字节写入 WebSocket 文本帧。终端输出是 UTF-8 文本流。
type wsWriter struct {
	conn *websocket.Conn
}

func (w *wsWriter) Write(p []byte) (int, error) {
	if err := w.conn.WriteMessage(websocket.TextMessage, p); err != nil {
		return 0, err
	}
	return len(p), nil
}
