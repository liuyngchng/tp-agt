// Package pty_session 把一个 Claude Code 引擎进程跑在伪终端（PTY）里，
// 并将其 stdin/stdout 桥接到浏览器侧（通常通过 WebSocket）。
package pty_session

import (
	"io"
	"log/slog"
	"os"
	"os/exec"
	"sync"

	"github.com/creack/pty"
)

// Session 表示一个运行在 PTY 中的 claude 引擎会话。
// 输入通过 Write 写入引擎 stdin，引擎的终端输出通过 SetOutput 指定的 writer 回传。
type Session struct {
	cmd     *exec.Cmd
	ptyFile *os.File

	mu      sync.Mutex
	out     io.Writer
	closed  bool
	doneCh  chan struct{}
	closeFn func()
}

// New 启动 claude 引擎并挂到新 PTY 上。
//
// enginePath 是解压后的引擎可执行文件；args 传给引擎；env 是引擎环境变量；
// dir 是引擎工作目录（空则继承当前进程 cwd）；cols/rows 指定初始 PTY 尺寸；
// closeFn 在会话退出时回调一次（用于清理/退出）。
func New(enginePath string, args []string, env []string, dir string, cols, rows uint16, closeFn func()) (*Session, error) {
	if cols < 2 {
		cols = 80
	}
	if rows < 2 {
		rows = 24
	}

	cmd := exec.Command(enginePath, args...)
	cmd.Env = env
	cmd.Dir = dir

	ptyFile, err := pty.StartWithSize(cmd, &pty.Winsize{
		Cols: cols,
		Rows: rows,
	})
	if err != nil {
		return nil, err
	}

	s := &Session{
		cmd:     cmd,
		ptyFile: ptyFile,
		doneCh:  make(chan struct{}),
		closeFn: closeFn,
	}

	// 引擎已退出（无论正常还是崩溃）都触发 doneCh，通知会话已结束。
	go func() {
		_ = cmd.Wait()
		close(s.doneCh)
		if s.closeFn != nil {
			s.closeFn()
		}
	}()

	// 持续把 PTY 输出转发到当前输出端。
	go s.pump()

	slog.Info("[pty] claude 引擎已启动", "pid", cmd.Process.Pid, "dir", dir, "cols", cols, "rows", rows)
	return s, nil
}

// pump 把 PTY 主端输出持续转发给当前输出端，直到会话关闭。
func (s *Session) pump() {
	buf := make([]byte, 32*1024)
	for {
		n, err := s.ptyFile.Read(buf)
		if n > 0 {
			s.mu.Lock()
			if s.out != nil && !s.closed {
				// 引擎 TUI 大量使用 ANSI 转义序列，写入字节流需保证完整透传。
				if _, werr := s.out.Write(buf[:n]); werr != nil {
					slog.Debug("[pty] 输出写入失败", "err", werr)
				}
			}
			s.mu.Unlock()
		}
		if err != nil {
			if err != io.EOF {
				slog.Debug("[pty] 读取 PTY 输出结束", "err", err)
			}
			return
		}
	}
}

// Write 向引擎 stdin 写入输入（键盘输入、粘贴等）。
func (s *Session) Write(p []byte) (int, error) {
	return s.ptyFile.Write(p)
}

// Resize 调整 PTY 尺寸，浏览器终端窗口变化时调用。
func (s *Session) Resize(cols, rows uint16) error {
	if cols < 2 {
		cols = 2
	}
	if rows < 2 {
		rows = 2
	}
	return pty.Setsize(s.ptyFile, &pty.Winsize{Cols: cols, Rows: rows})
}

// SetOutput 替换当前输出端（如 WebSocket 连接切换）。
func (s *Session) SetOutput(w io.Writer) {
	s.mu.Lock()
	s.out = w
	s.mu.Unlock()
}

// Close 关闭会话：杀掉引擎进程并关闭 PTY。
func (s *Session) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()

	if s.cmd.Process != nil {
		_ = s.cmd.Process.Kill()
	}
	return s.ptyFile.Close()
}

// Done 返回会话结束通知 channel，引擎退出后关闭。
func (s *Session) Done() <-chan struct{} {
	return s.doneCh
}
