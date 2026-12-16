// Package director 实现导演台的数据模型与预演采样（docs/04 §2）。
//
// 核心修正（来自旧原型的实证缺陷）：
//   - **时长统一用 start/end（秒）**，不再有 duration 字段的二义性。
//     旧原型时间线项用 item.get("duration")，而客户端写的是 start/end，
//     导致预演时长恒为 1 秒。
//   - **fps 是时间线级**，片段的动画 fps 在 props.anim 里（不混用）。
//   - **同一轨道内片段不可重叠**，这是硬约束而不是提示。
package director

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// SchemaVersion 是时间线契约版本。
const SchemaVersion = 1

// TrackKind 是轨道类型。
type TrackKind string

const (
	KindCamera TrackKind = "camera"
	KindActor  TrackKind = "actor"
	KindAudio  TrackKind = "audio"
)

// Valid 判断轨道类型是否合法。
func (k TrackKind) Valid() bool {
	switch k {
	case KindCamera, KindActor, KindAudio:
		return true
	}
	return false
}

// Clip 是时间线上的一个片段。时间单位统一为**秒**。
type Clip struct {
	ID     string         `json:"id"`
	Start  float64        `json:"start"`
	End    float64        `json:"end"`
	ShotID string         `json:"shotId,omitempty"`
	Ref    string         `json:"ref,omitempty"`
	Props  map[string]any `json:"props,omitempty"`
}

// Duration 是片段时长（秒）。始终由 end-start 计算，**没有独立字段**。
func (c Clip) Duration() float64 { return c.End - c.Start }

// Track 是一条轨道。
type Track struct {
	ID    string    `json:"id"`
	Kind  TrackKind `json:"kind"`
	Clips []Clip    `json:"clips"`
}

// Timeline 是一条时间线。
type Timeline struct {
	SchemaVersionValue int64   `json:"schemaVersion"`
	RevisionValue      int64   `json:"revision"`
	ID                 string  `json:"id"`
	Title              string  `json:"title"`
	FPS                float64 `json:"fps"`
	Duration           float64 `json:"duration"`
	Resolution         struct {
		W int `json:"w"`
		H int `json:"h"`
	} `json:"resolution"`
	Tracks []Track `json:"tracks"`
}

func (t *Timeline) SchemaVersion() int64 { return t.SchemaVersionValue }
func (t *Timeline) Revision() int64      { return t.RevisionValue }
func (t *Timeline) SetRevision(v int64)  { t.RevisionValue = v }

// Validate 校验时间线：时间合法、不重叠、类型合法、fps 合理。
func Validate(tl *Timeline) error {
	var problems []string
	if tl.SchemaVersionValue != SchemaVersion {
		problems = append(problems, fmt.Sprintf("不支持的 schemaVersion %d", tl.SchemaVersionValue))
	}
	if strings.TrimSpace(tl.ID) == "" {
		problems = append(problems, "缺少时间线 id")
	}
	if tl.FPS <= 0 {
		problems = append(problems, "fps 必须 > 0")
	}
	if tl.Duration <= 0 {
		problems = append(problems, "duration 必须 > 0")
	}

	seenTrack := map[string]bool{}
	seenClip := map[string]bool{}
	for ti, tr := range tl.Tracks {
		if !tr.Kind.Valid() {
			problems = append(problems, fmt.Sprintf("轨道 %s 的类型非法: %q", tr.ID, tr.Kind))
		}
		if tr.ID == "" {
			problems = append(problems, fmt.Sprintf("第 %d 条轨道缺少 id", ti+1))
		}
		if seenTrack[tr.ID] {
			problems = append(problems, "轨道 id 重复: "+tr.ID)
		}
		seenTrack[tr.ID] = true

		// 片段合法性
		for ci, c := range tr.Clips {
			label := fmt.Sprintf("轨道 %s 第 %d 个片段", tr.ID, ci+1)
			if c.ID == "" {
				problems = append(problems, label+"缺少 id")
			}
			if seenClip[c.ID] {
				problems = append(problems, "片段 id 重复: "+c.ID)
			}
			seenClip[c.ID] = true
			if c.Start < 0 {
				problems = append(problems, label+"start 不能为负")
			}
			// 关键：用 start/end 判定，绝不接受"只有 duration"
			if c.End <= c.Start {
				problems = append(problems, fmt.Sprintf("%s 的 end(%.3f) 必须大于 start(%.3f)", label, c.End, c.Start))
			}
			if tr.Kind == KindActor && c.ShotID == "" {
				problems = append(problems, label+"（actor）缺少 shotId")
			}
			if tr.Kind == KindAudio && c.Ref == "" {
				problems = append(problems, label+"（audio）缺少 ref")
			}
		}

		// 同轨不重叠
		clips := append([]Clip(nil), tr.Clips...)
		sort.Slice(clips, func(i, j int) bool { return clips[i].Start < clips[j].Start })
		for i := 1; i < len(clips); i++ {
			if clips[i].Start < clips[i-1].End-1e-9 {
				problems = append(problems, fmt.Sprintf(
					"轨道 %s 的片段重叠: %s[%.2f,%.2f] 与 %s[%.2f,%.2f]",
					tr.ID, clips[i-1].ID, clips[i-1].Start, clips[i-1].End,
					clips[i].ID, clips[i].Start, clips[i].End))
			}
		}
	}

	if len(problems) > 0 {
		return errors.New("时间线校验失败：" + strings.Join(problems, "；"))
	}
	return nil
}

