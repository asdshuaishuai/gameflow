// Package transport 负责把一个 agent 子进程接成一对 ndjson 管道。
//
// 边界（docs/02 §3.2）：本包只知道"起进程、给读写端、收尸"，不知道 JSON-RPC，
// 更不知道 ACP。协议解析在 protocol/ 与 agent/ 里。
package transport

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"
)

// Config 描述如何拉起一个 agent 进程。
type Config struct {
	// Command 是完整启动命令（argv），例如
	// []string{"npx", "-y", "@agentclientprotocol/claude-agent-acp@0.114.0"}。
	Command []string
	// Dir 是进程工作目录（通常是项目根）。
	Dir string
	// Env 是追加的环境变量，形如 "KEY=VALUE"。
	Env []string
	// Stderr 接收子进程 stderr；为 nil 时丢弃（绝不把它与协议流混在一起）。
	Stderr io.Writer
}

// Stdio 是一个已启动的 agent 子进程。
type Stdio struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser

	done    chan struct{}
	waitErr error

	closeOnce sync.Once
}

// Start 启动子进程并返回管道。ctx 取消会连带杀死进程。
func Start(ctx context.Context, cfg Config) (*Stdio, error) {
	if len(cfg.Command) == 0 || cfg.Command[0] == "" {
		return nil, errors.New("transport: 空启动命令")
	}

	cmd := exec.CommandContext(ctx, cfg.Command[0], cfg.Command[1:]...)
	cmd.Dir = cfg.Dir
	cmd.Env = append(os.Environ(), cfg.Env...)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("transport: stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("transport: stdout pipe: %w", err)
	}
	if cfg.Stderr != nil {
		cmd.Stderr = cfg.Stderr
	}

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("transport: start %q: %w", cfg.Command[0], err)
	}

	s := &Stdio{
		cmd:    cmd,
		stdin:  stdin,
		stdout: stdout,
		done:   make(chan struct{}),
	}
	go func() {
		s.waitErr = cmd.Wait()
		close(s.done)
	}()
	return s, nil
}

// Writer 返回写入 agent stdin 的端点。
func (s *Stdio) Writer() io.Writer { return s.stdin }

// Reader 返回读取 agent stdout 的端点。
func (s *Stdio) Reader() io.Reader { return s.stdout }

// Done 在子进程退出后关闭。
func (s *Stdio) Done() <-chan struct{} { return s.done }

// Wait 阻塞到子进程退出并返回其错误。
func (s *Stdio) Wait() error {
	<-s.done
	return s.waitErr
}

// Close 优雅关闭：先关 stdin（让 agent 自行收尾），超时后强杀。
//
// 干净的关闭顺序由调用方保证（先等待/取消挂起的请求），本函数只保证
// "不留下僵尸进程"，对应 docs/00 P4 的取消承诺。
func (s *Stdio) Close() error {
	var err error
	s.closeOnce.Do(func() {
		_ = s.stdin.Close()
		select {
		case <-s.done:
		case <-time.After(2 * time.Second):
			if s.cmd.Process != nil {
				_ = s.cmd.Process.Kill()
			}
			<-s.done
		}
		err = s.waitErr
	})
	return err
}
