package director_test

import (
	"strings"
	"testing"

	"gameflow/internal/director"
)

func tl(tracks ...director.Track) *director.Timeline {
	t := &director.Timeline{
		SchemaVersionValue: 1, ID: "tl_intro", Title: "开场", FPS: 12, Duration: 18.5,
		Tracks: tracks,
	}
	t.Resolution.W, t.Resolution.H = 1920, 1080
	return t
}

func TestValidateOK(t *testing.T) {
	timeline := tl(
		director.Track{ID: "tr_cam", Kind: director.KindCamera, Clips: []director.Clip{
			{ID: "c1", Start: 0, End: 4.5},
		}},
		director.Track{ID: "tr_char", Kind: director.KindActor, Clips: []director.Clip{
			{ID: "c2", Start: 0.5, End: 5.0, ShotID: "shot_enter",
				Props: map[string]any{"anim": "walk", "fps": 12.0}},
		}},
	)
	if err := director.Validate(timeline); err != nil {
		t.Fatalf("应通过: %v", err)
	}
}

// TestValidateRejectsDurationOnlyModel 守护"时长统一 start/end"这条修正：
// 只有 start、没有 end（或 end<=start）必须被拒绝。
func TestValidateRejectsDurationOnlyModel(t *testing.T) {
	timeline := tl(director.Track{ID: "tr", Kind: director.KindCamera, Clips: []director.Clip{
		{ID: "c1", Start: 2, End: 2}, // 等价于"只有 start"
	}})
	err := director.Validate(timeline)
	if err == nil || !strings.Contains(err.Error(), "end") {
		t.Fatalf("end<=start 应被拒绝（旧原型 duration/start-end 二义性的教训）: %v", err)
	}
}

func TestValidateRejectsOverlapInSameTrack(t *testing.T) {
	timeline := tl(director.Track{ID: "tr", Kind: director.KindCamera, Clips: []director.Clip{
		{ID: "c1", Start: 0, End: 4},
		{ID: "c2", Start: 3, End: 6},
	}})
	err := director.Validate(timeline)
	if err == nil || !strings.Contains(err.Error(), "重叠") {
		t.Fatalf("同轨重叠应被拒绝: %v", err)
	}
}

func TestValidateAllowsAdjacentClips(t *testing.T) {
	// 首尾相接不算重叠
	timeline := tl(director.Track{ID: "tr", Kind: director.KindCamera, Clips: []director.Clip{
		{ID: "c1", Start: 0, End: 4},
		{ID: "c2", Start: 4, End: 6},
	}})
	if err := director.Validate(timeline); err != nil {
		t.Fatalf("首尾相接应允许: %v", err)
	}
}

func TestValidateRejectsBadKinds(t *testing.T) {
	cases := map[string]*director.Timeline{
		"非法轨道类型": tl(director.Track{ID: "tr", Kind: "bogus"}),
		"actor 缺 shotId": tl(director.Track{ID: "tr", Kind: director.KindActor,
			Clips: []director.Clip{{ID: "c1", Start: 0, End: 1}}}),
		"audio 缺 ref": tl(director.Track{ID: "tr", Kind: director.KindAudio,
			Clips: []director.Clip{{ID: "c1", Start: 0, End: 1}}}),
	}
	for name, timeline := range cases {
		if err := director.Validate(timeline); err == nil {
			t.Errorf("%s 应被拒绝", name)
		}
	}
}

func TestValidateFPSAndDuration(t *testing.T) {
	bad := tl()
	bad.FPS = 0
	if err := director.Validate(bad); err == nil {
		t.Error("fps=0 应被拒绝")
	}
	bad2 := tl()
	bad2.Duration = 0
	if err := director.Validate(bad2); err == nil {
		t.Error("duration=0 应被拒绝")
	}
}

