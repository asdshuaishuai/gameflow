package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/acp-go-sdk"
)

// Scenario 是 mock agent 的脚本化行为（docs/07 §5）。
//
//	{
//	  "capabilities": { "image": true, "loadSession": true, "mcpHttp": true, "resume": true },
//	  "responses": { "session/prompt": [ { "script": "emit thought 'thinking…'; emit tool_call read; delay 500; emit message '完成'; end_turn" } ] },
//	  "faults": { "crashOn": "session/prompt#3", "errorCodeOn": { "session/load": -32603 } }
//	}
type Scenario struct {
	Capabilities Capabilities      `json:"capabilities"`
	Responses    map[string][]Step `json:"responses"`
	Faults       Faults            `json:"faults"`
}

// Capabilities 是 mock agent 要声明的能力位。
type Capabilities struct {
	Image       bool `json:"image"`
	LoadSession bool `json:"loadSession"`
	MCPHTTP     bool `json:"mcpHttp"`
	MCPSSE      bool `json:"mcpSse"`
	Resume      bool `json:"resume"`
	Close       bool `json:"close"`
	ConfigOpts  bool `json:"configOptions"`
}

// Step 是一段脚本。
type Step struct {
	Script string `json:"script"`
}

// Faults 是故障注入。
type Faults struct {
	// CrashOn 形如 "session/prompt#3"：第 3 次 session/prompt 时直接退出进程（模拟崩溃）。
	CrashOn string `json:"crashOn"`
	// ErrorCodeOn 按方法注入 JSON-RPC 错误码。
	ErrorCodeOn map[string]int `json:"errorCodeOn"`
}

// loadScenario 读取场景文件；为空或不存在时使用内置默认场景。
func loadScenario(path string) (*Scenario, error) {
	if path == "" {
		return defaultScenario(), nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取场景失败: %w", err)
	}
	var sc Scenario
	if err := json.Unmarshal(b, &sc); err != nil {
		return nil, fmt.Errorf("解析场景失败: %w", err)
	}
	return &sc, nil
}

func defaultScenario() *Scenario {
	return &Scenario{
		Capabilities: Capabilities{Image: true, LoadSession: true, MCPHTTP: true, Resume: true, Close: true},
		Responses: map[string][]Step{
			"session/prompt": {{
				Script: "emit thought 'thinking…'; emit tool_call read; delay 30; emit message '完成'; end_turn",
			}},
		},
	}
}

// scriptOf 返回第 n 次调用（1-based）对应的脚本；超出时循环使用最后一个。
func (sc *Scenario) scriptOf(method string, n int) string {
	steps := sc.Responses[method]
	if len(steps) == 0 {
		return ""
	}
	idx := n - 1
	if idx >= len(steps) {
		idx = len(steps) - 1
	}
	return steps[idx].Script
}

// callCounter 按方法分别统计调用次数（计数必须分方法，否则 session/new 会把
// session/prompt 的序号推高，导致 crashOn "session/prompt#1" 永远不命中）。
type callCounter struct {
	mu sync.Mutex
	m  map[string]*atomic.Int64
}

func (c *callCounter) next(method string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = make(map[string]*atomic.Int64)
	}
	v, ok := c.m[method]
	if !ok {
		v = &atomic.Int64{}
		c.m[method] = v
	}
	return int(v.Add(1))
}

// crashRequested 判断 "method#n" 是否命中。
func crashRequested(crashOn, method string, n int) bool {
	if crashOn == "" {
		return false
	}
	want := fmt.Sprintf("%s#%d", method, n)
	return strings.TrimSpace(crashOn) == want
}

// —— 极简脚本解析 ——

// splitCommands 按引号外的 ';' 切分命令。
func splitCommands(script string) []string {
	var out []string
	var cur strings.Builder
	var quote rune
	for _, r := range script {
		switch {
		case quote != 0:
			cur.WriteRune(r)
			if r == quote {
				quote = 0
			}
		case r == '\'' || r == '"':
			quote = r
			cur.WriteRune(r)
		case r == ';':
			if s := strings.TrimSpace(cur.String()); s != "" {
				out = append(out, s)
			}
			cur.Reset()
		default:
			cur.WriteRune(r)
		}
	}
	if s := strings.TrimSpace(cur.String()); s != "" {
		out = append(out, s)
	}
	return out
}

// splitFields 按引号外空白切分字段。
func splitFields(cmd string) []string {
	var out []string
	var cur strings.Builder
	var quote rune
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, strings.Trim(cur.String(), "'\""))
			cur.Reset()
		}
	}
	for _, r := range cmd {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
				continue
			}
			cur.WriteRune(r)
		case r == '\'' || r == '"':
			quote = r
		case r == ' ' || r == '\t':
			flush()
		default:
			cur.WriteRune(r)
		}
	}
	flush()
	return out
}

// parseDelay 解析 delay 参数（毫秒）。
func parseDelay(s string) time.Duration {
	var ms int
	if _, err := fmt.Sscanf(s, "%d", &ms); err != nil || ms <= 0 {
		return 0
	}
	return time.Duration(ms) * time.Millisecond
}

// textBlock 构造一个文本内容块。
func textBlock(s string) acp.ContentBlock {
	return acp.ContentBlock{Text: &acp.ContentBlockText{Type: "text", Text: s}}
}
