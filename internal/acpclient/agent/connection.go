package agent

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/coder/acp-go-sdk"

	"gameflow/internal/acpclient/domain"
	"gameflow/internal/acpclient/transport"
)

// Config 是拉起一个 agent 的完整配置。
type Config struct {
	// ID 是 GameFlow 侧的稳定标识（如 "claude"、"codex"）。
	ID string
	// Command 是启动命令 argv。
	Command []string
	// Dir 是子进程工作目录（通常是项目根）。
	Dir string
	// Env 是追加的环境变量。
	Env []string
	// Stderr 接收子进程 stderr（用于日志），不得与协议流共用。
	Stderr io.Writer
	// Logger 为空时使用 slog.Default()。
	Logger *slog.Logger
	// InitTimeout 是 initialize 的超时，默认 30s。
	InitTimeout time.Duration
	// PermissionHandler 决定权限请求的裁决；为空表示一律拒绝。
	PermissionHandler domain.PermissionHandler
	// PermissionTimeout 是权限请求的等待上限，默认 10min（与 06 契约一致）。
	PermissionTimeout time.Duration
	// EventsBuffer 是每个会话事件通道的容量，默认 256。
	EventsBuffer int
}

// Agent 是一个已连接的 agent 进程：一条 stdio 连接、N 个会话（docs/02 §3.2）。
type Agent struct {
	id   string
	cfg  Config
	log  *slog.Logger
	proc *transport.Stdio
	conn *acp.ClientSideConnection
	info domain.AgentInfo
	caps domain.AgentCapabilities
	perm *permissionBroker

	runCtx    context.Context
	runCancel context.CancelFunc

	mu       sync.RWMutex
	sessions map[string]*Session
}

var _ domain.AgentHandle = (*Agent)(nil)

