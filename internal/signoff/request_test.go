package signoff_test

import (
	"os"
	"path/filepath"
	"testing"

	"gameflow/internal/signoff"
)

func TestAppendAndReadRequests(t *testing.T) {
	root := t.TempDir()
	if _, err := signoff.AppendRequest(root, signoff.Request{
		Stage: 1, By: "agent", Summary: "产出就绪", GateRevision: 3,
		Warnings: []string{"P1 某问题"},
	}); err != nil {
		t.Fatalf("AppendRequest: %v", err)
	}

	reqs, err := signoff.ReadRequests(root, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(reqs) != 1 {
		t.Fatalf("记录数 = %d", len(reqs))
	}
	if reqs[0].GateRevision != 3 || reqs[0].By != "agent" {
		t.Fatalf("内容错误: %+v", reqs[0])
	}
	if _, err := os.Stat(filepath.Join(root, "gameflow", "signoffs", "1.requests.jsonl")); err != nil {
		t.Fatalf("请求日志未落盘: %v", err)
	}
}

func TestRequestsAreAppendOnly(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < 3; i++ {
		if _, err := signoff.AppendRequest(root, signoff.Request{Stage: 2, GateRevision: int64(i + 1)}); err != nil {
			t.Fatal(err)
		}
	}
	reqs, _ := signoff.ReadRequests(root, 2)
	if len(reqs) != 3 {
		t.Fatalf("append-only 应保留 3 条，实际 %d", len(reqs))
	}
}

func TestPendingRequest(t *testing.T) {
	root := t.TempDir()

	// 没有请求 → nil
	if got := signoff.PendingRequest(root, 1, 5); got != nil {
		t.Fatalf("无请求时不应有待签请求: %+v", got)
	}

	// 基于旧门禁的请求应过期
	if _, err := signoff.AppendRequest(root, signoff.Request{Stage: 1, GateRevision: 2}); err != nil {
		t.Fatal(err)
	}
	if got := signoff.PendingRequest(root, 1, 5); got != nil {
		t.Fatalf("基于 gateRev=2 的请求在 gateRev=5 时应过期: %+v", got)
	}

	// 当前门禁的请求有效
	if _, err := signoff.AppendRequest(root, signoff.Request{Stage: 1, GateRevision: 5}); err != nil {
		t.Fatal(err)
	}
	got := signoff.PendingRequest(root, 1, 5)
	if got == nil || got.GateRevision != 5 {
		t.Fatalf("应返回 gateRev=5 的请求: %+v", got)
	}
}

func TestHasRequestAt(t *testing.T) {
	root := t.TempDir()
	if signoff.HasRequestAt(root, 1, 3) {
		t.Error("没有记录时应为 false")
	}
	if _, err := signoff.AppendRequest(root, signoff.Request{Stage: 1, GateRevision: 3}); err != nil {
		t.Fatal(err)
	}
	if !signoff.HasRequestAt(root, 1, 3) {
		t.Error("同门禁版本应检测到已请求")
	}
	if signoff.HasRequestAt(root, 1, 4) {
		t.Error("不同门禁版本不应误判")
	}
}

func TestAppendRequestValidatesStage(t *testing.T) {
	root := t.TempDir()
	for _, stage := range []int{0, 11, -1} {
		if _, err := signoff.AppendRequest(root, signoff.Request{Stage: stage}); err == nil {
			t.Errorf("stage=%d 应被拒绝", stage)
		}
	}
}
