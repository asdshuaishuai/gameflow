package vision

import (
	"encoding/xml"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"

	"golang.org/x/image/font"
	"golang.org/x/image/math/fixed"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// SVG 到 PNG 的栅格化（docs/04 §3.6 的"证据生成"补充能力）。
//
// 为什么需要它：L2 检查要求 PNG 证据，但 agent 环境不一定有绘图库
// （matplotlib / PIL 常常缺失）。SVG 是**纯文本**，agent 可以直接写出来，
// Core 用 Go 标准库把它栅格化成 PNG——不引入任何外部依赖。
//
// 支持的是"图元足够用"的子集：
//
//	rect / circle / ellipse / line / polyline / polygon / text / g(transform 平移缩放)
//
// 样式支持：fill、stroke、stroke-width、opacity、font-size、text-anchor。
// 不支持的图元会被**跳过并报告**，而不是静默画出空图。
type SVGStats struct {
	Shapes   int
	Texts    int
	Skipped  []string
	Width    int
	Height   int
	Warnings []string
}

// RasterizeSVG 读取 SVG 文件并写出 PNG。
func RasterizeSVG(root, svgRel, pngRel string) (SVGStats, error) {
	full := filepath.Join(root, filepath.FromSlash(svgRel))
	b, err := os.ReadFile(full)
	if err != nil {
		return SVGStats{}, err
	}
	img, stats, err := RenderSVG(b)
	if err != nil {
		return stats, err
	}

	outFull := filepath.Join(root, filepath.FromSlash(pngRel))
	if err := os.MkdirAll(filepath.Dir(outFull), 0o755); err != nil {
		return stats, err
	}
	f, err := os.Create(outFull)
	if err != nil {
		return stats, err
	}
	if err := encodePNG(f, img); err != nil {
		f.Close()
		return stats, err
	}
	return stats, f.Close()
}

// RenderSVG 把 SVG 字节渲染成 image.Image。
func RenderSVG(data []byte) (image.Image, SVGStats, error) {
	var stats SVGStats
	var doc svgRoot
	if err := xml.Unmarshal(data, &doc); err != nil {
		return nil, stats, fmt.Errorf("vision: SVG 解析失败: %w", err)
	}
	w, h := parseLength(doc.Width), parseLength(doc.Height)
	if w <= 0 || h <= 0 {
		// 缺 width/height 时尝试 viewBox
		if vb := strings.Fields(doc.ViewBox); len(vb) == 4 {
			vw, _ := strconv.ParseFloat(vb[2], 64)
			vh, _ := strconv.ParseFloat(vb[3], 64)
			w, h = int(math.Ceil(vw)), int(math.Ceil(vh))
		}
	}
	if w <= 0 || h <= 0 {
		w, h = 800, 600
		stats.Warnings = append(stats.Warnings, "SVG 未声明尺寸，按 800x600 渲染")
	}
	// 上限保护：避免渲染出巨大的图（OOM）
	const maxDim = 4096
	if w > maxDim || h > maxDim {
		return nil, stats, fmt.Errorf("vision: SVG 尺寸过大 %dx%d（上限 %d）", w, h, maxDim)
	}
	stats.Width, stats.Height = w, h

	img := image.NewRGBA(image.Rect(0, 0, w, h))
	// 默认白底：视觉评审需要能看清图元；
	// 若 SVG 自带背景 rect 会覆盖它。
	draw.Draw(img, img.Bounds(), &image.Uniform{C: color.RGBA{255, 255, 255, 255}},
		image.Point{}, draw.Src)

	r := &renderer{img: img}
	r.walk(doc.Children, transform{})
	stats.Shapes = r.shapes
	stats.Texts = r.texts
	stats.Skipped = r.skipped
	if r.textErr != nil {
		return nil, stats, r.textErr
	}
	return img, stats, nil
}

// —— 极简 SVG DOM ——

type svgRoot struct {
	XMLName  xml.Name     `xml:"svg"`
	Width    string       `xml:"width,attr"`
	Height   string       `xml:"height,attr"`
	ViewBox  string       `xml:"viewBox,attr"`
	Children []svgElement `xml:",any"`
}

// svgElement 用一个宽结构承载所有支持的图元（避免多类型 interface 解组麻烦）。
type svgElement struct {
	XMLName xml.Name

	// 几何
	X         string `xml:"x,attr"`
	Y         string `xml:"y,attr"`
	X1        string `xml:"x1,attr"`
	Y1        string `xml:"y1,attr"`
	X2        string `xml:"x2,attr"`
	Y2        string `xml:"y2,attr"`
	Width     string `xml:"width,attr"`
	Height    string `xml:"height,attr"`
	CX        string `xml:"cx,attr"`
	CY        string `xml:"cy,attr"`
	R         string `xml:"r,attr"`
	RX        string `xml:"rx,attr"`
	RY        string `xml:"ry,attr"`
	Points    string `xml:"points,attr"`
	D         string `xml:"d,attr"`
	Transform string `xml:"transform,attr"`

	// 样式
	Fill        string `xml:"fill,attr"`
	Stroke      string `xml:"stroke,attr"`
	StrokeWidth string `xml:"stroke-width,attr"`
	Opacity     string `xml:"opacity,attr"`
	FillOpacity string `xml:"fill-opacity,attr"`
	FontSize    string `xml:"font-size,attr"`
	TextAnchor  string `xml:"text-anchor,attr"`
	FontFamily  string `xml:"font-family,attr"`

	// text / g 内容
	Text     string       `xml:",chardata"`
	Children []svgElement `xml:",any"`
}

type transform struct {
	dx, dy float64
	scale  float64
}

func (t transform) apply(x, y float64) (float64, float64) {
	s := t.scale
	if s == 0 {
		s = 1
	}
	return t.dx + x*s, t.dy + y*s
}

type renderer struct {
	img     *image.RGBA
	shapes  int
	texts   int
	skipped []string
	textErr error
}

// walk 渲染一组元素，继承父级 transform。
func (r *renderer) walk(els []svgElement, tf transform) {
	for _, el := range els {
		name := strings.ToLower(el.XMLName.Local)
		switch name {
		case "":
			// 文本节点，忽略
		case "g":
			r.walk(el.Children, combineTransform(tf, el.Transform))
		case "rect":
			r.rect(el, tf)
		case "circle":
			r.circle(el, tf)
		case "ellipse":
			r.ellipse(el, tf)
		case "line":
			r.line(el, tf)
		case "polyline", "polygon":
			r.polyline(el, tf, name == "polygon")
		case "text":
			if terr := r.text(el, tf); terr != nil {
				r.textErr = terr
			}
		case "svg":
			r.walk(el.Children, tf)
		default:
			// 不静默忽略：记录被跳过的图元，让调用方知道图不完整
			r.skipped = append(r.skipped, name)
		}
	}
}

func combineTransform(tf transform, s string) transform {
	if s == "" {
		return tf
	}
	out := tf
	if out.scale == 0 {
		out.scale = 1
	}
	// 支持 translate(x,y) 与 scale(s) 两种最常见形式（多个按出现顺序叠加）
	for _, part := range strings.Split(s, ")") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		open := strings.Index(part, "(")
		if open < 0 {
			continue
		}
		kind := strings.TrimSpace(part[:open])
		args := strings.FieldsFunc(part[open+1:], func(c rune) bool { return c == ',' || c == ' ' })
		switch kind {
		case "translate":
			if len(args) >= 1 {
				if v, err := strconv.ParseFloat(args[0], 64); err == nil {
					out.dx += v * out.scale
				}
			}
			if len(args) >= 2 {
				if v, err := strconv.ParseFloat(args[1], 64); err == nil {
					out.dy += v * out.scale
				}
			}
		case "scale":
			if len(args) >= 1 {
				if v, err := strconv.ParseFloat(args[0], 64); err == nil {
					out.scale *= v
				}
			}
		}
	}
	return out
}

