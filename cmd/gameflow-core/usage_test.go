package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gameflow/internal/acpclient"
	"gameflow/internal/ipc"
	"gameflow/internal/projectstore"
	"gameflow/internal/workflow"
)

func newUsageCore(t *testing.T) (*core, *strings.Builder) {
	t.Helper()
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "gameflow"), 0o755)
	store, err := projectstore.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	srv := ipc.NewServer(strings.NewReader(""), &out)
	return &core{
		srv: srv, store: store, root: store.Root(),
		sessions: map[string]*agentSession{}, agents: map[string]acpclient.AgentHandle{},
		perms: newPermissionBroker(PolicyAsk), stageLocks: newStageLocks(),
	}, &out
}

// TestRecordUsageAccumulates 验证用量累加与落盘。
func TestRecordUsageAccumulates(t *testing.T) {
	c, out := newUsageCore(t)
	ctx := context.Background()
	if _, err := workflow.Save(ctx, c.store, workflow.NewStage(4, "数值"), "c1", nil); err != nil {
		t.Fatal(err)
	}

	cost := 0.25
	c.recordUsage(ctx, 4, RoleProducer, acpclient.TurnResult{
		StopReason: "end_turn",
		Usage:      acpclient.TokenUsage{InputTokens: 1200, OutputTokens: 340, TotalTokens: 1540},
		Cost:       &acpclient.Money{Amount: cost, Currency: "USD"},
	})
	c.recordUsage(ctx, 4, RoleProducer, acpclient.TurnResult{
		StopReason: "end_turn",
		Usage:      acpclient.TokenUsage{InputTokens: 800, OutputTokens: 60},
		Cost:       &acpclient.Money{Amount: 0.10, Currency: "USD"},
	})

	st, err := workflow.Load(c.store, 4)
	if err != nil {
		t.Fatal(err)
	}
	if st.Usage.InputTokens != 2000 {
		t.Errorf("输入 token = %d, want 2000", st.Usage.InputTokens)
	}
	if st.Usage.OutputTokens != 400 {
		t.Errorf("输出 token = %d, want 400", st.Usage.OutputTokens)
	}
	if st.Usage.CostUSD == nil || *st.Usage.CostUSD < 0.34 || *st.Usage.CostUSD > 0.36 {
		t.Errorf("累计费用 = %v, want ≈0.35", st.Usage.CostUSD)
	}
	if !strings.Contains(out.String(), "agent.usage") {
		t.Error("应发出 agent.usage 事件")
	}
}

// TestRecordUsageIgnoresMissingData 验证 agent 未上报时不编造数字。
func TestRecordUsageIgnoresMissingData(t *testing.T) {
	c, _ := newUsageCore(t)
	ctx := context.Background()
	if _, err := workflow.Save(ctx, c.store, workflow.NewStage(4, "数值"), "c1", nil); err != nil {
		t.Fatal(err)
	}
	c.recordUsage(ctx, 4, RoleProducer, acpclient.TurnResult{StopReason: "end_turn"})

	st, _ := workflow.Load(c.store, 4)
	if st.Usage.InputTokens != 0 || st.Usage.CostUSD != nil {
		t.Errorf("未上报时不应写入用量: %+v", st.Usage)
	}
}

// TestRecordUsageMissingStageIsSafe 验证阶段不存在时安全返回（不 panic、不建脏数据）。
func TestRecordUsageMissingStageIsSafe(t *testing.T) {
	c, _ := newUsageCore(t)
	c.recordUsage(context.Background(), 7, RoleProducer, acpclient.TurnResult{
		Usage: acpclient.TokenUsage{InputTokens: 10},
	})
	if _, err := workflow.Load(c.store, 7); err == nil {
		t.Error("不应为不存在的阶段创建文档")
	}
}

// TestUsageSummaryAggregates 验证按阶段与项目合计的用量汇总。
func TestUsageSummaryAggregates(t *testing.T) {
	c, _ := newUsageCore(t)
	ctx := context.Background()
	for _, s := range []int{4, 6} {
		if _, err := workflow.Save(ctx, c.store, workflow.NewStage(s, "s"),
			projectstore.RequestID(fmt.Sprintf("c-%d", s)), nil); err != nil {
			t.Fatal(err)
		}
	}
	c.recordUsage(ctx, 4, RoleProducer, acpclient.TurnResult{
		Usage: acpclient.TokenUsage{InputTokens: 100, OutputTokens: 20},
		Cost:  &acpclient.Money{Amount: 0.5},
	})
	c.recordUsage(ctx, 6, RoleProducer, acpclient.TurnResult{
		Usage: acpclient.TokenUsage{InputTokens: 300, OutputTokens: 40},
		Cost:  &acpclient.Money{Amount: 0.25},
	})

	raw, err := c.usageSummary(ctx, commandParams{})
	if err != nil {
		t.Fatal(err)
	}
	out := raw.(UsageSummary)
	if out.Total.InputTokens != 400 || out.Total.OutputTokens != 60 {
		t.Fatalf("合计 token = %d/%d", out.Total.InputTokens, out.Total.OutputTokens)
	}
	if out.Total.CostUSD == nil || *out.Total.CostUSD < 0.74 || *out.Total.CostUSD > 0.76 {
		t.Fatalf("合计费用 = %v", out.Total.CostUSD)
	}
	if len(out.Stages) != 2 {
		t.Fatalf("阶段数 = %d", len(out.Stages))
	}
}
