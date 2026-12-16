package gate_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"gameflow/internal/gate"
	"gameflow/internal/projectstore"
)

func TestReportPersistence(t *testing.T) {
	root := setupProject(t, stage1Files())
	if err := os.MkdirAll(filepath.Join(root, "gameflow"), 0o755); err != nil {
		t.Fatal(err)
	}
	s, err := projectstore.Open(root)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	ctx := context.Background()

	// 第一次求值
	rev1, err := gate.NextGateRevision(s.Root(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if rev1 != 1 {
		t.Fatalf("首次 gateRevision = %d, want 1", rev1)
	}

	rep := evaluateStage1(t, root)
	out, err := gate.Save(ctx, s, &rep, rev1, "gate-req-1")
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	if out.Status != projectstore.StatusOK {
		t.Fatalf("保存状态 = %v", out.Status)
	}

	// 文件必须落在 gameflow/gates/1/1.json
	path := filepath.Join(root, "gameflow", "gates", "1", "1.json")
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("报告未落到约定路径: %v", err)
	}

	// 下一次求值取号递增
	rev2, err := gate.NextGateRevision(s.Root(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if rev2 != 2 {
		t.Fatalf("第二次 gateRevision = %d, want 2", rev2)
	}

	rep2 := evaluateStage1(t, root)
	if _, err := gate.Save(ctx, s, &rep2, rev2, "gate-req-2"); err != nil {
		t.Fatal(err)
	}

	// Latest 返回最新一份
	latest, err := gate.Latest(s, 1)
	if err != nil {
		t.Fatalf("Latest: %v", err)
	}
	if latest.GateRevision != 2 {
		t.Fatalf("Latest.GateRevision = %d, want 2", latest.GateRevision)
	}
	if latest.Overall != gate.OverallPass {
		t.Errorf("Latest.Overall = %s", latest.Overall)
	}
}

func TestSaveIsIdempotent(t *testing.T) {
	root := setupProject(t, stage1Files())
	if err := os.MkdirAll(filepath.Join(root, "gameflow"), 0o755); err != nil {
		t.Fatal(err)
	}
	s, err := projectstore.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	rep := evaluateStage1(t, root)
	first, err := gate.Save(ctx, s, &rep, 1, "same-req")
	if err != nil || first.Status != projectstore.StatusOK || first.Replayed {
		t.Fatalf("首次保存: %+v %v", first.Status, err)
	}

	rep2 := evaluateStage1(t, root)
	second, err := gate.Save(ctx, s, &rep2, 1, "same-req")
	if err != nil {
		t.Fatal(err)
	}
	if !second.Replayed {
		t.Fatalf("同 requestId 应重放: %+v", second)
	}
}

// 编译期断言：Report 必须满足存储层文档接口。
var _ projectstore.Document = (*gate.Report)(nil)