// —— 图元 ——

func (r *renderer) rect(el svgElement, tf transform) {
	x, y := tf.apply(num(el.X), num(el.Y))
	w := num(el.Width) * scaleOf(tf)
	h := num(el.Height) * scaleOf(tf)
	if w <= 0 || h <= 0 {
		return
	}
	r.fillRect(x, y, x+w, y+h, parseColor(el.Fill, color.RGBA{0, 0, 0, 255}), opacityOf(el))
	r.shapes++
}

func (r *renderer) circle(el svgElement, tf transform) {
	cx, cy := tf.apply(num(el.CX), num(el.CY))
	rad := num(el.R) * scaleOf(tf)
	if rad <= 0 {
		return
	}
	r.fillCircle(cx, cy, rad, parseColor(el.Fill, color.RGBA{0, 0, 0, 255}), opacityOf(el))
	r.shapes++
}

func (r *renderer) ellipse(el svgElement, tf transform) {
	cx, cy := tf.apply(num(el.CX), num(el.CY))
	rx := num(el.RX) * scaleOf(tf)
	ry := num(el.RY) * scaleOf(tf)
	if rx <= 0 || ry <= 0 {
		return
	}
	r.fillEllipse(cx, cy, rx, ry, parseColor(el.Fill, color.RGBA{0, 0, 0, 255}), opacityOf(el))
	r.shapes++
}

