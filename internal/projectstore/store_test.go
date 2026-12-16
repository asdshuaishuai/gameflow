package projectstore_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"gameflow/internal/projectstore"
)

// testDoc 是最小可存储文档。
type testDoc struct {
	SchemaVersionValue int64  `json:"schemaVersion"`
	RevisionValue      int64  `json:"revision"`
	Status             string `json:"status"`
	Count              int    `json:"count"`
}

func (d *testDoc) SchemaVersion() int64 { return d.SchemaVersionValue }
func (d *testDoc) Revision() int64      { return d.RevisionValue }
func (d *testDoc) SetRevision(r int64)  { d.RevisionValue = r }

// newDocForWrite 是新建文档的原型（文件不存在时由 store 作为种子）。
func newDocForWrite() *testDoc { return &testDoc{SchemaVersionValue: 1} }

func newDoc(status string) *testDoc {
	return &testDoc{SchemaVersionValue: 1, Status: status}
}

func newStore(t *testing.T) (*projectstore.Store, string) {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "gameflow", "stages"), 0o755); err != nil {
		t.Fatal(err)
	}
	s, err := projectstore.Open(root)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return s, root
}

func write1(t *testing.T, s *projectstore.Store, req string, hash string, expected *int64, mut func(*testDoc) error) projectstore.Outcome[*testDoc] {
	t.Helper()
	out, err := projectstore.Write(context.Background(), s, projectstore.WriteInput{
		DocID:            "gameflow/stages/4.json",
		RequestID:        projectstore.RequestID(req),
		InputHash:        hash,
		ExpectedRevision: expected,
	}, newDocForWrite(), mut)
	if err != nil {
		t.Fatalf("Write(%s): %v", req, err)
	}
	return out
}

func TestWriteReadRevision(t *testing.T) {
	s, _ := newStore(t)

	out := write1(t, s, "req-1", "h1", nil, func(d *testDoc) error {
		d.Status = "running"
		return nil
	})
	if out.Status != projectstore.StatusOK || out.Revision != 1 {
		t.Fatalf("第一次写入: status=%v rev=%d", out.Status, out.Revision)
	}

	got, err := projectstore.ReadDoc[*testDoc](s, "gameflow/stages/4.json")
	if err != nil {
		t.Fatalf("ReadDoc: %v", err)
	}
	if got.Status != "running" || got.RevisionValue != 1 {
		t.Fatalf("落盘内容不对: %+v", got)
	}

	rev := int64(1)
	out2 := write1(t, s, "req-2", "h2", &rev, func(d *testDoc) error {
		d.Status = "gatable"
		return nil
	})
	if out2.Status != projectstore.StatusOK || out2.Revision != 2 {
		t.Fatalf("第二次写入: %+v", out2)
	}
}

func TestRevisionConflict(t *testing.T) {
	s, _ := newStore(t)

	write1(t, s, "req-1", "h1", nil, func(d *testDoc) error { return nil })

	rev := int64(0) // 过期修订号
	out := write1(t, s, "req-2", "h2", &rev, func(d *testDoc) error {
		d.Status = "should-not-apply"
		return nil
	})
	if out.Status != projectstore.StatusRevisionConflict {
		t.Fatalf("status = %v, want conflict:revision", out.Status)
	}

	got, _ := projectstore.ReadDoc[*testDoc](s, "gameflow/stages/4.json")
	if got.Status == "should-not-apply" {
		t.Fatal("冲突写入不应落盘")
	}
	if got.RevisionValue != 1 {
		t.Fatalf("冲突后 revision = %d, want 1", got.RevisionValue)
	}
}