// New 起进程、握手、探测能力。ctx 只约束初始化，不约束进程生命周期；
// 进程生命周期由 Close 控制。
func New(ctx context.Context, cfg Config) (*Agent, error) {
	if cfg.ID == "" {
		return nil, fmt.Errorf("agent: 缺少 ID")
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.InitTimeout <= 0 {
		cfg.InitTimeout = 30 * time.Second
	}
	if cfg.PermissionTimeout <= 0 {
		cfg.PermissionTimeout = 10 * time.Minute
	}
	if cfg.EventsBuffer <= 0 {
		cfg.EventsBuffer = 256
	}

	runCtx, runCancel := context.WithCancel(context.Background())
	proc, err := transport.Start(runCtx, transport.Config{
		Command: cfg.Command,
		Dir:     cfg.Dir,
		Env:     cfg.Env,
		Stderr:  cfg.Stderr,
	})
	if err != nil {
		runCancel()
		return nil, err
	}

	a := &Agent{
		id:        cfg.ID,
		cfg:       cfg,
		log:       cfg.Logger.With("agent", cfg.ID),
		proc:      proc,
		perm:      &permissionBroker{handler: cfg.PermissionHandler, timeout: cfg.PermissionTimeout},
		runCtx:    runCtx,
		runCancel: runCancel,
		sessions:  make(map[string]*Session),
	}
	a.conn = acp.NewClientSideConnection(&clientImpl{a: a}, proc.Writer(), proc.Reader())

	initCtx, cancel := context.WithTimeout(ctx, cfg.InitTimeout)
	defer cancel()

	resp, err := a.conn.Initialize(initCtx, acp.InitializeRequest{
		ProtocolVersion: acp.ProtocolVersion(acp.ProtocolVersionNumber),
		ClientInfo: &acp.Implementation{
			Name:    "gameflow",
			Version: "0.1.0-m0",
		},
	})
	if err != nil {
		_ = proc.Close()
		runCancel()
		return nil, fmt.Errorf("agent %s: initialize 失败: %w", cfg.ID, err)
	}
	if err := negotiate(acp.ProtocolVersion(acp.ProtocolVersionNumber), resp.ProtocolVersion); err != nil {
		_ = proc.Close()
		runCancel()
		return nil, fmt.Errorf("agent %s: %w", cfg.ID, err)
	}

	a.info = infoFrom(cfg.ID, resp)
	a.caps = normalizeCaps(resp)
	a.log.Info("agent 已连接",
		"name", a.info.Name, "version", a.info.Version,
		"image", a.caps.PromptImage, "resume", a.caps.SessionResume)

	return a, nil
}

func (a *Agent) ID() string                     { return a.id }
func (a *Agent) Info() domain.AgentInfo         { return a.info }
func (a *Agent) Caps() domain.AgentCapabilities { return a.caps }

// OpenSession 开一个新会话并登记，以便把后续 session/update 路由到它。
func (a *Agent) OpenSession(ctx context.Context, input domain.OpenSessionInput) (domain.SessionHandle, error) {
	req := acp.NewSessionRequest{Cwd: input.Cwd}
	for _, m := range input.MCPServers {
		env := make([]acp.EnvVariable, 0, len(m.Env))
		for _, kv := range m.Env {
			k, v, ok := strings.Cut(kv, "=")
			if !ok {
				continue
			}
			env = append(env, acp.EnvVariable{Name: k, Value: v})
		}
		req.McpServers = append(req.McpServers, acp.McpServer{
			Stdio: &acp.McpServerStdio{
				Name:    m.Name,
				Command: m.Command,
				Args:    m.Args,
				Env:     env,
			},
		})
	}
	resp, err := a.conn.NewSession(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("agent %s: session/new 失败: %w", a.id, err)
	}

	s := &Session{
		id:       string(resp.SessionId),
		a:        a,
		events:   make(chan domain.AgentEvent, a.cfg.EventsBuffer),
		cancelCh: make(chan struct{}),
		closed:   make(chan struct{}),
	}
	a.mu.Lock()
	a.sessions[s.id] = s
	a.mu.Unlock()
	a.log.Info("会话已创建", "session", s.id)
	return s, nil
}

// ResumeSession 续接一个已存在的会话（docs/03 §7.3 的断线恢复）。
//
// 与 OpenSession 的差别：agent 侧已持有该会话的上下文，因此续接后
// 之前的对话历史仍在——这正是"断线不丢上下文"的关键。
func (a *Agent) ResumeSession(ctx context.Context, input domain.ResumeSessionInput) (domain.SessionHandle, error) {
	if !a.caps.SessionResume {
		return nil, domain.ErrResumeUnsupported
	}
	if input.SessionID == "" {
		return nil, fmt.Errorf("agent %s: 续接会话需要 nativeSessionId", a.id)
	}

	req := acp.ResumeSessionRequest{
		Cwd:       input.Cwd,
		SessionId: acp.SessionId(input.SessionID),
	}
	for _, m := range input.MCPServers {
		env := make([]acp.EnvVariable, 0, len(m.Env))
		for _, kv := range m.Env {
			k, v, ok := strings.Cut(kv, "=")
			if !ok {
				continue
			}
			env = append(env, acp.EnvVariable{Name: k, Value: v})
		}
		req.McpServers = append(req.McpServers, acp.McpServer{
			Stdio: &acp.McpServerStdio{
				Name:    m.Name,
				Command: m.Command,
				Args:    m.Args,
				Env:     env,
			},
		})
	}

	if _, err := a.conn.ResumeSession(ctx, req); err != nil {
		return nil, fmt.Errorf("agent %s: session/resume 失败: %w", a.id, err)
	}

	s := &Session{
		id:       input.SessionID,
		a:        a,
		events:   make(chan domain.AgentEvent, a.cfg.EventsBuffer),
		cancelCh: make(chan struct{}),
		closed:   make(chan struct{}),
	}
	a.mu.Lock()
	a.sessions[s.id] = s
	a.mu.Unlock()
	a.log.Info("会话已续接", "session", s.id)
	return s, nil
}

func (a *Agent) session(id string) *Session {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.sessions[id]
}

func (a *Agent) forget(id string) {
	a.mu.Lock()
	delete(a.sessions, id)
	a.mu.Unlock()
}

// Close 关闭所有会话并结束子进程。
func (a *Agent) Close(ctx context.Context) error {
	a.mu.RLock()
	sessions := make([]*Session, 0, len(a.sessions))
	for _, s := range a.sessions {
		sessions = append(sessions, s)
	}
	a.mu.RUnlock()

	for _, s := range sessions {
		_ = s.Close(ctx)
	}
	a.runCancel()
	return a.proc.Close()
}

// Done 在 agent 进程退出后关闭，供上层做断线检测。
func (a *Agent) Done() <-chan struct{} { return a.proc.Done() }

// Err 返回进程退出错误（Done 关闭后有效）。
func (a *Agent) Err() error { return a.proc.Wait() }