func (r *renderer) line(el svgElement, tf transform) {
	x1, y1 := tf.apply(num(el.X1), num(el.Y1))
	x2, y2 := tf.apply(num(el.X2), num(el.Y2))
	stroke := parseColor(el.Stroke, color.RGBA{0, 0, 0, 255})
	w := num(el.StrokeWidth)
	if w <= 0 {
		w = 1
	}
	r.drawLine(x1, y1, x2, y2, stroke, w*scaleOf(tf), opacityOf(el))
	r.shapes++
}

func (r *renderer) polyline(el svgElement, tf transform, closed bool) {
	fields := strings.FieldsFunc(el.Points, func(c rune) bool { return c == ',' || c == ' ' || c == '\n' || c == '\t' })
	if len(fields) < 4 {
		return
	}
	stroke := parseColor(el.Stroke, color.RGBA{0, 0, 0, 255})
	w := num(el.StrokeWidth)
	if w <= 0 {
		w = 1
	}
	var pts [][2]float64
	for i := 0; i+1 < len(fields); i += 2 {
		px, _ := strconv.ParseFloat(fields[i], 64)
		py, _ := strconv.ParseFloat(fields[i+1], 64)
		x, y := tf.apply(px, py)
		pts = append(pts, [2]float64{x, y})
	}
	for i := 1; i < len(pts); i++ {
		r.drawLine(pts[i-1][0], pts[i-1][1], pts[i][0], pts[i][1], stroke, w*scaleOf(tf), opacityOf(el))
	}
	if closed && len(pts) > 2 {
		r.drawLine(pts[len(pts)-1][0], pts[len(pts)-1][1], pts[0][0], pts[0][1], stroke, w*scaleOf(tf), opacityOf(el))
	}
	r.shapes++
}

// text 用真实字体渲染字形。
//
// 早期实现画的是"实心色块占位"——真实视觉评审直接判 text_legibility=0 并 fail
// （"所有文字均为纯色实心矩形占位块，不含任何字形"）。那个判定是对的：
// 看不懂文字的图不能当视觉验收证据。现在用系统 CJK 字体真渲染；
// 若找不到字体，返回错误让调用方知道"渲染不出文字"，而不是画色块冒充。
func (r *renderer) text(el svgElement, tf transform) error {
	x, y := tf.apply(num(el.X), num(el.Y))
	size := num(el.FontSize)
	if size <= 0 {
		size = 14
	}
	size *= scaleOf(tf)

	label := strings.TrimSpace(el.Text)
	if label == "" {
		for _, c := range el.Children {
			label += strings.TrimSpace(c.Text)
		}
	}
	if label == "" {
		return nil
	}

	f, err := face(size)
	if err != nil {
		return err
	}
	defer f.Close()

	width := measureText(f, label)
	anchor := el.TextAnchor
	startX := x
	switch anchor {
	case "middle":
		startX = x - width/2
	case "end":
		startX = x - width
	}

	c := parseColor(el.Fill, color.RGBA{20, 20, 20, 255})
	if c.A == 0 { // fill="none" 的文本用默认深色
		c = color.RGBA{20, 20, 20, 255}
	}
	op := opacityOf(el)

	// draw.Text 需要 image.Image 可写；用 draw.DrawMask 走 font.Drawer 的 mask 流程。
	d := &font.Drawer{
		Dst:  r.img,
		Src:  &image.Uniform{C: color.RGBA{c.R, c.G, c.B, uint8(float64(c.A) * op)}},
		Face: f,
	}
	// 基线：SVG 的 y 就是基线位置
	d.Dot = fixed.P(int(math.Round(startX)), int(math.Round(y)))
	d.DrawString(label)

	r.texts++
	return nil
}

// —— 绘制原语 ——

func (r *renderer) fillRect(x0, y0, x1, y1 float64, c color.RGBA, op float64) {
	c.A = uint8(float64(c.A) * op)
	for y := int(math.Floor(y0)); y < int(math.Ceil(y1)); y++ {
		for x := int(math.Floor(x0)); x < int(math.Ceil(x1)); x++ {
			r.blend(x, y, c)
		}
	}
}

func (r *renderer) fillCircle(cx, cy, rad float64, c color.RGBA, op float64) {
	c.A = uint8(float64(c.A) * op)
	for y := int(cy - rad); y <= int(cy+rad); y++ {
		for x := int(cx - rad); x <= int(cx+rad); x++ {
			dx, dy := float64(x)-cx, float64(y)-cy
			if dx*dx+dy*dy <= rad*rad {
				r.blend(x, y, c)
			}
		}
	}
}

