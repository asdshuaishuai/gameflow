package workflow

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gameflow/internal/projectstore"
)

// okInput 返回一份"所有条件都满足"的输入，供各用例按需覆盖。
func okInput() Input {
	return Input{
		StopReason:           "end_turn",
		Gate:                 &GateFacts{Overall: "pass", Revision: 7, Path: "gates/4/7.json"},
		Review:               &ReviewFacts{Verdict: "pass", Path: "reviews/4/r1.json"},
		HasSignPermission:    true,
		WarningsAcknowledged: true,
		ReopenConfirmed:      true,
		UpstreamAffects:      true,
		MaxReviewRounds:      3,
	}
}

// drive 依次应用事件，断言每一步都被接受。
func drive(t *testing.T, st *Stage, steps []struct {
	ev Event
	in Input
}) {
	t.Helper()
	for i, s := range steps {
		res := Apply(st, s.ev, s.in)
		if !res.Applied {
			t.Fatalf("第 %d 步 %s 未被接受: rejected=%v ignored=%v reason=%s",
				i, s.ev, res.Rejected, res.Ignored, res.Reason)
		}
	}
}

type step = struct {
	ev Event
	in Input
}

func TestTableShape(t *testing.T) {
	table := Table()
	if len(table) != 19 {
		t.Fatalf("转移表应有 19 条，实际 %d", len(table))
	}

	seen := map[string]bool{}
	pairs := map[[2]string]int{}
	for _, tr := range table {
		if seen[tr.ID] {
			t.Errorf("转移 ID 重复: %s", tr.ID)
		}
		seen[tr.ID] = true
		if tr.FromNonSigned {
			if tr.From != "" {
				t.Errorf("%s: FromNonSigned 不应同时指定 From", tr.ID)
			}
		} else if !tr.From.Valid() {
			t.Errorf("%s: 非法 From=%q", tr.ID, tr.From)
		}
		pairs[[2]string{string(tr.From), string(tr.Event)}]++
	}
	for i := 1; i <= 19; i++ {
		id := "T" + itoa(i)
		if !seen[id] {
			t.Errorf("缺少转移 %s", id)
		}
	}

	// 文档明确允许的"同 (状态,事件) 多条候选"只有这三组，靠守卫互斥。
	want := map[[2]string]int{
		{"running", "AGENT_END"}:    2, // T3/T4
		{"gatable", "EVALUATE"}:     3, // T7/T8/T15
		{"reviewing", "REVIEW_END"}: 3, // T9/T10/T11
	}
	for k, n := range pairs {
		if n > 1 && want[k] != n {
			t.Errorf("未经设计的重复候选 %v × %d", k, n)
		}
	}
	for k, n := range want {
		if pairs[k] != n {
			t.Errorf("候选组 %v 期望 %d 条，实际 %d", k, n, pairs[k])
		}
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

func TestHappyPathToSigned(t *testing.T) {
	st := NewStage(4, "数值设计")

	drive(t, st, []step{
		{EvStart, okInput()},     // T1
		{EvAgentEnd, okInput()},  // T3
		{EvEvaluate, okInput()},  // T7
		{EvReviewEnd, okInput()}, // T9
		{EvSign, okInput()},      // T12
	})

	if st.Status != StatusSigned {
		t.Fatalf("状态 = %s, want signed", st.Status)
	}
	if st.Signoff == nil {
		t.Fatal("签署后必须有 signoff")
	}
	if st.CurrentGate == nil || st.CurrentGate.Overall != "pass" {
		t.Fatalf("门禁引用未记录: %+v", st.CurrentGate)
	}
	if st.CurrentReview == nil || st.CurrentReview.Verdict != "pass" {
		t.Fatalf("审查引用未记录: %+v", st.CurrentReview)
	}
	if st.Rounds.Review != 1 {
		t.Errorf("审查轮次 = %d, want 1", st.Rounds.Review)
	}
}

// TestCanSignFiveConditions 逐条验证 T12 的五条件（docs/03 §3.6）。
func TestCanSignFiveConditions(t *testing.T) {
	mustSignable := func() *Stage {
		st := NewStage(4, "数值设计")
		drive(t, st, []step{
			{EvStart, okInput()},
			{EvAgentEnd, okInput()},
			{EvEvaluate, okInput()},
			{EvReviewEnd, okInput()},
		})
		if st.Status != StatusSignable {
			t.Fatalf("前置状态 = %s, want signable", st.Status)
		}
		return st
	}

	cases := []struct {
		name   string
		mutate func(*Stage, *Input)
	}{
		{"门禁未通过", func(s *Stage, _ *Input) { s.CurrentGate.Overall = "fail" }},
		{"缺少门禁", func(s *Stage, _ *Input) { s.CurrentGate = nil }},
		{"审查未通过", func(s *Stage, _ *Input) { s.CurrentReview.Verdict = "fail" }},
		{"缺少审查", func(s *Stage, _ *Input) { s.CurrentReview = nil }},
		{"stale", func(s *Stage, _ *Input) { s.Flags.Stale = true }},
		{"警告未确认", func(_ *Stage, in *Input) { in.WarningsAcknowledged = false }},
		{"没有签署权限", func(_ *Stage, in *Input) { in.HasSignPermission = false }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			st := mustSignable()
			in := okInput()
			c.mutate(st, &in)
			res := Apply(st, EvSign, in)
			if res.Applied {
				t.Fatalf("%s 时不应允许签署", c.name)
			}
			if !res.Rejected {
				t.Fatalf("应被拒绝: %+v", res)
			}
			if st.Status != StatusSignable {
				t.Fatalf("拒绝后状态被改动: %s", st.Status)
			}
			if st.Signoff != nil {
				t.Fatal("拒绝后不应产生签署")
			}
			if !strings.Contains(res.Reason, "T12") {
				t.Errorf("拒绝原因应指明 T12: %q", res.Reason)
			}
		})
	}
}

// TestGateModeNone 覆盖 G12：not_applicable 只有在显式确认后才可签署。
func TestGateModeNone(t *testing.T) {
	st := NewStage(8, "抽帧")
	st.GateModeNone = true

	in := okInput()
	in.Gate = &GateFacts{Overall: "not_applicable", Revision: 0}
	in.Review = &ReviewFacts{Verdict: "pass"}
	drive(t, st, []step{{EvStart, in}, {EvAgentEnd, in}, {EvEvaluate, in}, {EvReviewEnd, in}})

	if st.CurrentGate == nil || st.CurrentGate.Overall != "not_applicable" {
		t.Fatalf("gateMode=none 应记 not_applicable: %+v", st.CurrentGate)
	}

	// 未确认 → 拒绝
	res := Apply(st, EvSign, okInput())
	if res.Applied {
		t.Fatal("未确认无门禁时不应允许签署")
	}

	// 确认 → 通过
	in = okInput()
	in.NoGateAcknowledged = true
	if res := Apply(st, EvSign, in); !res.Applied {
		t.Fatalf("确认后应可签署: %s", res.Reason)
	}
	if st.Status != StatusSigned {
		t.Fatalf("状态 = %s", st.Status)
	}
}

func TestIllegalTransitionRejectedWithoutMutation(t *testing.T) {
	st := NewStage(1, "立项")
	before, _ := json.Marshal(st)

	res := Apply(st, EvSign, okInput())
	if !res.Rejected || res.Applied {
		t.Fatalf("idle 上 SIGN 应被拒绝: %+v", res)
	}
	after, _ := json.Marshal(st)
	if string(before) != string(after) {
		t.Fatal("拒绝路径不得改动状态")
	}
	if len(res.AllowedEvents) == 0 {
		t.Error("拒绝时应给出合法事件列表")
	}
	found := false
	for _, e := range res.AllowedEvents {
		if e == EvStart {
			found = true
		}
	}
	if !found {
		t.Errorf("idle 的合法事件应包含 START: %v", res.AllowedEvents)
	}
	if len(res.Events) != 1 || res.Events[0].Type != "stage.transition.rejected" {
		t.Fatalf("应写 rejected 事件: %+v", res.Events)
	}
}

func TestIdempotentPause(t *testing.T) {
	st := NewStage(2, "剧情")
	res := Apply(st, EvStart, okInput())
	if !res.Applied || res.Transition != "T1" {
		t.Fatalf("start: %+v", res)
	}

	if res := Apply(st, EvPause, okInput()); !res.Applied || st.Flags.Paused != true {
		t.Fatalf("首次 pause: %+v", res)
	}

	res = Apply(st, EvPause, okInput())
	if !res.Ignored || res.Applied {
		t.Fatalf("重复 pause 应为 ignored: %+v", res)
	}
	if len(res.Events) != 1 || res.Events[0].Type != "stage.transition.ignored" {
		t.Fatalf("应写 ignored 事件: %+v", res.Events)
	}
	if st.Status != StatusRunning || !st.Flags.Paused {
		t.Fatal("ignored 不应改变状态")
	}

	// RESUME 清除 paused
	if res := Apply(st, EvResume, okInput()); !res.Applied || st.Flags.Paused {
		t.Fatalf("resume: %+v", res)
	}
}

func TestUpstreamChange(t *testing.T) {
	// 非 signed：加 stale，状态不变
	st := NewStage(3, "玩法")
	Apply(st, EvStart, okInput())
	before := st.Status
	res := Apply(st, EvUpstreamChange, okInput())
	if !res.Applied || res.Transition != "T16" {
		t.Fatalf("T16: %+v", res)
	}
	if st.Status != before || !st.Flags.Stale {
		t.Fatalf("T16 应只加 stale: status=%s stale=%v", st.Status, st.Flags.Stale)
	}

	// signed：撤销签署，转 signable + stale
	signed := NewStage(4, "数值")
	drive(t, signed, []step{
		{EvStart, okInput()}, {EvAgentEnd, okInput()}, {EvEvaluate, okInput()},
		{EvReviewEnd, okInput()}, {EvSign, okInput()},
	})
	if signed.Status != StatusSigned || signed.Signoff == nil {
		t.Fatal("前置：应为 signed")
	}

	in := okInput()
	in.UpstreamAffects = false
	if res := Apply(signed, EvUpstreamChange, in); res.Applied {
		t.Fatal("未影响该阶段的上游变更不应撤销签署")
	}

	in = okInput()
	res = Apply(signed, EvUpstreamChange, in)
	if !res.Applied || res.Transition != "T17" {
		t.Fatalf("T17: %+v", res)
	}
	if signed.Status != StatusSignable || !signed.Flags.Stale || signed.Signoff != nil {
		t.Fatalf("T17 后状态错误: status=%s stale=%v signoff=%v",
			signed.Status, signed.Flags.Stale, signed.Signoff)
	}
}

func TestReviewRoundsEscalate(t *testing.T) {
	st := NewStage(5, "关卡")
	in := okInput()
	in.MaxReviewRounds = 3
	drive(t, st, []step{{EvStart, in}, {EvAgentEnd, in}, {EvEvaluate, in}})

	// 第 1、2 轮失败 → 修改轮
	for i := 1; i <= 2; i++ {
		in = okInput()
		in.MaxReviewRounds = 3
		in.Review = &ReviewFacts{Verdict: "fail"}
		res := Apply(st, EvReviewEnd, in)
		if !res.Applied || res.Transition != "T10" {
			t.Fatalf("第 %d 轮失败应转 T10: %+v", i, res)
		}
		if st.Status != StatusRunning {
			t.Fatalf("修改轮状态 = %s", st.Status)
		}
		// 回到 reviewing 需要再跑一轮 agent 与门禁
		drive(t, st, []step{{EvAgentEnd, in}, {EvEvaluate, in}})
	}

	// 第 3 轮失败 → 升级人工
	in = okInput()
	in.MaxReviewRounds = 3
	in.Review = &ReviewFacts{Verdict: "fail"}
	res := Apply(st, EvReviewEnd, in)
	if !res.Applied || res.Transition != "T11" {
		t.Fatalf("轮次耗尽应转 T11: %+v", res)
	}
	if st.Status != StatusHalted || !st.Flags.NeedsHuman {
		t.Fatalf("T11 后应为 halted+needsHuman: %s %+v", st.Status, st.Flags)
	}

	// START 清除 needsHuman（T2）
	if res := Apply(st, EvStart, okInput()); !res.Applied || st.Flags.NeedsHuman {
		t.Fatalf("T2 应清除 needsHuman: %+v", res)
	}
}

func TestCancelPaths(t *testing.T) {
	// running + CANCEL → halted
	st := NewStage(6, "人物")
	Apply(st, EvStart, okInput())
	res := Apply(st, EvCancel, okInput())
	if !res.Applied || st.Status != StatusHalted || st.HaltedReason != "cancelled" {
		t.Fatalf("T5: %+v status=%s", res, st.Status)
	}

	// reviewing + CANCEL → halted
	st2 := NewStage(7, "素材")
	drive(t, st2, []step{{EvStart, okInput()}, {EvAgentEnd, okInput()}, {EvEvaluate, okInput()}})
	if st2.Status != StatusReviewing {
		t.Fatalf("前置 = %s", st2.Status)
	}
	res = Apply(st2, EvCancel, okInput())
	if !res.Applied || res.Transition != "T18" || st2.Status != StatusHalted {
		t.Fatalf("T18: %+v", res)
	}
}

func TestReopenRequiresConfirmation(t *testing.T) {
	signed := NewStage(4, "数值")
	drive(t, signed, []step{
		{EvStart, okInput()}, {EvAgentEnd, okInput()}, {EvEvaluate, okInput()},
		{EvReviewEnd, okInput()}, {EvSign, okInput()},
	})

	in := okInput()
	in.ReopenConfirmed = false
	if res := Apply(signed, EvReopen, in); res.Applied {
		t.Fatal("未确认的 REOPEN 应被拒绝")
	}

	in.ReopenConfirmed = true
	res := Apply(signed, EvReopen, in)
	if !res.Applied || res.Transition != "T14" {
		t.Fatalf("T14: %+v", res)
	}
	if signed.Status != StatusIdle || signed.Signoff != nil {
		t.Fatalf("reopen 后应回到 idle 且清空签署: %s %+v", signed.Status, signed.Signoff)
	}
}

// TestSignSetsSignedAt 是回归守卫：T12 必须写入 signedAt。
//
// 实测发现的缺陷：账本有签署记录，但阶段文档 signoff.signedAt 为空字符串。
// signedAt 是"何时签的字"的唯一权威来源，必须由状态机在 T12 内写入，
// 不能指望调用方事后补。
func TestSignSetsSignedAt(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "gameflow"), 0o755)
	store, err := projectstore.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := Save(ctx, store, NewStage(1, "立项"), "c1", nil); err != nil {
		t.Fatal(err)
	}
	in := Input{StopReason: "end_turn",
		Gate:              &GateFacts{Overall: "pass", Revision: 1},
		Review:            &ReviewFacts{Verdict: "pass"},
		HasSignPermission: true, WarningsAcknowledged: true,
		BaselineHash: "sha256:abc"}
	for _, ev := range []Event{EvStart, EvAgentEnd, EvEvaluate, EvReviewEnd} {
		if _, _, err := ApplyAndSave(ctx, store, 1, ev, in, projectstore.RequestID("r-"+string(ev))); err != nil {
			t.Fatal(err)
		}
	}
	_, saved, err := ApplyAndSave(ctx, store, 1, EvSign, in, "sign")
	if err != nil {
		t.Fatal(err)
	}
	if saved.Signoff == nil {
		t.Fatal("无 signoff")
	}
	if saved.Signoff.SignedAt == "" {
		t.Fatal("T12 必须写入 signedAt（否则签署时间不可审计）")
	}
	if _, perr := time.Parse(time.RFC3339, saved.Signoff.SignedAt); perr != nil {
		t.Errorf("signedAt 不是 RFC3339: %q", saved.Signoff.SignedAt)
	}
	if saved.Signoff.BaselineHash != "sha256:abc" {
		t.Errorf("baselineHash = %q", saved.Signoff.BaselineHash)
	}
}

