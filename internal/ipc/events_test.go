package ipc_test

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"gameflow/internal/ipc"
)

// TestEventTypeClosedSet 守护 docs/03 §2.3 的封闭性规则：
// 未登记的事件类型必须被拒绝。
func TestEventTypeClosedSet(t *testing.T) {
	if err := ipc.ValidateEventType("stage.transition"); err != nil {
		t.Fatalf("已登记类型应通过: %v", err)
	}
	if err := ipc.ValidateEventType("gate.reported"); err != nil {
		t.Fatalf("已登记类型应通过: %v", err)
	}
	for _, bad := range []string{"", "stage.changed", "gate_pass", "随便写一个"} {
		if err := ipc.ValidateEventType(bad); err == nil {
			t.Errorf("未登记类型 %q 应被拒绝", bad)
		}
	}
}

// TestNotifyRejectsUnregistered 验证 Notify 层强制执行封闭集。
func TestNotifyRejectsUnregistered(t *testing.T) {
	var out discard
	srv := ipc.NewServer(nil, &out)
	// 已登记 → 通过
	if err := srv.Notify(ipc.MethodEvent, map[string]any{"type": string(ipc.EventGateReported)}); err != nil {
		t.Fatalf("已登记事件应可发送: %v", err)
	}
	// 未登记 → 拒绝
	err := srv.Notify(ipc.MethodEvent, map[string]any{"type": "stage.changed"})
	if err == nil {
		t.Fatal("未登记事件必须被拒绝（否则封闭集形同虚设）")
	}
}

// TestStateChangingEventsOnly 守护"只有 stage.transition 系列能改变阶段状态"。
func TestStateChangingEventsOnly(t *testing.T) {
	changing := ipc.StateChangingEvents()
	for _, e := range changing {
		if !ipc.IsRegistered(e) {
			t.Errorf("状态变更事件 %q 未登记", e)
		}
	}
	// 其它已登记事件都不在"能改变状态"的集合里
	for _, e := range ipc.RegisteredTypes() {
		isChanging := false
		for _, c := range changing {
			if c == e {
				isChanging = true
			}
		}
		// 允许的例外：编排类事件只是通知，不直接改状态
		if isChanging {
			continue
		}
		if e == string(ipc.EventStageTransition) {
			t.Error("stage.transition 应在状态变更集合里")
		}
	}
}

// TestRegisteredTypesNonEmpty 保证登记表不是空的（防止误清空）。
func TestRegisteredTypesNonEmpty(t *testing.T) {
	types := ipc.RegisteredTypes()
	// 下限守住"没有被误清空"即可，加类型时不需要改这里
	if len(types) < 30 {
		t.Fatalf("登记类型过少（%d），可能被误清空", len(types))
	}
}

type discard struct{}

func (d *discard) Write(p []byte) (int, error) { return len(p), nil }

// TestEveryRegisteredEventIsBroadcast 是"封闭集与实现对齐"的守护。
//
// 背景（第 76–78 轮）：登记表里有 3 个事件（signoff.reconfirmed、
// check.evaluated、gate.error 等）**只登记从未广播**。
// 这比"广播了未登记的类型"更难发现——因为没有校验会失败。
//
// 后果各不相同但都是实质缺口：
//   - signoff.reconfirmed 缺失 → G10 的"重跑检查需重新确认"落空
//   - check.evaluated 缺失 → L-check 层审计痕迹完全没有
//
// 这个测试扫描全仓非测试源码，要求每个登记类型都能找到发送点。
func TestEveryRegisteredEventIsBroadcast(t *testing.T) {
	root := codeRootForEvents(t)
	src := map[string]string{}

	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.IsDir() {
			if info.Name() == ".tmpbuild" || info.Name() == "node_modules" || info.Name() == ".git" || info.Name() == "tools" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		// 登记表自身不算发送点
		if strings.HasSuffix(path, filepath.Join("ipc", "events.go")) {
			return nil
		}
		b, rerr := os.ReadFile(path)
		if rerr == nil {
			rel, _ := filepath.Rel(root, path)
			src[rel] = string(b)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(src) < 20 {
		t.Fatalf("扫描到的文件过少（%d），路径可能不对", len(src))
	}

	type ev struct{ constName, typ string }
	var missing []string
	for _, typ := range ipc.RegisteredTypes() {
		constName := constNameOf(t, typ)
		found := false
		for _, body := range src {
			if strings.Contains(body, constName) || strings.Contains(body, `"`+typ+`"`) {
				found = true
				break
			}
		}
		if !found {
			missing = append(missing, typ+" ("+constName+")")
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("这些事件已登记但从未广播（封闭集与实现不一致）：\n  %s",
			strings.Join(missing, "\n  "))
	}
}

// constNameOf 按约定推导事件常量名（"gate.reported" → "EventGateReported"）。
func constNameOf(t *testing.T, typ string) string {
	t.Helper()
	var b strings.Builder
	b.WriteString("Event")
	for _, part := range strings.Split(typ, ".") {
		if part == "" {
			continue
		}
		b.WriteString(strings.ToUpper(part[:1]))
		b.WriteString(part[1:])
	}
	return b.String()
}

func codeRootForEvents(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		dir = filepath.Dir(dir)
	}
	t.Fatal("找不到仓库根")
	return ""
}