func TestClipAt(t *testing.T) {
	tr := director.Track{ID: "tr", Kind: director.KindCamera, Clips: []director.Clip{
		{ID: "c1", Start: 0, End: 4},
		{ID: "c2", Start: 4, End: 6},
	}}
	if c := tr.ClipAt(2); c == nil || c.ID != "c1" {
		t.Fatalf("t=2 应命中 c1: %+v", c)
	}
	if c := tr.ClipAt(4); c == nil || c.ID != "c2" {
		t.Fatalf("t=4 应命中 c2（左闭右开）: %+v", c)
	}
	if c := tr.ClipAt(6); c != nil {
		t.Fatalf("t=6 边界应无片段: %+v", c)
	}
}

func TestFrameIndex(t *testing.T) {
	c := &director.Clip{ID: "c", Start: 1.0, End: 4.0, Props: map[string]any{"fps": 12.0}}
	// 相对时间 0 → 第 0 帧
	if got := director.FrameIndex(c, 1.0, 12, 6, true); got != 0 {
		t.Errorf("帧索引 = %d, want 0", got)
	}
	// 相对 0.5s，12fps → 第 6 帧，6 帧循环 → 0
	if got := director.FrameIndex(c, 1.5, 12, 6, true); got != 0 {
		t.Errorf("循环取模 = %d, want 0", got)
	}
	// 相对 0.25s → floor(3) = 3
	if got := director.FrameIndex(c, 1.25, 12, 6, true); got != 3 {
		t.Errorf("帧索引 = %d, want 3", got)
	}
	// 非循环：超长停末帧
	if got := director.FrameIndex(c, 99, 12, 6, false); got != 5 {
		t.Errorf("非循环应停末帧 = %d, want 5", got)
	}
	// 缺 fps 时回退 12
	if got := director.FrameIndex(c, 1.25, 0, 6, true); got != 3 {
		t.Errorf("缺 fps 应回退 12fps: %d", got)
	}
}

func TestSample(t *testing.T) {
	timeline := tl(
		director.Track{ID: "tr_cam", Kind: director.KindCamera, Clips: []director.Clip{
			{ID: "c1", Start: 0, End: 4.5, Props: map[string]any{"x": 10.0, "y": 20.0, "zoom": 1.5}},
		}},
		director.Track{ID: "tr_a", Kind: director.KindActor, Clips: []director.Clip{
			{ID: "c2", Start: 0.5, End: 5.0, ShotID: "shot_a",
				Props: map[string]any{"x": 320.0, "y": 480.0, "zIndex": 10.0, "flipH": true, "anim": "walk", "fps": 12.0}},
		}},
		director.Track{ID: "tr_a2", Kind: director.KindActor, Clips: []director.Clip{
			{ID: "c3", Start: 0.5, End: 5.0, ShotID: "shot_b",
				Props: map[string]any{"x": 100.0, "y": 400.0, "zIndex": 5.0, "anim": "idle", "fps": 12.0}},
		}},
		director.Track{ID: "tr_sfx", Kind: director.KindAudio, Clips: []director.Clip{
			{ID: "c4", Start: 2, End: 3, Ref: "assets/door.ogg"},
		}},
	)
	animFrames := map[string]int{"walk": 6, "idle": 4}

	// t=1：相机生效、两个角色生效、无音频
	snap := director.Sample("", timeline, animFrames, 1.0)
	if snap.Camera == nil || snap.Camera.Zoom != 1.5 {
		t.Fatalf("相机状态错误: %+v", snap.Camera)
	}
	if len(snap.Actors) != 2 {
		t.Fatalf("角色数 = %d, want 2", len(snap.Actors))
	}
	// zIndex 排序：5 在前，10 在后
	if snap.Actors[0].ZIndex != 5 || snap.Actors[1].ZIndex != 10 {
		t.Errorf("图层应按 zIndex 排序: %+v", snap.Actors)
	}
	if !snap.Actors[1].FlipH {
		t.Error("flipH 未生效")
	}
	if len(snap.AudioCues) != 0 {
		t.Errorf("t=1 不应有音频: %+v", snap.AudioCues)
	}

	// t=2.5：音频生效
	snap2 := director.Sample("", timeline, animFrames, 2.5)
	if len(snap2.AudioCues) != 1 || snap2.AudioCues[0].Ref != "assets/door.ogg" {
		t.Fatalf("音频未生效: %+v", snap2.AudioCues)
	}

	// 确定性：同样输入同样输出
	a := director.Sample("", timeline, animFrames, 3.0)
	b := director.Sample("", timeline, animFrames, 3.0)
	if a.Camera.X != b.Camera.X || len(a.Actors) != len(b.Actors) {
		t.Error("采样应确定性")
	}
}