// ClipAt 返回该轨道在时刻 t（秒）上生效的片段；没有则 nil。
func (tr *Track) ClipAt(t float64) *Clip {
	for i := range tr.Clips {
		c := &tr.Clips[i]
		if t >= c.Start && t < c.End {
			return c
		}
	}
	return nil
}

// FrameIndex 计算角色片段在时刻 t 的动画帧索引（docs/04 §2.3）。
//
// 规则：frameIdx = floor((t - clip.start) × animFPS) % frames；循环取模，
// 非循环停最后一帧。animFPS 来自 props 里的 `fps`，**不是时间线 fps**。
func FrameIndex(c *Clip, t float64, animFPS float64, frames int, loop bool) int {
	if frames <= 0 {
		return 0
	}
	if animFPS <= 0 {
		animFPS = 12
	}
	rel := t - c.Start
	if rel < 0 {
		rel = 0
	}
	idx := int(math.Floor(rel * animFPS))
	if loop {
		return ((idx % frames) + frames) % frames
	}
	if idx >= frames {
		return frames - 1
	}
	return idx
}

// Snapshot 是某时刻的预演状态。
type Snapshot struct {
	T         float64      `json:"t"`
	Camera    *CameraState `json:"camera,omitempty"`
	Actors    []ActorState `json:"actors,omitempty"`
	AudioCues []AudioCue   `json:"audioCues,omitempty"`
}

type CameraState struct {
	TrackID string         `json:"trackId"`
	ClipID  string         `json:"clipId"`
	X       float64        `json:"x"`
	Y       float64        `json:"y"`
	Zoom    float64        `json:"zoom"`
	Ease    string         `json:"ease,omitempty"`
	Props   map[string]any `json:"props,omitempty"`
}

type ActorState struct {
	TrackID  string         `json:"trackId"`
	ClipID   string         `json:"clipId"`
	ShotID   string         `json:"shotId,omitempty"`
	X        float64        `json:"x"`
	Y        float64        `json:"y"`
	ZIndex   int            `json:"zIndex"`
	FlipH    bool           `json:"flipH"`
	Anim     string         `json:"anim,omitempty"`
	FrameIdx int            `json:"frameIdx"`
	Props    map[string]any `json:"props,omitempty"`
}

type AudioCue struct {
	TrackID string `json:"trackId"`
	ClipID  string `json:"clipId"`
	Ref     string `json:"ref"`
}

// Sample 采样时刻 t 的预演状态（纯函数，可直接用于逐帧预演或导出）。
//
// 确定性：同样的时间线 + 同样的 t，结果完全一致（不读时钟）。
func Sample(root string, tl *Timeline, animFrames map[string]int, t float64) Snapshot {
	snap := Snapshot{T: t}
	if t < 0 {
		t = 0
	}

	for i := range tl.Tracks {
		tr := &tl.Tracks[i]
		clip := tr.ClipAt(t)
		if clip == nil {
			continue
		}
		switch tr.Kind {
		case KindCamera:
			snap.Camera = &CameraState{
				TrackID: tr.ID, ClipID: clip.ID,
				X: num(clip.Props, "x"), Y: num(clip.Props, "y"),
				Zoom: orDefault(num(clip.Props, "zoom"), 1),
				Ease: str(clip.Props, "ease"), Props: clip.Props,
			}
		case KindActor:
			anim := str(clip.Props, "anim")
			animFPS := num(clip.Props, "fps")
			loop := boolOr(clip.Props, "loop", true)
			frames := animFrames[anim]
			snap.Actors = append(snap.Actors, ActorState{
				TrackID: tr.ID, ClipID: clip.ID, ShotID: clip.ShotID,
				X: num(clip.Props, "x"), Y: num(clip.Props, "y"),
				ZIndex: int(num(clip.Props, "zIndex")),
				FlipH:  boolOr(clip.Props, "flipH", false),
				Anim:   anim, FrameIdx: FrameIndex(clip, t, animFPS, frames, loop),
				Props: clip.Props,
			})
		case KindAudio:
			snap.AudioCues = append(snap.AudioCues, AudioCue{
				TrackID: tr.ID, ClipID: clip.ID, Ref: clip.Ref,
			})
		}
	}

	// 图层顺序由 zIndex 决定（渲染时按此顺序绘制）
	sort.SliceStable(snap.Actors, func(i, j int) bool {
		return snap.Actors[i].ZIndex < snap.Actors[j].ZIndex
	})
	return snap
}

