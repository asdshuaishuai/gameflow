// Package vision 实现 L2 视觉验收的基础设施（docs/03 §6.4）。
//
// 两块职责：
//  1. 拼图（contact sheet）：把多张图拼成一张，纯确定性，标准库 image 完成；
//  2. 评分卡（VisionScorecard）：结构化视觉评审结论的类型与判定。
//
// 视觉评审会话本身在 Core 里编排（与审查者类似的独立 agent 会话），
// 本包不依赖 agent，只做"图"与"评分"这两件纯函数的事。
package vision

import (
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gameflow/internal/projectstore"
)

// Layout 描述拼图网格。
type Layout struct {
	Cols int
	Rows int
	// Cell 是单格目标尺寸；为 0 时按图片原始尺寸取最大。
	Cell int
	// Gap 是格间距（像素）。
	Gap int
	// Pad 是外留白。
	Pad int
}

// 预置布局（对应 docs/03 §6.4 的表格）。
var (
	// LayoutAdaptive 角色一致性：自适应（按图数与列数自动算行）。
	LayoutAdaptive = Layout{Cols: 4, Gap: 8, Pad: 8}
	// LayoutGrid2x4 风格一致性。
	LayoutGrid2x4 = Layout{Cols: 4, Rows: 2, Gap: 8, Pad: 8}
	// LayoutGrid4x3 帧连续性（12 帧）。
	LayoutGrid4x3 = Layout{Cols: 4, Rows: 3, Gap: 6, Pad: 6}
	// LayoutGrid2x2 Demo 拼图。
	LayoutGrid2x2 = Layout{Cols: 2, Rows: 2, Gap: 8, Pad: 8}
)

// Sheet 是拼图结果。
type Sheet struct {
	Path   string
	Width  int
	Height int
	Cells  int
	// Missing 是"期望存在但缺失"的图片路径（不影响拼图，但要报给评审者）。
	Missing []string
}

var supported = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true,
}

// Compose 把 paths（相对项目根）按 layout 拼成一张图，写到 outRel（相对项目根）。
//
// 纯确定性：同样的输入与布局产生逐字节相同的 PNG（不写时间戳等元数据）。
// 缺图不报错——记录在 Missing 里，让评审者知道证据不全。
func Compose(root string, paths []string, layout Layout, outRel string) (Sheet, error) {
	if len(paths) == 0 {
		return Sheet{}, errors.New("vision: 没有要拼的图片")
	}
	if layout.Cols <= 0 {
		return Sheet{}, errors.New("vision: cols 必须 > 0")
	}

	cols := layout.Cols
	rows := layout.Rows
	if rows <= 0 {
		rows = (len(paths) + cols - 1) / cols
	}
	if cols*rows < len(paths) {
		rows = (len(paths) + cols - 1) / cols
	}

	gap := layout.Gap
	pad := layout.Pad

	// 先读图，同时确定单格尺寸。
	type cell struct {
		img image.Image
		rel string
	}
	var cells []cell
	var missing []string
	maxW, maxH := 0, 0
	for _, rel := range paths {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if !supported[strings.ToLower(filepath.Ext(full))] {
			missing = append(missing, rel)
			continue
		}
		f, err := os.Open(full)
		if err != nil {
			missing = append(missing, rel)
			continue
		}
		img, derr := png.Decode(f)
		f.Close()
		if derr != nil {
			// 非 PNG（或损坏）先按缺失记录，避免整张拼图失败。
			missing = append(missing, rel)
			continue
		}
		b := img.Bounds()
		if b.Dx() > maxW {
			maxW = b.Dx()
		}
		if b.Dy() > maxH {
			maxH = b.Dy()
		}
		cells = append(cells, cell{img: img, rel: rel})
	}

	if len(cells) == 0 {
		return Sheet{Missing: missing}, fmt.Errorf("vision: 没有可解码的图片（共 %d 张）", len(paths))
	}

	cw, ch := maxW, maxH
	if layout.Cell > 0 {
		cw, ch = layout.Cell, layout.Cell
	}

	width := pad*2 + cols*cw + (cols-1)*gap
	height := pad*2 + rows*ch + (rows-1)*gap
	dst := image.NewRGBA(image.Rect(0, 0, width, height))

	// 背景：中性灰，便于看出抠像边缘。
	bg := color.RGBA{R: 0x20, G: 0x20, B: 0x20, A: 0xff}
	draw.Draw(dst, dst.Bounds(), &image.Uniform{C: bg}, image.Point{}, draw.Src)

	for i, c := range cells {
		col := i % cols
		row := i / cols
		if row >= rows {
			break
		}
		x0 := pad + col*(cw+gap)
		y0 := pad + row*(ch+gap)
		b := c.img.Bounds()
		// 居中放置（不缩放，保持像素真实——视觉验收要看到原始像素）。
		ox := x0 + (cw-b.Dx())/2
		oy := y0 + (ch-b.Dy())/2
		draw.Draw(dst, image.Rect(ox, oy, ox+b.Dx(), oy+b.Dy()), c.img, b.Min, draw.Src)
	}

	outFull := filepath.Join(root, filepath.FromSlash(outRel))
	if err := os.MkdirAll(filepath.Dir(outFull), 0o755); err != nil {
		return Sheet{}, err
	}
	f, err := os.Create(outFull)
	if err != nil {
		return Sheet{}, err
	}
	if err := (&png.Encoder{CompressionLevel: png.BestCompression}).Encode(f, dst); err != nil {
		f.Close()
		return Sheet{}, err
	}
	if err := f.Close(); err != nil {
		return Sheet{}, err
	}

	return Sheet{Path: outRel, Width: width, Height: height, Cells: len(cells), Missing: missing}, nil
}

