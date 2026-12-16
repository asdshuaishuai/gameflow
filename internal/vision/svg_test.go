package vision_test

import (
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gameflow/internal/vision"
)

const sampleSVG = `<?xml version="1.0"?>
<svg xmlns="http://www.w3.org/2000/svg" width="200" height="100">
  <rect x="10" y="10" width="80" height="40" fill="#ff0000"/>
  <circle cx="150" cy="30" r="20" fill="blue"/>
  <line x1="0" y1="90" x2="200" y2="90" stroke="black" stroke-width="2"/>
  <text x="100" y="60" font-size="12" text-anchor="middle">流程图</text>
</svg>`

func TestRenderSVGShapes(t *testing.T) {
	img, stats, err := vision.RenderSVG([]byte(sampleSVG))
	if err != nil {
		t.Fatalf("RenderSVG: %v", err)
	}
	if stats.Width != 200 || stats.Height != 100 {
		t.Fatalf("尺寸 = %dx%d, want 200x100", stats.Width, stats.Height)
	}
	if stats.Shapes < 3 {
		t.Errorf("图元数 = %d, want >= 3", stats.Shapes)
	}
	if stats.Texts != 1 {
		t.Errorf("文本数 = %d, want 1", stats.Texts)
	}
	if len(stats.Skipped) != 0 {
		t.Errorf("不应有跳过的图元: %v", stats.Skipped)
	}

	// 红矩形内部应是红色（允许轻微色差）
	r, g, b, _ := img.At(50, 30).RGBA()
	if r>>8 < 200 || g>>8 > 60 || b>>8 > 60 {
		t.Errorf("矩形区域颜色 = (%d,%d,%d), want 偏红", r>>8, g>>8, b>>8)
	}
	// 蓝色圆内部应是蓝
	r2, g2, b2, _ := img.At(150, 30).RGBA()
	if b2>>8 < 150 || r2>>8 > 120 {
		t.Errorf("圆形区域颜色 = (%d,%d,%d), want 偏蓝", r2>>8, g2>>8, b2>>8)
	}
	// 左上角（无图元）应是白底
	r3, g3, b3, _ := img.At(2, 2).RGBA()
	if r3>>8 < 240 || g3>>8 < 240 || b3>>8 < 240 {
		t.Errorf("空白处应为白底，实际 (%d,%d,%d)", r3>>8, g3>>8, b3>>8)
	}
}

func TestRenderSVGReportsSkippedShapes(t *testing.T) {
	svg := `<svg width="100" height="100">
	  <path d="M0 0 L100 100"/>
	  <image href="x.png" width="10" height="10"/>
	</svg>`
	_, stats, err := vision.RenderSVG([]byte(svg))
	if err != nil {
		t.Fatal(err)
	}
	if len(stats.Skipped) != 2 {
		t.Fatalf("应报告 2 个不支持的图元，实际 %v", stats.Skipped)
	}
	// 不静默：必须告诉调用方图不完整
	if !strings.Contains(strings.Join(stats.Skipped, ","), "path") {
		t.Errorf("应包含 path: %v", stats.Skipped)
	}
}

func TestRenderSVGTransform(t *testing.T) {
	svg := `<svg width="200" height="200">
	  <g transform="translate(50,50)">
	    <rect x="0" y="0" width="40" height="40" fill="green"/>
	  </g>
	</svg>`
	img, stats, err := vision.RenderSVG([]byte(svg))
	if err != nil {
		t.Fatal(err)
	}
	if stats.Shapes != 1 {
		t.Fatalf("图元数 = %d", stats.Shapes)
	}
	// translate(50,50) 后矩形在 (50,50)-(90,90)
	r, g, _, _ := img.At(70, 70).RGBA()
	if g>>8 < 100 || r>>8 > 120 {
		t.Errorf("translate 后位置不对，颜色 (%d,%d)", r>>8, g>>8)
	}
	// 原位置 (10,10) 应是白底
	r2, g2, b2, _ := img.At(10, 10).RGBA()
	if r2>>8 < 240 && g2>>8 < 240 && b2>>8 < 240 {
		t.Error("原位置不应有图元")
	}
}