// —— 拖拽与吸附（纯函数，便于单测）——

// SnapResult 是一次吸附的结果。
type SnapResult struct {
	Start float64
	End   float64
	// SnappedTo 是吸附到的目标时刻（-1 表示没吸附）。
	SnappedTo float64
}

// SnapClip 把片段起点吸附到候选时刻（其他片段边缘/播放头/0）。
//
// thresholdSec 是吸附阈值（像素阈值 / 每秒像素数由 UI 换算后传入）。
func SnapClip(start, end float64, candidates []float64, thresholdSec float64) SnapResult {
	res := SnapResult{Start: start, End: end, SnappedTo: -1}
	if thresholdSec <= 0 || len(candidates) == 0 {
		return res
	}
	dur := end - start // 吸附必须保持时长不变

	// 起点吸附
	best := math.MaxFloat64
	var bestVal float64
	for _, c := range candidates {
		if d := math.Abs(start - c); d < best && d <= thresholdSec {
			best, bestVal = d, c
		}
	}
	if best != math.MaxFloat64 {
		return SnapResult{Start: bestVal, End: bestVal + dur, SnappedTo: bestVal}
	}

	// 终点吸附（把 end 贴到候选点，start 相应前移，时长仍不变）
	best = math.MaxFloat64
	for _, c := range candidates {
		if d := math.Abs(end - c); d < best && d <= thresholdSec {
			best, bestVal = d, c
		}
	}
	if best != math.MaxFloat64 {
		newStart := bestVal - dur
		if newStart < 0 {
			newStart = 0
		}
		return SnapResult{Start: newStart, End: newStart + dur, SnappedTo: bestVal}
	}
	return res
}

// MoveClip 移动片段：**只改 start，保持时长**（docs/04 §2.4 的拖拽语义）。
func MoveClip(c Clip, newStart float64, minStart float64) Clip {
	dur := c.Duration()
	if newStart < minStart {
		newStart = minStart
	}
	c.Start = newStart
	c.End = newStart + dur
	return c
}

// TrimClip 修整边缘：left 改 start，right 改 end；保证 end > start。
func TrimClip(c Clip, edge string, newValue float64, minDuration float64) Clip {
	if minDuration <= 0 {
		minDuration = 1.0 / 12
	}
	switch edge {
	case "left":
		maxStart := c.End - minDuration
		if newValue > maxStart {
			newValue = maxStart
		}
		if newValue < 0 {
			newValue = 0
		}
		c.Start = newValue
	case "right":
		minEnd := c.Start + minDuration
		if newValue < minEnd {
			newValue = minEnd
		}
		c.End = newValue
	}
	return c
}

// Overlaps 判断候选区间是否与该轨道已有片段重叠（排除自身）。
func Overlaps(tr *Track, start, end float64, excludeID string) bool {
	for _, c := range tr.Clips {
		if c.ID == excludeID {
			continue
		}
		if start < c.End-1e-9 && c.Start < end-1e-9 {
			return true
		}
	}
	return false
}

// —— 磁盘路径 ——

// DocID 返回时间线路径：director/timelines/<id>.json
func DocID(id string) string { return "director/timelines/" + id + ".json" }

// —— 小工具 ——

func num(m map[string]any, key string) float64 {
	if m == nil {
		return 0
	}
	switch v := m[key].(type) {
	case float64:
		return v
	case int:
		return float64(v)
	case json.Number:
		f, _ := v.Float64()
		return f
	}
	return 0
}

func str(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	if s, ok := m[key].(string); ok {
		return s
	}
	return ""
}

func boolOr(m map[string]any, key string, def bool) bool {
	if m == nil {
		return def
	}
	if b, ok := m[key].(bool); ok {
		return b
	}
	return def
}

func orDefault(v, def float64) float64 {
	if v == 0 {
		return def
	}
	return v
}
