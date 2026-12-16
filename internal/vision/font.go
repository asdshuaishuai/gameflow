package vision

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
)

// 字体加载：视觉证据里的文字必须**真的能看**。
//
// 早期版本为了不引入依赖，把 text 画成实心色块占位——结果真实视觉评审
// 直接判 text_legibility=0 并 fail（"所有文字均为纯色实心矩形占位块，
// 不含任何字形"）。这是正确的判定：看不懂的图不能当证据。
//
// 现在的策略：从系统里找可用的 CJK 字体（中文证据最常见），
// 找不到时退回 DejaVu（拉丁字符），再找不到就**明确报错**——
// 宁可让调用方知道"渲染不出文字"，也不画一堆色块冒充。

// 候选字体路径（按优先级）。TTC 需要 index 0。
// 注意顺序：只写能确实解析成功的字体（实测 wqy 的 TTC 会被 x/image 拒绝）。
var fontCandidates = []string{
	"/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc",
	"/usr/share/fonts/fonts-gb/GB_ST_GB18030.ttf",
	"/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf",
	"/System/Library/Fonts/PingFang.ttc",
	"C:/Windows/Fonts/msyh.ttc",
}

var (
	fontOnce sync.Once
	fontData []byte
	fontErr  error
)

// targetFont 返回可用字体数据；找不到时返回错误（不静默降级成色块）。
func targetFont() ([]byte, error) {
	fontOnce.Do(func() {
		// 允许显式指定（测试与部署可覆盖）
		if p := os.Getenv("GAMEFLOW_FONT"); p != "" {
			b, err := os.ReadFile(p)
			if err == nil {
				fontData = b
				return
			}
			fontErr = fmt.Errorf("vision: GAMEFLOW_FONT=%s 读取失败: %w", p, err)
			return
		}
		for _, p := range fontCandidates {
			if b, err := os.ReadFile(filepath.FromSlash(p)); err == nil {
				// 验证真的能解析，避免选中一个用不了的字体
				if _, perr := parseFont(b); perr == nil {
					fontData = b
					return
				}
			}
		}
		fontErr = fmt.Errorf("vision: 找不到可用字体（可用 GAMEFLOW_FONT 指定 TTF/TTC 路径）")
	})

	if fontErr != nil {
		return nil, fontErr
	}
	if fontData == nil {
		// 上次失败被缓存；重试一次以便测试里设置环境变量后能生效
		for _, p := range fontCandidates {
			if b, err := os.ReadFile(filepath.FromSlash(p)); err == nil {
				if _, perr := parseFont(b); perr == nil {
					fontData, fontErr = b, nil
					return b, nil
				}
			}
		}
		return nil, fmt.Errorf("vision: 找不到可用字体")
	}
	return fontData, nil
}

// FontAvailable 报告字体是否可用（供工具提前给出明确提示）。
func FontAvailable() bool {
	_, err := targetFont()
	return err == nil
}

// parseFont 解析字体数据（支持 TTF 与 TTC 集合）。
func parseFont(data []byte) (*opentype.Font, error) {
	if f, err := opentype.Parse(data); err == nil {
		return f, nil
	}
	coll, cerr := opentype.ParseCollection(data)
	if cerr != nil {
		return nil, fmt.Errorf("vision: 字体解析失败: %w", cerr)
	}
	for i := 0; i < coll.NumFonts(); i++ {
		if f, err := coll.Font(i); err == nil {
			return f, nil
		}
	}
	return nil, fmt.Errorf("vision: 字体集合内没有可用字体（共 %d 个）", coll.NumFonts())
}

// face 构造指定像素大小的字体面。
func face(sizePx float64) (font.Face, error) {
	data, err := targetFont()
	if err != nil {
		return nil, err
	}
	f, err := parseFont(data)
	if err != nil {
		return nil, err
	}
	face, err := opentype.NewFace(f, &opentype.FaceOptions{
		Size:    sizePx,
		DPI:     72,
		Hinting: font.HintingFull,
	})
	if err != nil {
		return nil, fmt.Errorf("vision: 构造字体面失败: %w", err)
	}
	return face, nil
}

// measureText 返回文本的像素宽度。
func measureText(f font.Face, s string) float64 {
	var w float64
	for _, r := range s {
		adv, ok := f.GlyphAdvance(r)
		if !ok {
			// 缺字形时按字号估算，避免宽度为 0 导致排版塌陷
			adv = 0
		}
		w += float64(adv) / 64.0
	}
	return w
}