func TestMoveKeepsDuration(t *testing.T) {
	c := director.Clip{ID: "c", Start: 2, End: 5}
	if d := c.Duration(); d != 3 {
		t.Fatalf("时长 = %v", d)
	}
	moved := director.MoveClip(c, 10, 0)
	if moved.Start != 10 || moved.End != 13 {
		t.Fatalf("移动应保持时长: %+v", moved)
	}
	// 不允许负起点
	clamped := director.MoveClip(c, -5, 0)
	if clamped.Start != 0 {
		t.Errorf("应被夹到 0: %+v", clamped)
	}
}

func TestTrimClip(t *testing.T) {
	c := director.Clip{ID: "c", Start: 2, End: 5}
	// 右边缘往前修，不能越过 start + minDuration
	trimmed := director.TrimClip(c, "right", 1, 1.0/12)
	if trimmed.End <= trimmed.Start {
		t.Fatalf("修整后 end 必须 > start: %+v", trimmed)
	}
	// 左边缘往后修
	trimmed2 := director.TrimClip(c, "left", 4, 1.0/12)
	if trimmed2.Start != 4 {
		t.Errorf("start = %v, want 4", trimmed2.Start)
	}
}

func TestSnapClip(t *testing.T) {
	// 起点靠近候选 3.0 → 吸附
	res := director.SnapClip(2.95, 6.0, []float64{0, 3.0, 5.0}, 0.1)
	if res.SnappedTo != 3.0 {
		t.Fatalf("应吸附到 3.0: %+v", res)
	}
	// 吸附后**保持原时长**（3.05），不是把 end 固定
	if d := res.End - res.Start; d < 3.049 || d > 3.051 {
		t.Errorf("吸附应保持时长 3.05: %+v", res)
	}
	if res.Start != 3.0 || res.End < 6.0 {
		t.Errorf("吸附结果不对: %+v", res)
	}

	// 终点吸附：end 靠近 5.0 → start 相应前移，时长不变
	endSnap := director.SnapClip(1.98, 5.02, []float64{5.0}, 0.1)
	if endSnap.SnappedTo != 5.0 {
		t.Errorf("终点应吸附到 5.0: %+v", endSnap)
	}
	// 原时长 3.04，吸附后必须仍是 3.04
	if d := endSnap.End - endSnap.Start; d < 3.039 || d > 3.041 {
		t.Errorf("终点吸附也应保持时长 3.04: %+v", endSnap)
	}
	// 超出阈值不吸附
	res2 := director.SnapClip(2.5, 5.5, []float64{3.0}, 0.1)
	if res2.SnappedTo != -1 {
		t.Errorf("超出阈值不应吸附: %+v", res2)
	}
}

func TestOverlaps(t *testing.T) {
	tr := director.Track{ID: "tr", Kind: director.KindCamera, Clips: []director.Clip{
		{ID: "c1", Start: 0, End: 4},
	}}
	if !director.Overlaps(&tr, 3, 5, "") {
		t.Error("3-5 与 0-4 应重叠")
	}
	if director.Overlaps(&tr, 4, 6, "") {
		t.Error("首尾相接不算重叠")
	}
	if director.Overlaps(&tr, 1, 2, "c1") {
		t.Error("排除自身后不应重叠")
	}
}