func TestIdempotentReplay(t *testing.T) {
	s, _ := newStore(t)

	first := write1(t, s, "req-same", "hash-same", nil, func(d *testDoc) error {
		d.Count = 1
		return nil
	})
	if first.Status != projectstore.StatusOK || first.Replayed {
		t.Fatalf("首次: %+v", first)
	}

	// 同 requestId + 同输入哈希：重放，不重复应用。
	second := write1(t, s, "req-same", "hash-same", nil, func(d *testDoc) error {
		d.Count++
		return nil
	})
	if second.Status != projectstore.StatusOK || !second.Replayed {
		t.Fatalf("重放: status=%v replayed=%v", second.Status, second.Replayed)
	}
	if second.Revision != first.Revision {
		t.Fatalf("重放 revision = %d, want %d", second.Revision, first.Revision)
	}
	if second.Doc == nil || second.Doc.Count != 1 {
		t.Fatalf("重放应返回上次结果: %+v", second.Doc)
	}

	got, _ := projectstore.ReadDoc[*testDoc](s, "gameflow/stages/4.json")
	if got.Count != 1 {
		t.Fatalf("重放不应二次应用 mutator: count=%d", got.Count)
	}

	// 同 requestId + 不同哈希：冲突。
	third := write1(t, s, "req-same", "hash-other", nil, func(d *testDoc) error { return nil })
	if third.Status != projectstore.StatusRequestIDConflict {
		t.Fatalf("status = %v, want conflict:request_id", third.Status)
	}
}

// TestPendingIsUnknown 模拟"上次写入在落盘过程中崩溃"：
// 幂等日志里只有 pending、没有 ok → 必须返回 applied:unknown，绝不假装成功。
func TestPendingIsUnknown(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "gameflow", ".store"), 0o755); err != nil {
		t.Fatal(err)
	}
	line := `{"requestId":"req-crashed","docId":"gameflow/stages/4.json","inputHash":"h-crashed","status":"pending","revision":3,"at":"2026-12-03T00:00:00Z"}` + "\n"
	if err := os.WriteFile(filepath.Join(root, "gameflow", ".store", "requests.jsonl"), []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}

	s, err := projectstore.Open(root)
	if err != nil {
		t.Fatal(err)
	}

	out := write1(t, s, "req-crashed", "h-crashed", nil, func(d *testDoc) error {
		d.Status = "should-not-apply"
		return nil
	})
	if out.Status != projectstore.StatusUnknown {
		t.Fatalf("status = %v, want applied:unknown", out.Status)
	}
}

func TestConcurrentWritesSerialized(t *testing.T) {
	s, _ := newStore(t)

	const n = 20
	rev := int64(0)
	var wg sync.WaitGroup
	var okCount, conflictCount int
	var mu sync.Mutex

	wg.Add(n)
	for i := 0; i < n; i++ {
		go func(i int) {
			defer wg.Done()
			out, err := projectstore.Write(context.Background(), s, projectstore.WriteInput{
				DocID:            "gameflow/stages/4.json",
				RequestID:        projectstore.RequestID([]byte{byte('a' + i%26), byte('0' + i/26)}),
				InputHash:        "h",
				ExpectedRevision: &rev,
			}, newDocForWrite(), func(d *testDoc) error { d.Count++; return nil })
			if err != nil {
				t.Errorf("Write: %v", err)
				return
			}
			mu.Lock()
			defer mu.Unlock()
			if out.Status == projectstore.StatusOK {
				okCount++
			} else if out.Status == projectstore.StatusRevisionConflict {
				conflictCount++
			}
		}(i)
	}
	wg.Wait()

	if okCount != 1 {
		t.Fatalf("expectedRevision=0 下应只有 1 个成功，实际 %d（冲突 %d）", okCount, conflictCount)
	}
	if conflictCount != n-1 {
		t.Fatalf("冲突数 = %d, want %d", conflictCount, n-1)
	}
}

func TestConcurrentWritesWithoutExpected(t *testing.T) {
	s, _ := newStore(t)

	const n = 10
	var wg sync.WaitGroup
	wg.Add(n)
	for i := 0; i < n; i++ {
		go func(i int) {
			defer wg.Done()
			_, err := projectstore.Write(context.Background(), s, projectstore.WriteInput{
				DocID:     "gameflow/stages/4.json",
				RequestID: projectstore.RequestID([]byte{byte('x'), byte('0' + i)}),
				InputHash: "h",
			}, newDocForWrite(), func(d *testDoc) error { d.Count++; return nil })
			if err != nil {
				t.Errorf("Write: %v", err)
			}
		}(i)
	}
	wg.Wait()

	got, err := projectstore.ReadDoc[*testDoc](s, "gameflow/stages/4.json")
	if err != nil {
		t.Fatal(err)
	}
	if got.Count != n {
		t.Fatalf("count = %d, want %d（写入必须串行化，不能丢更新）", got.Count, n)
	}
	if got.RevisionValue != int64(n) {
		t.Fatalf("revision = %d, want %d", got.RevisionValue, n)
	}
}

