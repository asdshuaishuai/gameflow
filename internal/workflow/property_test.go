package workflow

import (
	"encoding/json"
	"math/rand"
	"testing"
)

func randomInput(r *rand.Rand) Input {
	in := Input{
		StopReason:           "end_turn",
		HasSignPermission:    r.Intn(2) == 0,
		WarningsAcknowledged: r.Intn(2) == 0,
		NoGateAcknowledged:   r.Intn(2) == 0,
		ReopenConfirmed:      r.Intn(2) == 0,
		UpstreamAffects:      r.Intn(2) == 0,
		MaxReviewRounds:      1 + r.Intn(3),
	}
	if r.Intn(2) == 0 {
		in.StopReason = "cancelled"
	}
	switch r.Intn(4) {
	case 0:
		in.Gate = &GateFacts{Overall: "pass", Revision: int64(r.Intn(10)), Path: "gates/4/x.json"}
	case 1:
		in.Gate = &GateFacts{Overall: "fail", Revision: int64(r.Intn(10))}
	case 2:
		in.Gate = &GateFacts{Overall: "not_applicable", Revision: int64(r.Intn(10))}
	default:
		in.Gate = nil
	}
	switch r.Intn(3) {
	case 0:
		in.Review = &ReviewFacts{Verdict: "pass"}
	case 1:
		in.Review = &ReviewFacts{Verdict: "fail"}
	default:
		in.Review = nil
	}
	return in
}

func randomEvent(r *rand.Rand) Event {
	all := AllEvents()
	return all[r.Intn(len(all))]
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(b)
}

// TestPropertyInvariants 用随机事件序列验证状态机不变量：
//  1. 状态始终合法
//  2. signed 只能经 T12 到达
//  3. 非 Applied 的结果绝不改动状态
//  4. signed ⇔ 有 signoff
//  5. 每次 Apply 都恰好产生至少一条事件记录
func TestPropertyInvariants(t *testing.T) {
	r := rand.New(rand.NewSource(20261203))

	for iter := 0; iter < 200; iter++ {
		st := NewStage(4, "数值设计")
		for step := 0; step < 120; step++ {
			ev := randomEvent(r)
			in := randomInput(r)
			before := mustJSON(t, st)

			res := Apply(st, ev, in)

			if !st.Status.Valid() {
				t.Fatalf("iter=%d step=%d 非法状态 %q", iter, step, st.Status)
			}
			if res.Applied {
				if res.To == StatusSigned && res.Transition != "T12" {
					t.Fatalf("iter=%d step=%d signed 由 %s 产生，必须只能是 T12", iter, step, res.Transition)
				}
				if st.Status != res.To {
					t.Fatalf("iter=%d step=%d Result.To=%s 与状态 %s 不一致", iter, step, res.To, st.Status)
				}
				if res.Transition == "" {
					t.Fatalf("iter=%d step=%d Applied 但无 transition id", iter, step)
				}
			} else {
				if after := mustJSON(t, st); after != before {
					t.Fatalf("iter=%d step=%d 未应用却改动了状态:\nbefore=%s\nafter=%s",
						iter, step, before, after)
				}
			}

			if (st.Status == StatusSigned) != (st.Signoff != nil) {
				t.Fatalf("iter=%d step=%d signed=%v 但 signoff=%v",
					iter, step, st.Status == StatusSigned, st.Signoff)
			}
			if len(res.Events) == 0 {
				t.Fatalf("iter=%d step=%d 未产生任何事件", iter, step)
			}
		}
	}
}

// TestAllowedEventsPerStatus 穷举每个状态允许的事件集合。
func TestAllowedEventsPerStatus(t *testing.T) {
	cases := map[Status][]Event{
		StatusIdle:      {EvStart, EvUpstreamChange},
		StatusRunning:   {EvAgentEnd, EvCancel, EvPause, EvResume, EvUpstreamChange},
		StatusGatable:   {EvEvaluate, EvUpstreamChange},
		StatusReviewing: {EvReviewEnd, EvCancel, EvUpstreamChange},
		StatusSignable:  {EvSign, EvRedo, EvUpstreamChange},
		StatusSigned:    {EvReopen, EvUpstreamChange},
		StatusHalted:    {EvStart, EvUpstreamChange},
	}
	for st, want := range cases {
		got := allowedEvents(st, true)
		gotSet := map[Event]bool{}
		for _, e := range got {
			gotSet[e] = true
		}
		wantSet := map[Event]bool{}
		for _, e := range want {
			wantSet[e] = true
		}
		if len(got) != len(want) {
			t.Errorf("%s 允许事件数 = %d, want %d (%v)", st, len(got), len(want), got)
			continue
		}
		for e := range wantSet {
			if !gotSet[e] {
				t.Errorf("%s 缺少合法事件 %s", st, e)
			}
		}
		for e := range gotSet {
			if !wantSet[e] {
				t.Errorf("%s 多出非法事件 %s", st, e)
			}
		}
	}
}

// TestSignedIsTerminalExceptReopen 验证 signed 是终态（除 REOPEN/上游变更外不可动）。
func TestSignedIsTerminalExceptReopen(t *testing.T) {
	st := NewStage(4, "数值")
	drive(t, st, []step{
		{EvStart, okInput()}, {EvAgentEnd, okInput()}, {EvEvaluate, okInput()},
		{EvReviewEnd, okInput()}, {EvSign, okInput()},
	})

	for _, ev := range AllEvents() {
		if ev == EvReopen || ev == EvUpstreamChange {
			continue
		}
		before := mustJSON(t, st)
		res := Apply(st, ev, okInput())
		if res.Applied {
			t.Errorf("signed 上 %s 不应被接受: %+v", ev, res)
		}
		if after := mustJSON(t, st); after != before {
			t.Errorf("signed 上 %s 改动了状态", ev)
		}
	}
}