// TestReviewExhaustionEscalatesToHuman 验证"审查轮次耗尽升级人工"的完整链路。
//
// docs/03 §3.6 的设计：审查 fail 会自动返工，但**不能无限循环**——
// 累计达到 maxRounds 时必须停下等人工裁决。
//
// 这是防止"AI 反复改不好、系统空转烧钱"的关键安全机制。
func TestReviewExhaustionEscalatesToHuman(t *testing.T) {
	const maxRounds = 3
	st := NewStage(1, "立项")

	// START → running
	if r := Apply(st, EvStart, Input{}); !r.Applied || r.Transition != "T1" {
		t.Fatalf("T1 未应用: %+v", r)
	}

	for round := 1; round <= maxRounds; round++ {
		// 产出者回合结束 → gatable
		if r := Apply(st, EvAgentEnd, Input{StopReason: "end_turn"}); !r.Applied {
			t.Fatalf("第 %d 轮 AGENT_END 未应用: %+v", round, r)
		}
		// 门禁 pass → reviewing
		if r := Apply(st, EvEvaluate, Input{Gate: &GateFacts{Overall: "pass", Revision: int64(round)}}); !r.Applied {
			t.Fatalf("第 %d 轮 EVALUATE 未应用: %+v", round, r)
		}
		// 审查 fail
		res := Apply(st, EvReviewEnd, Input{
			Review:          &ReviewFacts{Verdict: "fail", Path: "reviews/1/r" + string(rune('0'+round)) + ".json"},
			MaxReviewRounds: maxRounds,
		})
		if !res.Applied {
			t.Fatalf("第 %d 轮 REVIEW_END 未应用: %+v", round, res)
		}

		if round < maxRounds {
			// 未耗尽：应回到 running 返工
			if res.Transition != "T10" {
				t.Fatalf("第 %d 轮应 T10（返工），实际 %s", round, res.Transition)
			}
			if st.Status != StatusRunning {
				t.Fatalf("第 %d 轮后应为 running，实际 %s", round, st.Status)
			}
		} else {
			// 最后一轮：升级人工
			if res.Transition != "T11" {
				t.Fatalf("第 %d 轮应 T11（升级人工），实际 %s", round, res.Transition)
			}
		}
	}

	// 最终必须停下等人工，而不是继续循环
	if st.Status != StatusHalted {
		t.Errorf("轮次耗尽后应为 halted，实际 %s", st.Status)
	}
	if !st.Flags.NeedsHuman {
		t.Error("轮次耗尽后应置 needsHuman=true（界面要突出显示等人裁决）")
	}
	if st.HaltedReason != "review_exceeded" {
		t.Errorf("haltedReason 应为 review_exceeded，实际 %q", st.HaltedReason)
	}
	if st.Rounds.Review != maxRounds {
		t.Errorf("review 轮次应为 %d，实际 %d", maxRounds, st.Rounds.Review)
	}
}

// TestHaltedCanResume 验证 halted 状态可以通过 T2 恢复（不是死路）。
func TestHaltedCanResume(t *testing.T) {
	st := NewStage(1, "立项")
	st.Status = StatusHalted
	st.HaltedReason = "cancelled"

	r := Apply(st, EvStart, Input{})
	if !r.Applied || r.Transition != "T2" {
		t.Fatalf("halted → START 应走 T2，实际 %+v", r)
	}
	if st.Status != StatusRunning {
		t.Errorf("恢复后应为 running，实际 %s", st.Status)
	}
	// haltedReason 必须清空，否则界面会一直显示旧的停止原因
	if st.HaltedReason != "" {
		t.Errorf("恢复后 haltedReason 应清空，实际 %q", st.HaltedReason)
	}
}