func TestPathSafety(t *testing.T) {
	s, root := newStore(t)

	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		// 符号链接逃逸是**安全相关**的路径校验，跳过等于这项保证未验证。
		// 只有显式声明"本环境不支持符号链接"才允许跳过，否则视为失败。
		if os.Getenv("GAMEFLOW_NO_SYMLINK") == "1" {
			t.Skipf("环境不支持符号链接且已显式声明（GAMEFLOW_NO_SYMLINK=1）: %v", err)
		}
		t.Fatalf("无法创建符号链接（路径逃逸校验无法验证）。如环境确实不支持，设 GAMEFLOW_NO_SYMLINK=1: %v", err)
	}

	bad := []projectstore.DocID{
		"../outside.json",
		"gameflow/../../outside.json",
		"/etc/passwd",
		"escape/evil.json", // 经符号链接逃出根目录
	}
	for _, id := range bad {
		if _, err := s.Read(id); err == nil {
			t.Errorf("docId %q 应被拒绝，但通过了路径校验", id)
		}
	}

	write1(t, s, "req-1", "h1", nil, func(d *testDoc) error { return nil })
	if _, err := s.Read("gameflow/stages/4.json"); err != nil {
		t.Errorf("合法 docId 读取失败: %v", err)
	}
}

func TestAtomicWriteLeavesNoTmp(t *testing.T) {
	s, root := newStore(t)

	write1(t, s, "req-1", "h1", nil, func(d *testDoc) error { return nil })

	entries, err := os.ReadDir(filepath.Join(root, "gameflow", "stages"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if len(e.Name()) >= 5 && e.Name()[:5] == ".tmp-" {
			t.Fatalf("成功写入后遗留临时文件: %s", e.Name())
		}
	}

	// 内容必须是合法 JSON（不是半份）。
	b, err := os.ReadFile(filepath.Join(root, "gameflow", "stages", "4.json"))
	if err != nil {
		t.Fatal(err)
	}
	var probe map[string]any
	if err := json.Unmarshal(b, &probe); err != nil {
		t.Fatalf("落盘内容不是完整 JSON: %v", err)
	}
}

func TestWatchExternalChange(t *testing.T) {
	s, root := newStore(t)
	write1(t, s, "req-1", "h1", nil, func(d *testDoc) error { return nil })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := s.Watch(ctx); err != nil {
		t.Fatalf("Watch: %v", err)
	}

	// 模拟用户用编辑器改了文件（绕过 store）。
	time.Sleep(100 * time.Millisecond) // 等监听就绪
	target := filepath.Join(root, "gameflow", "stages", "4.json")
	if err := os.WriteFile(target, []byte(`{"schemaVersion":1,"revision":2,"status":"edited","count":0}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	deadline := time.After(3 * time.Second)
	for {
		select {
		case ev := <-s.Events():
			if !ev.External {
				continue // 忽略 store 自己发布的初始化事件
			}
			if ev.DocID != "gameflow/stages/4.json" {
				continue
			}
			if ev.Revision != 2 {
				t.Fatalf("外部变更 revision = %d, want 2", ev.Revision)
			}
			return
		case <-deadline:
			t.Fatal("3s 内未收到外部变更事件")
		}
	}
}

func TestMissingRequestIDRejected(t *testing.T) {
	s, _ := newStore(t)
	_, err := projectstore.Write(context.Background(), s, projectstore.WriteInput{
		DocID:     "gameflow/stages/4.json",
		InputHash: "h",
	}, newDocForWrite(), func(d *testDoc) error { return nil })
	if err == nil || !errors.Is(err, errors.New("x")) && err.Error() == "" {
		t.Fatal("缺少 requestId 应报错")
	}
}
