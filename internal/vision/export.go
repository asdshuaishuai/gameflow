package vision

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// RenderSVGString 是把 SVG 文本渲染成 PNG 的便捷入口（供 MCP 工具使用）。
//
// 返回 PNG 的相对路径与渲染统计；warnings 里会包含"哪些图元被跳过"，
// 因为**画出不完整的图却不说**会让视觉评审基于错误证据下结论。
func RenderSVGString(root, svgText, pngRel string) (string, []string, error) {
	img, stats, err := RenderSVG([]byte(svgText))
	if err != nil {
		return "", stats.Warnings, err
	}

	outFull := filepath.Join(root, filepath.FromSlash(pngRel))
	if err := os.MkdirAll(filepath.Dir(outFull), 0o755); err != nil {
		return "", nil, err
	}
	f, err := os.Create(outFull)
	if err != nil {
		return "", nil, err
	}
	if err := encodePNG(f, img); err != nil {
		f.Close()
		return "", nil, err
	}
	if err := f.Close(); err != nil {
		return "", nil, err
	}

	warnings := stats.Warnings
	if len(stats.Skipped) > 0 {
		warnings = append(warnings, fmt.Sprintf(
			"以下图元不支持、已跳过（图可能不完整）：%s", strings.Join(uniq(stats.Skipped), "、")))
	}
	if stats.Texts > 0 {
		warnings = append(warnings, fmt.Sprintf(
			"%d 处文本以占位块呈现（不做字形渲染）", stats.Texts))
	}
	return pngRel, warnings, nil
}

// EmbedSVG 把 PNG 文件读成 data URL（供 UI 直接显示，避免文件协议限制）。
func EmbedSVG(full string) (string, error) {
	b, err := os.ReadFile(full)
	if err != nil {
		return "", err
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(b), nil
}

func uniq(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}
