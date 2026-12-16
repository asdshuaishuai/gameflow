package canvas_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gameflow/internal/canvas"
)

const (
	idA = "01HZ3K8N9VXQ2R7M4T6B8C0D2E"
	idB = "01HZ3K8N9VXQ2R7M4T6B8C0D2F"
	idC = "01HZ3K8N9VXQ2R7M4T6B8C0D2G"
	idE = "01HZ3K8N9VXQ2R7M4T6B8C0D2H"
)

func board(nodes ...canvas.Node) *canvas.Board {
	return &canvas.Board{
		SchemaVersionValue: 1, RevisionValue: 1, ID: "b_concept", Title: "概念板",
		Nodes: nodes,
	}
}

func TestValidateOK(t *testing.T) {
	b := board(
		canvas.Node{ID: idA, Type: canvas.NodeImage, Title: "定妆照", Ref: "context/07_素材/a.png"},
		canvas.Node{ID: idB, Type: canvas.NodeNote, Title: "批注", Text: "这里要改"},
	)
	if err := canvas.Validate(b); err != nil {
		t.Fatalf("应通过校验: %v", err)
	}
}

func TestValidateRejectsNonULID(t *testing.T) {
	b := board(canvas.Node{ID: "1", Type: canvas.NodeNote, Text: "x"})
	if err := canvas.Validate(b); err == nil {
		t.Fatal("非 ULID 的 id 应被拒绝（旧原型 len+1 的缺陷）")
	}
}

func TestValidateRejectsDuplicateID(t *testing.T) {
	b := board(
		canvas.Node{ID: idA, Type: canvas.NodeNote, Text: "x"},
		canvas.Node{ID: idA, Type: canvas.NodeNote, Text: "y"},
	)
	if err := canvas.Validate(b); err == nil || !strings.Contains(err.Error(), "重复") {
		t.Fatalf("重复 id 应被拒绝: %v", err)
	}
}

func TestValidateEdgeReferences(t *testing.T) {
	b := board(canvas.Node{ID: idA, Type: canvas.NodeNote, Text: "x"})
	b.Edges = []canvas.Edge{{ID: idE, From: idA, To: idB, Label: "derives"}}
	if err := canvas.Validate(b); err == nil || !strings.Contains(err.Error(), "不存在") {
		t.Fatalf("边指向不存在节点应被拒绝: %v", err)
	}
}

func TestValidateUpstreamReferences(t *testing.T) {
	b := board(canvas.Node{ID: idA, Type: canvas.NodeNote, Text: "x", Upstream: []string{idB}})
	if err := canvas.Validate(b); err == nil || !strings.Contains(err.Error(), "upstream") {
		t.Fatalf("upstream 指向不存在节点应被拒绝: %v", err)
	}
}

func TestValidateRequiredRef(t *testing.T) {
	cases := []canvas.NodeType{canvas.NodeImage, canvas.NodeMedia, canvas.NodeParam, canvas.NodeDoc, canvas.NodeFrameSeq}
	for _, typ := range cases {
		b := board(canvas.Node{ID: idA, Type: typ, Title: "x"})
		if err := canvas.Validate(b); err == nil {
			t.Errorf("%s 缺 ref 应被拒绝", typ)
		}
	}
	// shot 不需要 ref，note 需要 text
	if err := canvas.Validate(board(canvas.Node{ID: idA, Type: canvas.NodeShot, Title: "镜头"})); err != nil {
		t.Errorf("shot 不应强制 ref: %v", err)
	}
	if err := canvas.Validate(board(canvas.Node{ID: idA, Type: canvas.NodeNote, Title: "批注"})); err == nil {
		t.Error("note 缺 text 应被拒绝")
	}
}

func TestValidateSelfUpstream(t *testing.T) {
	b := board(canvas.Node{ID: idA, Type: canvas.NodeNote, Text: "x", Upstream: []string{idA}})
	if err := canvas.Validate(b); err == nil || !strings.Contains(err.Error(), "自己") {
		t.Fatalf("上游指向自己应被拒绝: %v", err)
	}
}