func TestRenderSVGViewBoxFallback(t *testing.T) {
	svg := `<svg viewBox="0 0 320 240"><rect x="0" y="0" width="320" height="240" fill="white"/></svg>`
	_, stats, err := vision.RenderSVG([]byte(svg))
	if err != nil {
		t.Fatal(err)
	}
	if stats.Width != 320 || stats.Height != 240 {
		t.Fatalf("viewBox 兜底尺寸 = %dx%d", stats.Width, stats.Height)
	}
}

func TestRenderSVGRejectsHugeCanvas(t *testing.T) {
	svg := `<svg width="9000" height="9000"><rect width="10" height="10"/></svg>`
	if _, _, err := vision.RenderSVG([]byte(svg)); err == nil {
		t.Fatal("超大画布应被拒绝（防 OOM）")
	}
}

func TestRenderSVGInvalidXML(t *testing.T) {
	if _, _, err := vision.RenderSVG([]byte("<svg><unclosed>")); err == nil {
		t.Fatal("非法 XML 应报错")
	}
}

func TestRasterizeSVGWritesPNG(t *testing.T) {
	root := t.TempDir()
	svgRel := "context/05_流程图.svg"
	pngRel := "context/05_流程图.png"

	full := filepath.Join(root, filepath.FromSlash(svgRel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(sampleSVG), 0o644); err != nil {
		t.Fatal(err)
	}

	stats, err := vision.RasterizeSVG(root, svgRel, pngRel)
	if err != nil {
		t.Fatalf("RasterizeSVG: %v", err)
	}
	if stats.Shapes < 3 {
		t.Errorf("图元数 = %d", stats.Shapes)
	}

	out := filepath.Join(root, filepath.FromSlash(pngRel))
	img, err := vision.LoadImage(out)
	if err != nil {
		t.Fatalf("生成的 PNG 无法读取: %v", err)
	}
	if img.Bounds().Dx() != 200 || img.Bounds().Dy() != 100 {
		t.Errorf("PNG 尺寸 = %v", img.Bounds())
	}
	// 确认不是纯白（确实画了东西）
	nonWhite := 0
	for y := 0; y < 100; y++ {
		for x := 0; x < 200; x++ {
			r, g, b, _ := img.At(x, y).RGBA()
			if r>>8 < 240 || g>>8 < 240 || b>>8 < 240 {
				nonWhite++
			}
		}
	}
	if nonWhite < 100 {
		t.Errorf("PNG 几乎全白，栅格化可能失效（非白像素 %d）", nonWhite)
	}
}

func TestParseColorBehaviors(t *testing.T) {
	// 通过渲染间接验证颜色解析（parseColor 未导出）
	svg := `<svg width="30" height="10">
	  <rect x="0" y="0" width="10" height="10" fill="none"/>
	  <rect x="10" y="0" width="10" height="10" fill="#0f0"/>
	  <rect x="20" y="0" width="10" height="10" fill="gray"/>
	</svg>`
	img, _, err := vision.RenderSVG([]byte(svg))
	if err != nil {
		t.Fatal(err)
	}
	// fill=none → 保持白底
	r, g, b, _ := img.At(5, 5).RGBA()
	if r>>8 < 240 && g>>8 < 240 && b>>8 < 240 {
		t.Errorf("fill=none 应保持背景色，实际 (%d,%d,%d)", r>>8, g>>8, b>>8)
	}
	// #0f0 → 绿色
	_, g2, _, _ := img.At(15, 5).RGBA()
	if g2>>8 < 150 {
		t.Errorf("#0f0 应为绿，G=%d", g2>>8)
	}
	// gray → 中灰
	r3, _, _, _ := img.At(25, 5).RGBA()
	if r3>>8 < 100 || r3>>8 > 180 {
		t.Errorf("gray 应为中灰，R=%d", r3>>8)
	}
	_ = color.RGBA{}
}

// TestTextRendersRealGlyphs 是重要回归守卫：
// text 必须渲染成**真实字形**，不能是实心色块。
//
// 背景：早期实现为了不引入字体依赖，把 text 画成占位矩形。真实 Claude 视觉评审
// 通过解码 PNG 像素发现"全图仅 12 种颜色、无任何抗锯齿过渡像素，文字没有字形"，
// 判 text_legibility=0 并 fail。那个判定是对的——看不懂的图不能当验收证据。
//
// 判定方法：真实字形渲染会产生大量**中间灰度**（抗锯齿），色块只有纯色。
func TestTextRendersRealGlyphs(t *testing.T) {
	if !vision.FontAvailable() {
		// 不静默跳过：这是一个**关键能力的回归守卫**（防止文字退化成色块）。
		// 静默跳过等于"声称有保障但实际没测"——比没有这个测试更糟。
		//
		// 如果环境确实没有字体，设置 GAMEFLOW_ALLOW_NO_FONT=1 显式承认跳过，
		// 这样 CI 日志里能看到"这个保证本次未验证"。
		if os.Getenv("GAMEFLOW_ALLOW_NO_FONT") == "1" {
			t.Skip("环境无字体且已显式允许跳过（GAMEFLOW_ALLOW_NO_FONT=1）")
		}
		t.Fatal("本机无可用字体，关键回归守卫无法执行。" +
			"字形渲染是 L2 视觉验收的基础，不允许静默跳过；" +
			"如确认环境无法提供字体，设 GAMEFLOW_ALLOW_NO_FONT=1 显式跳过")
	}

	svg := `<svg width="200" height="60">
	  <rect x="0" y="0" width="200" height="60" fill="white"/>
	  <text x="10" y="40" font-size="28" fill="black">关卡流程</text>
	</svg>`
	img, stats, err := vision.RenderSVG([]byte(svg))
	if err != nil {
		t.Fatalf("RenderSVG: %v", err)
	}
	if stats.Texts != 1 {
		t.Fatalf("文本数 = %d", stats.Texts)
	}

	// 统计灰阶层次：真实字形抗锯齿会产生多级灰度
	grays := map[uint8]bool{}
	dark := 0
	for y := 0; y < 60; y++ {
		for x := 0; x < 200; x++ {
			r, _, _, _ := img.At(x, y).RGBA()
			v := uint8(r >> 8)
			grays[v] = true
			if v < 100 {
				dark++
			}
		}
	}
	if dark == 0 {
		t.Fatal("没有任何深色像素：文字没被画出来")
	}
	// 抗锯齿标志：灰度层次应远多于"纯黑+纯白"两层
	if len(grays) < 8 {
		t.Errorf("灰度层次只有 %d 种，疑似没有抗锯齿/未渲染字形（色块只会产生 2-3 种）", len(grays))
	}

	// 文字宽度应该 > 0 且占据合理区域（用不同字符数对比）
	small := `<svg width="200" height="60"><text x="0" y="40" font-size="28">一</text></svg>`
	big := `<svg width="200" height="60"><text x="0" y="40" font-size="28">一二三四五</text></svg>`
	imgS, _, _ := vision.RenderSVG([]byte(small))
	imgB, _, _ := vision.RenderSVG([]byte(big))
	countDark := func(im image.Image) int {
		n := 0
		for y := 0; y < 60; y++ {
			for x := 0; x < 200; x++ {
				r, _, _, _ := im.At(x, y).RGBA()
				if r>>8 < 128 {
					n++
				}
			}
		}
		return n
	}
	if countDark(imgB) <= countDark(imgS) {
		t.Errorf("更长的文本应占更多像素：1 字=%d, 5 字=%d",
			countDark(imgS), countDark(imgB))
	}
}