// Stage evidence 目录约定：evidence/stage-<n>/<name>.png
func EvidencePath(stage int, name string) string {
	return fmt.Sprintf("evidence/stage-%d/%s", stage, name)
}

// CollectImages 收集目录下（或 glob 匹配）的图片相对路径，按文件名排序。
//
// 排序很重要：拼图顺序影响评审者对"帧序列"的判断，必须是确定的。
func CollectImages(root, pattern string) ([]string, error) {
	full := filepath.Join(root, filepath.FromSlash(pattern))
	matches, err := filepath.Glob(full)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, m := range matches {
		info, err := os.Stat(m)
		if err != nil || info.IsDir() {
			continue
		}
		if !supported[strings.ToLower(filepath.Ext(m))] {
			continue
		}
		rel, err := filepath.Rel(root, m)
		if err != nil {
			continue
		}
		out = append(out, filepath.ToSlash(rel))
	}
	sort.Strings(out)
	return out, nil
}

// —— 评分卡（docs/03 §6.4）——

// 异常严重度。
const (
	SeverityP0 = "P0"
	SeverityP1 = "P1"
	SeverityP2 = "P2"
)

// 判定。
const (
	VerdictPass = "pass"
	VerdictFail = "fail"
)

// Anomaly 是一条视觉异常。
type Anomaly struct {
	Region      string `json:"region"`
	Description string `json:"description"`
	Severity    string `json:"severity"`
}

// Scorecard 是视觉评审的结构化结论。
type Scorecard struct {
	SchemaVersion int            `json:"schemaVersion"`
	Stage         int            `json:"stage"`
	CheckID       string         `json:"checkId"`
	Subject       string         `json:"subject"`
	Sheet         string         `json:"sheet"`
	Dimensions    map[string]int `json:"dimensions"` // 0..3
	Scores        map[string]int `json:"scores,omitempty"`
	Anomalies     []Anomaly      `json:"anomalies,omitempty"`
	Verdict       string         `json:"verdict"`
	Reason        string         `json:"reason,omitempty"`
	EvaluatedAt   string         `json:"evaluatedAt,omitempty"`
	// SubmittedBy 记录提交者（"agent" / "human:..."）——视觉结论由谁给出必须可查。
	SubmittedBy string `json:"submittedBy,omitempty"`
}

func (s *Scorecard) SchemaVersionValue() int64 { return int64(s.SchemaVersion) }

// Compute 由维度分与异常计算权威 verdict（与审查一致：不信任自报）。
//
// 规则（docs/03 §6.4 + §4.3 的精神）：
//   - 存在 P0 异常 → fail
//   - 任一维度 ≤ 1 → fail
//   - 否则 pass
func Compute(s *Scorecard) string {
	for _, a := range s.Anomalies {
		if a.Severity == SeverityP0 {
			return VerdictFail
		}
	}
	for _, v := range s.Dimensions {
		if v <= 1 {
			return VerdictFail
		}
	}
	return VerdictPass
}

// Validate 校验评分卡；自报 verdict 与引擎判定不一致则拒绝（不落盘）。
func Validate(s *Scorecard) error {
	if s == nil {
		return errors.New("vision: 缺少评分卡")
	}
	if s.SchemaVersion != 1 {
		return fmt.Errorf("vision: 不支持的 schemaVersion %d", s.SchemaVersion)
	}
	if s.CheckID == "" {
		return errors.New("vision: 缺少 checkId")
	}
	if len(s.Dimensions) == 0 {
		return errors.New("vision: 缺少评分维度")
	}
	for name, v := range s.Dimensions {
		if v < 0 || v > 3 {
			return fmt.Errorf("vision: 维度 %s 分数 %d 超出 0..3", name, v)
		}
	}
	for i, a := range s.Anomalies {
		switch a.Severity {
		case SeverityP0, SeverityP1, SeverityP2:
		default:
			return fmt.Errorf("vision: 第 %d 条异常 severity 非法: %q", i+1, a.Severity)
		}
		if strings.TrimSpace(a.Description) == "" {
			return fmt.Errorf("vision: 第 %d 条异常缺少 description", i+1)
		}
	}
	computed := Compute(s)
	if s.Verdict == "" {
		s.Verdict = computed
	} else if s.Verdict != computed {
		return fmt.Errorf("vision: 自报 verdict=%q 与引擎判定 %q 不一致（判定由引擎计算）", s.Verdict, computed)
	}
	return nil
}

// DocID 返回评分卡落盘路径：gameflow/evidence/stage-<n>/L2/<checkId>.json
func DocID(stage int, checkID string) projectstore.DocID {
	return projectstore.DocID(fmt.Sprintf("gameflow/evidence/stage-%d/L2/%s.json", stage, checkID))
}

// LoadImage 读取一张 PNG/JPG（供证据检查与测试复用）。
func LoadImage(full string) (image.Image, error) {
	f, err := os.Open(full)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	switch strings.ToLower(filepath.Ext(full)) {
	case ".png":
		return png.Decode(f)
	case ".jpg", ".jpeg":
		return jpeg.Decode(f)
	}
	return nil, errors.New("vision: 不支持的图片格式: " + filepath.Ext(full))
}
