package eventlog_test

import (
	"path/filepath"
	"testing"

	"gameflow/internal/eventlog"
)

// TestLevelDerivation 验证层级按类型前缀自动推导。
//
// 推导而非调用方传参：45 个事件发送点各传一次必然漏，
// 而类型前缀本身已经表达了分层（docs/03 §2.3）。
func TestLevelDerivation(t *testing.T) {
	cases := map[string]string{
		"gate.reported":         "L-gate",
		"gate.error":            "L-gate",
		"check.evaluated":       "L-check",
		"review.completed":      "L-review",
		"revise.sent":           "L-review",
		"signoff.signed":        "L-signoff",
		"signoff.reconfirmed":   "L-signoff",
		"stale.marked":          "L-stale",
		"stage.transition":      "L-stage",
		"orchestrator.advanced": "L-stage",
		"milestone.stopped":     "L-stage",
		"agent.connected":       "L-agent",
		"session.opened":        "L-agent",
		"project.initialized":   "L-system",
		"config.changed":        "L-system",
	}
	for typ, want := range cases {
		if got := eventlog.Level(typ); got != want {
			t.Errorf("Level(%q) = %q，want %q", typ, got, want)
		}
	}
}

// TestStreamingTextNotLogged 验证流式文本不写入日志（docs/06 §3.7 明确要求）。
//
// 原因：agent.event 承载流式内容，量大且对"事后追溯决策"无价值，
// 写进去会把可读的决策记录变成流量记录。
func TestStreamingTextNotLogged(t *testing.T) {
	skip := []string{"agent.event", "agent.turn.started", "agent.usage", "stage.diagnosed"}
	for _, typ := range skip {
		if eventlog.ShouldLog(typ) {
			t.Errorf("%q 不应写入事件日志（高频/流式）", typ)
		}
	}
	// 决策类事件必须写入
	must := []string{
		"stage.transition", "gate.reported", "review.completed",
		"signoff.signed", "signoff.revoked", "signoff.reconfirmed",
		"stale.marked", "stale.cleared",
	}
	for _, typ := range must {
		if !eventlog.ShouldLog(typ) {
			t.Errorf("%q 必须写入事件日志（审计依据）", typ)
		}
	}
}

// TestAppendAndReadRoundTrip 验证写入后可读回，且字段完整。
func TestAppendAndReadRoundTrip(t *testing.T) {
	root := t.TempDir()
	w, err := eventlog.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	entries := []eventlog.Entry{
		{Seq: 1, Type: "stage.transition", Stage: 1, From: "idle", To: "running", Transition: "T1"},
		{Seq: 2, Type: "gate.reported", Stage: 1,
			Detail: map[string]any{"overall": "pass", "gateRevision": float64(1)}},
		{Seq: 3, Type: "signoff.signed", Stage: 1,
			Detail: map[string]any{"by": "user:local"}},
	}
	for _, e := range entries {
		if err := w.Append(e); err != nil {
			t.Fatalf("Append: %v", err)
		}
	}

	got, err := eventlog.Read(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(entries) {
		t.Fatalf("读到 %d 条，期望 %d", len(got), len(entries))
	}
	for i, e := range got {
		if e.Seq != entries[i].Seq {
			t.Errorf("[%d] seq = %d，want %d", i, e.Seq, entries[i].Seq)
		}
		if e.Type != entries[i].Type {
			t.Errorf("[%d] type = %q，want %q", i, e.Type, entries[i].Type)
		}
		// level 与 ts 应被自动填充
		if e.Level == "" {
			t.Errorf("[%d] level 未自动填充", i)
		}
		if e.TS == "" {
			t.Errorf("[%d] ts 未自动填充", i)
		}
	}
	// T1 转移的 from/to 必须保留（审计核心信息）
	if got[0].From != "idle" || got[0].To != "running" || got[0].Transition != "T1" {
		t.Errorf("转移信息丢失: %+v", got[0])
	}
}

// TestSkipTypesNotWritten 验证跳过类型真的不落盘。
func TestSkipTypesNotWritten(t *testing.T) {
	root := t.TempDir()
	w, err := eventlog.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	_ = w.Append(eventlog.Entry{Seq: 1, Type: "agent.event"})
	_ = w.Append(eventlog.Entry{Seq: 2, Type: "gate.reported"})

	got, err := eventlog.Read(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("应只写入 1 条（agent.event 被跳过），实际 %d", len(got))
	}
	if got[0].Type != "gate.reported" {
		t.Errorf("保留的应是 gate.reported，实际 %q", got[0].Type)
	}
}

// TestReadMissingDirReturnsEmpty 验证目录不存在时返回空而非报错
// （首次运行还没有任何事件，属正常状态）。
func TestReadMissingDirReturnsEmpty(t *testing.T) {
	got, err := eventlog.Read(filepath.Join(t.TempDir(), "nope"))
	if err != nil {
		t.Fatalf("不应报错: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("应为空，实际 %d 条", len(got))
	}
}