func (r *renderer) fillEllipse(cx, cy, rx, ry float64, c color.RGBA, op float64) {
	c.A = uint8(float64(c.A) * op)
	for y := int(cy - ry); y <= int(cy+ry); y++ {
		for x := int(cx - rx); x <= int(cx+rx); x++ {
			dx := (float64(x) - cx) / rx
			dy := (float64(y) - cy) / ry
			if dx*dx+dy*dy <= 1 {
				r.blend(x, y, c)
			}
		}
	}
}

// drawLine 用 Bresenham 画线，并按宽度加粗成方块。
func (r *renderer) drawLine(x1, y1, x2, y2 float64, c color.RGBA, width, op float64) {
	c.A = uint8(float64(c.A) * op)
	if width < 1 {
		width = 1
	}
	half := width / 2
	steps := int(math.Max(math.Abs(x2-x1), math.Abs(y2-y1)))
	if steps == 0 {
		steps = 1
	}
	for i := 0; i <= steps; i++ {
		t := float64(i) / float64(steps)
		x := x1 + (x2-x1)*t
		y := y1 + (y2-y1)*t
		for dy := -half; dy <= half; dy += 0.5 {
			for dx := -half; dx <= half; dx += 0.5 {
				r.blend(int(x+dx), int(y+dy), c)
			}
		}
	}
}

func (r *renderer) blend(x, y int, c color.RGBA) {
	if !(image.Point{X: x, Y: y}).In(r.img.Bounds()) {
		return
	}
	if c.A == 255 {
		r.img.SetRGBA(x, y, c)
		return
	}
	old := r.img.RGBAAt(x, y)
	a := float64(c.A) / 255
	r.img.SetRGBA(x, y, color.RGBA{
		R: uint8(float64(c.R)*a + float64(old.R)*(1-a)),
		G: uint8(float64(c.G)*a + float64(old.G)*(1-a)),
		B: uint8(float64(c.B)*a + float64(old.B)*(1-a)),
		A: 255,
	})
}

// —— 小工具 ——

func num(s string) float64 {
	s = strings.TrimSpace(s)
	s = strings.TrimSuffix(s, "px")
	v, _ := strconv.ParseFloat(s, 64)
	return v
}

func parseLength(s string) int {
	v := num(s)
	if v <= 0 {
		return 0
	}
	return int(math.Ceil(v))
}

func scaleOf(tf transform) float64 {
	if tf.scale == 0 {
		return 1
	}
	return tf.scale
}

func opacityOf(el svgElement) float64 {
	op := 1.0
	if v := strings.TrimSpace(el.Opacity); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			op = f
		}
	}
	if v := strings.TrimSpace(el.FillOpacity); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			op *= f
		}
	}
	if op < 0 {
		op = 0
	}
	if op > 1 {
		op = 1
	}
	return op
}

// parseColor 解析常见颜色：none / 具名 / #rgb / #rrggbb。
func parseColor(s string, def color.RGBA) color.RGBA {
	s = strings.TrimSpace(strings.ToLower(s))
	switch s {
	case "", "black":
		return color.RGBA{0, 0, 0, 255}
	case "none", "transparent":
		return color.RGBA{0, 0, 0, 0}
	case "white":
		return color.RGBA{255, 255, 255, 255}
	case "red":
		return color.RGBA{220, 60, 60, 255}
	case "green":
		return color.RGBA{60, 160, 80, 255}
	case "blue":
		return color.RGBA{60, 100, 220, 255}
	case "gray", "grey":
		return color.RGBA{140, 140, 140, 255}
	}
	if strings.HasPrefix(s, "#") {
		h := strings.TrimPrefix(s, "#")
		if len(h) == 3 {
			r := hexByte(h[0:1] + h[0:1])
			g := hexByte(h[1:2] + h[1:2])
			b := hexByte(h[2:3] + h[2:3])
			return color.RGBA{r, g, b, 255}
		}
		if len(h) == 6 {
			return color.RGBA{hexByte(h[0:2]), hexByte(h[2:4]), hexByte(h[4:6]), 255}
		}
	}
	return def
}

func hexByte(s string) uint8 {
	v, err := strconv.ParseUint(s, 16, 8)
	if err != nil {
		return 0
	}
	return uint8(v)
}

// encodePNG 是统一的 PNG 编码入口（压缩级别固定，保证确定性）。
func encodePNG(w interface{ Write([]byte) (int, error) }, img image.Image) error {
	return (&png.Encoder{CompressionLevel: png.BestCompression}).Encode(w, img)
}
