package vision_test

import (
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"gameflow/internal/vision"
)

// makePNG 生成一张纯色 PNG（相对项目根）。
func makePNG(t *testing.T, root, rel string, w, h int, c color.RGBA) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, c)
		}
	}
	f, err := os.Create(full)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

func hashFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", b)
}

func TestComposeGrid(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < 4; i++ {
		makePNG(t, root, fmt.Sprintf("assets/f%d.png", i), 40, 30, color.RGBA{R: uint8(20 * i), G: 0x40, B: 0x80, A: 0xff})
	}

	sheet, err := vision.Compose(root, []string{
		"assets/f0.png", "assets/f1.png", "assets/f2.png", "assets/f3.png",
	}, vision.LayoutGrid2x2, "evidence/out.png")
	if err != nil {
		t.Fatalf("Compose: %v", err)
	}
	if sheet.Cells != 4 {
		t.Errorf("cells = %d", sheet.Cells)
	}
	if sheet.Width <= 0 || sheet.Height <= 0 {
		t.Errorf("尺寸异常: %dx%d", sheet.Width, sheet.Height)
	}
	out := filepath.Join(root, "evidence", "out.png")
	if _, err := os.Stat(out); err != nil {
		t.Fatalf("拼图未落盘: %v", err)
	}
	// 输出必须是可解码的 PNG
	f, _ := os.Open(out)
	img, err := png.Decode(f)
	f.Close()
	if err != nil {
		t.Fatalf("输出不是合法 PNG: %v", err)
	}
	if img.Bounds().Dx() != sheet.Width || img.Bounds().Dy() != sheet.Height {
		t.Errorf("尺寸与返回值不符: %v vs %dx%d", img.Bounds(), sheet.Width, sheet.Height)
	}
}

// TestComposeDeterministic 验证同样的输入产生逐字节相同的输出（纯确定性）。
func TestComposeDeterministic(t *testing.T) {
	root := t.TempDir()
	makePNG(t, root, "a/1.png", 20, 20, color.RGBA{R: 1, A: 0xff})
	makePNG(t, root, "a/2.png", 20, 20, color.RGBA{G: 1, A: 0xff})

	if _, err := vision.Compose(root, []string{"a/1.png", "a/2.png"}, vision.LayoutGrid2x2, "o1.png"); err != nil {
		t.Fatal(err)
	}
	if _, err := vision.Compose(root, []string{"a/1.png", "a/2.png"}, vision.LayoutGrid2x2, "o2.png"); err != nil {
		t.Fatal(err)
	}
	if hashFile(t, filepath.Join(root, "o1.png")) != hashFile(t, filepath.Join(root, "o2.png")) {
		t.Fatal("同样输入应产生逐字节相同的拼图")
	}

	// 换顺序 → 应不同（顺序有意义）
	if _, err := vision.Compose(root, []string{"a/2.png", "a/1.png"}, vision.LayoutGrid2x2, "o3.png"); err != nil {
		t.Fatal(err)
	}
	if hashFile(t, filepath.Join(root, "o1.png")) == hashFile(t, filepath.Join(root, "o3.png")) {
		t.Fatal("图片顺序变化应改变拼图")
	}
}

func TestComposeMissingImages(t *testing.T) {
	root := t.TempDir()
	makePNG(t, root, "a/1.png", 10, 10, color.RGBA{A: 0xff})

	sheet, err := vision.Compose(root, []string{"a/1.png", "a/missing.png"}, vision.LayoutGrid2x2, "o.png")
	if err != nil {
		t.Fatalf("缺图不应让拼图失败: %v", err)
	}
	if len(sheet.Missing) != 1 || sheet.Missing[0] != "a/missing.png" {
		t.Fatalf("Missing = %v", sheet.Missing)
	}
	if sheet.Cells != 1 {
		t.Errorf("cells = %d, want 1", sheet.Cells)
	}
}

