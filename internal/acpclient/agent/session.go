package agent

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/acp-go-sdk"

	"gameflow/internal/acpclient/domain"
	v1 "gameflow/internal/acpclient/protocol/v1"
)

// Session 是一个 ACP 会话。同一会话的 prompt 串行执行（TurnController 语义），
// 事件经 channel 交给上层。
type Session struct {
	id     string
	a      *Agent
	events chan domain.AgentEvent

	dropped atomic.Int64

	// lastCost 记录本会话最近一次上报的费用（usage_update 里带）。
	lastCost *domain.Money

	// promptMu 串行化同一会话的 prompt（docs/02 §3.2 TurnController）。
	promptMu sync.Mutex

	cancelOnce sync.Once
	cancelCh   chan struct{}
	closed     chan struct{}
	closeOnce  sync.Once
}

var _ domain.SessionHandle = (*Session)(nil)

func (s *Session) SessionID() string { return s.id }

// Events 返回只读事件流。调用方必须持续消费，否则通道满后会丢弃并计数
// （丢弃量可用 Dropped 观察，M0 不阻塞 agent 的 turn）。
func (s *Session) Events() <-chan domain.AgentEvent { return s.events }

// Dropped 返回因缓冲满而丢弃的事件数。
func (s *Session) Dropped() int64 { return s.dropped.Load() }

func (s *Session) emit(ev domain.AgentEvent) {
	if ev.Type == domain.EventUsageUpdate && ev.Cost != nil {
		s.lastCost = ev.Cost
	}
	select {
	case s.events <- ev:
	default:
		s.dropped.Add(1)
		s.a.log.Warn("事件通道已满，丢弃事件", "session", s.id, "type", ev.Type)
	}
}

func (s *Session) cancelSignal() <-chan struct{} { return s.cancelCh }

// Prompt 发送一轮提示并等待结束。context 取消只影响本次等待，不自动向 agent 发
// session/cancel——取消必须走 Cancel()，语义才清晰（docs/03 §2.4）。
func (s *Session) Prompt(ctx context.Context, input domain.PromptInput) (domain.TurnResult, error) {
	s.promptMu.Lock()
	defer s.promptMu.Unlock()

	blocks, err := toACPBlocks(input)
	if err != nil {
		return domain.TurnResult{StopReason: "error", Error: &domain.AcpError{Code: -32602, Message: err.Error()},
			ErrorMessage: err.Error()}, nil
	}

	resp, err := s.a.conn.Prompt(ctx, acp.PromptRequest{
		SessionId: acp.SessionId(s.id),
		Prompt:    blocks,
	})
	if err != nil {
		res := domain.TurnResult{
			StopReason:   "error",
			Error:        &domain.AcpError{Code: -32000, Message: err.Error()},
			ErrorMessage: err.Error(),
		}
		// 通过事件流投递终止事件：它一定排在所有已入队的流式事件之后。
		endEv := domain.AgentEvent{Type: domain.EventTurnEnd, StopReason: res.StopReason}
		if res.ErrorMessage != "" {
			endEv.ErrorMessage = res.ErrorMessage
		}
		s.emit(endEv)
		return res, nil
	}
	res := domain.TurnResult{StopReason: v1.StopReasonOf(resp.StopReason)}
	if resp.Usage != nil {
		res.Usage = domain.TokenUsage{
			InputTokens:  resp.Usage.InputTokens,
			OutputTokens: resp.Usage.OutputTokens,
			TotalTokens:  resp.Usage.TotalTokens,
		}
		if resp.Usage.CachedReadTokens != nil {
			res.Usage.CachedRead = *resp.Usage.CachedReadTokens
		}
		if resp.Usage.CachedWriteTokens != nil {
			res.Usage.CachedWrite = *resp.Usage.CachedWriteTokens
		}
	}
	// 费用可能通过 usage_update 通知到达；turn_end 里带上最近一次见到的费用。
	if s.lastCost != nil {
		res.Cost = s.lastCost
	}
	endEv := domain.AgentEvent{Type: domain.EventTurnEnd, StopReason: res.StopReason}
	if res.ErrorMessage != "" {
		endEv.ErrorMessage = res.ErrorMessage
	}
	s.emit(endEv)
	return res, nil
}

// Cancel 请求 agent 取消当前 turn。幂等。
func (s *Session) Cancel() {
	s.cancelOnce.Do(func() { close(s.cancelCh) })

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = s.a.conn.Cancel(ctx, acp.CancelNotification{SessionId: acp.SessionId(s.id)})
}

// SetConfig 设置会话级配置（模式/模型/推理等级）。
//
// 走 ACP 的 session/set_config_option：agent 会返回更新后的配置项。
// agent 若未声明 config option 能力，会返回方法不存在——上层据此把
// 配置选择器隐藏，而不是假装成功。
func (s *Session) SetConfig(ctx context.Context, option domain.ConfigOptionInput) error {
	if option.OptionID == "" {
		return &domain.AcpError{Code: -32602, Message: "configOption 需要 optionId"}
	}
	req := acp.SetSessionConfigOptionRequest{}
	if option.Boolean != nil {
		req.Boolean = &acp.SetSessionConfigOptionBoolean{
			SessionId: acp.SessionId(s.id),
			ConfigId:  acp.SessionConfigId(option.OptionID),
			Value:     *option.Boolean,
		}
	} else {
		req.ValueId = &acp.SetSessionConfigOptionValueId{
			SessionId: acp.SessionId(s.id),
			ConfigId:  acp.SessionConfigId(option.OptionID),
			Value:     acp.SessionConfigValueId(option.ValueID),
		}
	}
	if _, err := s.a.conn.SetSessionConfigOption(ctx, req); err != nil {
		return fmt.Errorf("agent %s: session/set_config_option 失败: %w", s.a.id, err)
	}
	return nil
}

// Close 关闭会话（agent 支持时），并让事件流结束。
func (s *Session) Close(ctx context.Context) error {
	var err error
	s.closeOnce.Do(func() {
		if s.a.caps.SessionClose {
			if _, cerr := s.a.conn.CloseSession(ctx, acp.CloseSessionRequest{SessionId: acp.SessionId(s.id)}); cerr != nil {
				err = cerr
			}
		}
		s.a.forget(s.id)
		close(s.closed)
		close(s.events)
	})
	return err
}

func toACPBlocks(input domain.PromptInput) ([]acp.ContentBlock, error) {
	if len(input.Blocks) == 0 {
		// ACP 允许空 prompt，但业务上没有意义；显式拒绝便于定位调用错误。
		return nil, fmt.Errorf("prompt 内容为空")
	}
	out := make([]acp.ContentBlock, 0, len(input.Blocks))
	for _, b := range input.Blocks {
		kind := b.Kind
		if kind == "" {
			kind = "text"
		}
		switch kind {
		case "text":
			out = append(out, acp.ContentBlock{
				Text: &acp.ContentBlockText{Type: "text", Text: b.Text},
			})
		default:
			return nil, fmt.Errorf("暂不支持的内容块类型 %q（M0 仅支持 text）", kind)
		}
	}
	return out, nil
}
