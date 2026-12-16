package agent

import (
	"github.com/coder/acp-go-sdk"

	"gameflow/internal/acpclient/domain"
)

// normalizeCaps 把 initialize 的原始能力位规范化为领域能力位（docs/02 §3.3 D2）。
// 只做"有什么/没什么"的判定，不做任何假设：字段缺失一律视为不支持。
func normalizeCaps(resp acp.InitializeResponse) domain.AgentCapabilities {
	c := resp.AgentCapabilities
	caps := domain.AgentCapabilities{
		PromptImage:          c.PromptCapabilities.Image,
		LoadSession:          c.LoadSession,
		MCPHTTP:              c.McpCapabilities.Http,
		MCPSse:               c.McpCapabilities.Sse,
		SessionResume:        c.SessionCapabilities.Resume != nil,
		SessionClose:         c.SessionCapabilities.Close != nil,
		SessionList:          c.SessionCapabilities.List != nil,
		SessionDelete:        c.SessionCapabilities.Delete != nil,
		SessionSystemPrompt:  c.SessionCapabilities.SystemPrompt != nil,
		SessionConfigOptions: c.SessionCapabilities.Options != nil,
	}
	return caps
}

// infoFrom 把 agent 自报身份与 GameFlow 侧 ID 合并。
func infoFrom(id string, resp acp.InitializeResponse) domain.AgentInfo {
	info := domain.AgentInfo{ID: id}
	if resp.AgentInfo != nil {
		info.Name = resp.AgentInfo.Name
		info.Version = resp.AgentInfo.Version
		if resp.AgentInfo.Title != nil {
			info.Title = *resp.AgentInfo.Title
		}
	}
	return info
}

// negotiate 实现 docs/02 §3.3 D1 的版本协商：
//
//	返回值 == 请求值 → 用该版本
//	返回值 <  请求值 → 降级到返回值
//	返回值 >  请求值 → 关闭连接并报错
func negotiate(requested, got acp.ProtocolVersion) error {
	if got > requested {
		return &domain.AcpError{
			Code:    -32600,
			Message: "agent 声明的协议版本高于客户端支持",
			Data:    "client=" + itoa(int(requested)) + " agent=" + itoa(int(got)),
		}
	}
	return nil
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