func TestComposeAllMissing(t *testing.T) {
	root := t.TempDir()
	if _, err := vision.Compose(root, []string{"nope.png"}, vision.LayoutGrid2x2, "o.png"); err == nil {
		t.Fatal("全部缺失应报错")
	}
}

func TestComposeRejectsEmpty(t *testing.T) {
	if _, err := vision.Compose(t.TempDir(), nil, vision.LayoutGrid2x2, "o.png"); err == nil {
		t.Fatal("空输入应报错")
	}
}

func TestCollectImagesSorted(t *testing.T) {
	root := t.TempDir()
	for _, n := range []string{"f3.png", "f1.png", "f2.png"} {
		makePNG(t, root, "anim/"+n, 5, 5, color.RGBA{A: 0xff})
	}
	os.WriteFile(filepath.Join(root, "anim", "notes.txt"), []byte("x"), 0o644)

	got, err := vision.CollectImages(root, "anim/*")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"anim/f1.png", "anim/f2.png", "anim/f3.png"}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("顺序不对: got %v", got)
		}
	}
}

func TestScorecardComputeAndValidate(t *testing.T) {
	// 全 3 分、无异常 → pass
	ok := &vision.Scorecard{
		SchemaVersion: 1, CheckID: "s7.character.consistency", Subject: "C002",
		Dimensions: map[string]int{"角色一致性": 3, "风格一致性": 3, "抠像纯度": 3},
	}
	if err := vision.Validate(ok); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if ok.Verdict != vision.VerdictPass {
		t.Fatalf("verdict = %s", ok.Verdict)
	}

	// 存在 P0 → fail
	bad := &vision.Scorecard{
		SchemaVersion: 1, CheckID: "x", Dimensions: map[string]int{"完整性": 3},
		Anomalies: []vision.Anomaly{{Region: "C002/面部", Description: "眼睛缺失", Severity: "P0"}},
	}
	if err := vision.Validate(bad); err != nil {
		t.Fatal(err)
	}
	if bad.Verdict != vision.VerdictFail {
		t.Fatalf("P0 应 fail: %s", bad.Verdict)
	}

	// 维度 ≤1 → fail
	low := &vision.Scorecard{
		SchemaVersion: 1, CheckID: "x", Dimensions: map[string]int{"完整性": 1},
	}
	if err := vision.Validate(low); err != nil {
		t.Fatal(err)
	}
	if low.Verdict != vision.VerdictFail {
		t.Fatalf("维度 1 应 fail: %s", low.Verdict)
	}

	// 自报 verdict 与引擎不一致 → 拒绝
	lie := &vision.Scorecard{
		SchemaVersion: 1, CheckID: "x", Dimensions: map[string]int{"完整性": 0},
		Verdict: vision.VerdictPass,
	}
	if err := vision.Validate(lie); err == nil {
		t.Fatal("自报 pass 但维度 0 应被拒绝")
	}
}

func TestScorecardValidateErrors(t *testing.T) {
	cases := []struct {
		name string
		mut  func(*vision.Scorecard)
	}{
		{"缺 schemaVersion", func(s *vision.Scorecard) { s.SchemaVersion = 0 }},
		{"缺 checkId", func(s *vision.Scorecard) { s.CheckID = "" }},
		{"无维度", func(s *vision.Scorecard) { s.Dimensions = nil }},
		{"分数越界", func(s *vision.Scorecard) { s.Dimensions["x"] = 9 }},
		{"severity 非法", func(s *vision.Scorecard) {
			s.Anomalies = []vision.Anomaly{{Region: "r", Description: "d", Severity: "P9"}}
		}},
		{"异常缺描述", func(s *vision.Scorecard) {
			s.Anomalies = []vision.Anomaly{{Region: "r", Severity: "P1"}}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := &vision.Scorecard{SchemaVersion: 1, CheckID: "x", Dimensions: map[string]int{"a": 2}}
			c.mut(s)
			if err := vision.Validate(s); err == nil {
				t.Fatalf("%s 应校验失败", c.name)
			}
		})
	}
}
