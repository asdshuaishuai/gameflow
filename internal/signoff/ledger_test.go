package signoff_test

import (
	"os"
	"path/filepath"
	"testing"

	"gameflow/internal/signoff"
)

func TestValidateTypes(t *testing.T) {
	valid := []signoff.Record{
		{Type: signoff.TypeSigned, By: "user:local", GateRevision: 7, BaselineHash: "sha256:abc"},
		{Type: signoff.TypeReconfirmed, By: "user:local", GateRevision: 9},
		{Type: signoff.TypeReopened, By: "user:local", Comment: "重新讨论"},
		{Type: signoff.TypeRevoked, Reason: signoff.ReasonUpstreamChanged, Upstream: 3},
		{Type: signoff.TypeRevoked, Reason: signoff.ReasonIntegrityFailed, Detail: "stages/4.json 被外部改写"},
	}
	for i, rec := range valid {
		r := rec
		if err := signoff.Validate(&r); err != nil {
			t.Errorf("第 %d 条合法记录被拒: %v", i, err)
		}
		if r.At == "" {
			t.Errorf("第 %d 条未自动补 at", i)
		}
	}

	invalid := []signoff.Record{
		{Type: "bogus"},
		{Type: signoff.TypeSigned, GateRevision: 7, BaselineHash: "sha256:abc"}, // 缺签署者
		{Type: signoff.TypeSigned, By: "u", BaselineHash: "sha256:abc"},         // 缺 gateRevision
		{Type: signoff.TypeSigned, By: "u", GateRevision: 7},                    // 缺 baselineHash
		{Type: signoff.TypeRevoked, Reason: "whatever"},                         // 非法原因
		{Type: signoff.TypeRevoked, Reason: signoff.ReasonUpstreamChanged},      // 缺 upstream
		{Type: signoff.TypeRevoked, Reason: signoff.ReasonIntegrityFailed},      // 缺 detail
		{Type: signoff.TypeReopened},                                            // 缺操作者
		{Type: signoff.TypeReconfirmed, By: "u"},                                // 缺 gateRevision
	}
	for i, rec := range invalid {
		r := rec
		if err := signoff.Validate(&r); err == nil {
			t.Errorf("第 %d 条非法记录被接受: %+v", i, rec)
		}
	}
}

func TestAppendReadEffective(t *testing.T) {
	root := t.TempDir()
	l := signoff.Open(root)

	// 初始无记录
	signed, last, err := l.Effective(4)
	if err != nil {
		t.Fatal(err)
	}
	if signed || last != nil {
		t.Fatal("初始不应有有效签署")
	}

	// 签署
	if _, err := l.Append(4, signoff.Record{
		Type: signoff.TypeSigned, By: "user:local", GateRevision: 7,
		BaselineHash: "sha256:aaa", AcknowledgedWarnings: []string{"C005"},
	}); err != nil {
		t.Fatalf("签署: %v", err)
	}
	signed, last, _ = l.Effective(4)
	if !signed || last == nil || last.GateRevision != 7 {
		t.Fatalf("签署后状态错误: signed=%v last=%+v", signed, last)
	}

	// 上游变更撤销
	if _, err := l.Append(4, signoff.Record{
		Type: signoff.TypeRevoked, Reason: signoff.ReasonUpstreamChanged, Upstream: 3,
	}); err != nil {
		t.Fatalf("撤销: %v", err)
	}
	signed, _, _ = l.Effective(4)
	if signed {
		t.Fatal("撤销后不应有有效签署")
	}

	// 重新签署后，单纯重跑门禁的重新确认保持有效
	if _, err := l.Append(4, signoff.Record{
		Type: signoff.TypeSigned, By: "user:local", GateRevision: 8, BaselineHash: "sha256:aaa",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Append(4, signoff.Record{
		Type: signoff.TypeReconfirmed, By: "user:local", GateRevision: 9,
	}); err != nil {
		t.Fatal(err)
	}
	signed, last, _ = l.Effective(4)
	if !signed || last == nil || last.GateRevision != 9 {
		t.Fatalf("重新确认后应有效且 gateRevision=9: signed=%v last=%+v", signed, last)
	}

	// 重开 → 无效
	if _, err := l.Append(4, signoff.Record{Type: signoff.TypeReopened, By: "user:local"}); err != nil {
		t.Fatal(err)
	}
	signed, _, _ = l.Effective(4)
	if signed {
		t.Fatal("重开后不应有效")
	}

	// 账本是 append-only：所有记录仍在
	records, err := l.Read(4)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 5 {
		t.Fatalf("记录数 = %d, want 5（append-only 不改写历史）", len(records))
	}

	// 文件落在约定路径
	if _, err := os.Stat(filepath.Join(root, "gameflow", "signoffs", "4.jsonl")); err != nil {
		t.Fatalf("账本路径错误: %v", err)
	}
}

func TestAppendRejectsIllegalWithoutWriting(t *testing.T) {
	root := t.TempDir()
	l := signoff.Open(root)

	if _, err := l.Append(4, signoff.Record{Type: signoff.TypeRevoked, Reason: "bogus"}); err == nil {
		t.Fatal("非法记录应被拒绝")
	}
	records, err := l.Read(4)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 0 {
		t.Fatalf("非法记录不应落盘: %+v", records)
	}
}

func TestStageBounds(t *testing.T) {
	l := signoff.Open(t.TempDir())
	for _, stage := range []int{0, 11, -1} {
		if _, err := l.Append(stage, signoff.Record{
			Type: signoff.TypeReopened, By: "u",
		}); err == nil {
			t.Errorf("stage=%d 应被拒绝", stage)
		}
	}
}