// TestStalePropagation 验证陈旧传播：上游内容变了，下游节点标记 stale。
func TestStalePropagation(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "context", "07_素材"), 0o755); err != nil {
		t.Fatal(err)
	}
	upPath := filepath.Join(root, "context", "07_素材", "concept.png")
	if err := os.WriteFile(upPath, []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}

	b := board(
		canvas.Node{ID: idA, Type: canvas.NodeImage, Title: "上游", Ref: "context/07_素材/concept.png"},
		canvas.Node{ID: idB, Type: canvas.NodeImage, Title: "下游", Ref: "context/07_素材/derived.png"},
	)

	// 记录"生成时"的上游指纹
	fp, err := b.Fingerprint(root, &b.Nodes[0])
	if err != nil {
		t.Fatal(err)
	}
	b.Nodes[1].Upstream = []string{idA}
	b.Nodes[1].LastGeneratedFrom = map[string]string{idA: fp}

	stale, err := canvas.StaleNodes(root, b)
	if err != nil {
		t.Fatal(err)
	}
	if len(stale) != 0 {
		t.Fatalf("上游未变，不应 stale: %+v", stale)
	}

	// 上游内容变化 → 下游 stale
	if err := os.WriteFile(upPath, []byte("v2-changed"), 0o644); err != nil {
		t.Fatal(err)
	}
	stale2, err := canvas.StaleNodes(root, b)
	if err != nil {
		t.Fatal(err)
	}
	if len(stale2) != 1 || stale2[0].NodeID != idB {
		t.Fatalf("上游变更后下游应 stale: %+v", stale2)
	}
	if len(stale2[0].Changed) != 1 || stale2[0].Changed[0] != idA {
		t.Errorf("应指出变更的上游: %+v", stale2[0])
	}
}

// TestStaleIgnoresNodesWithoutHistory 验证"从未生成过"不算 stale。
func TestStaleIgnoresNodesWithoutHistory(t *testing.T) {
	root := t.TempDir()
	b := board(
		canvas.Node{ID: idA, Type: canvas.NodeNote, Text: "上游"},
		canvas.Node{ID: idB, Type: canvas.NodeNote, Text: "下游", Upstream: []string{idA}},
	)
	stale, err := canvas.StaleNodes(root, b)
	if err != nil {
		t.Fatal(err)
	}
	if len(stale) != 0 {
		t.Fatalf("没有生成历史时不应 stale: %+v", stale)
	}
}

func TestCheckReferences(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "context"), 0o755)
	os.WriteFile(filepath.Join(root, "context", "exists.png"), []byte("x"), 0o644)

	b := board(
		canvas.Node{ID: idA, Type: canvas.NodeImage, Ref: "context/exists.png"},
		canvas.Node{ID: idB, Type: canvas.NodeImage, Ref: "context/missing.png"},
		canvas.Node{ID: idC, Type: canvas.NodeDoc, Ref: "context/03_GDD.md#section"},
	)
	missing := canvas.CheckReferences(root, b)
	if len(missing) != 2 {
		t.Fatalf("应报告 2 个缺失引用: %v", missing)
	}
	if !strings.Contains(strings.Join(missing, ","), "missing.png") {
		t.Errorf("应包含 missing.png: %v", missing)
	}
}

func TestCombineFillsDefaultLayout(t *testing.T) {
	root := t.TempDir()
	b := board(canvas.Node{ID: idA, Type: canvas.NodeNote, Text: "x"})
	out := canvas.Combine(root, b, nil)
	if out.Layout == nil || out.Layout.Nodes == nil {
		t.Fatal("布局缺失时应给出默认布局")
	}
	if len(out.Problems) == 0 {
		t.Error("应提示布局缺失")
	}
	if out.Layout.Viewport.Zoom != 1 {
		t.Errorf("默认缩放应为 1: %v", out.Layout.Viewport.Zoom)
	}
}

func TestDocIDsSeparated(t *testing.T) {
	if !strings.HasPrefix(canvas.BoardDocID("b1"), "canvas/boards/") {
		t.Error("语义文件应在 boards/")
	}
	if !strings.HasPrefix(canvas.LayoutDocID("b1"), "canvas/editor/") {
		t.Error("布局文件应在 editor/（语义/布局分离）")
	}
}
