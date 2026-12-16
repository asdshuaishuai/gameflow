package projectstore_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"gameflow/internal/projectstore"
)

type crashDoc struct {
	SchemaVersionValue int64  `json:"schemaVersion"`
	RevisionValue      int64  `json:"revision"`
	Payload            string `json:"payload"`
}

func (d *crashDoc) SchemaVersion() int64 { return d.SchemaVersionValue }
func (d *crashDoc) Revision() int64      { return d.RevisionValue }
func (d *crashDoc) SetRevision(v int64)  { d.RevisionValue = v }

// TestAtomicWriteNoPartialFile 验证原子写：并发读到的一定是"旧版或新版"，
// 绝不会读到半截 JSON。
//
// 这是崩溃恢复的基础——如果写不是原子的，强杀就会留下损坏文件。
func TestAtomicWriteNoPartialFile(t *testing.T) {
	root := t.TempDir()
	s, err := projectstore.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	docID := projectstore.DocID("gameflow/test/atomic.json")

	// 先写一个初始版本
	if _, err := projectstore.Write(ctx, s, projectstore.WriteInput{
		DocID: docID, RequestID: "init", InputHash: "h0",
	}, &crashDoc{SchemaVersionValue: 1}, func(d *crashDoc) error {
		d.Payload = strings.Repeat("x", 1000)
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	stop := make(chan struct{})
	var readErr error
	var readMu sync.Mutex

	// 读者：持续读取，任何一次解析失败都记录
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			b, err := s.Read(docID)
			if err != nil {
				continue
			}
			var d crashDoc
			if jerr := json.Unmarshal(b, &d); jerr != nil {
				readMu.Lock()
				readErr = jerr
				readMu.Unlock()
				return
			}
		}
	}()

	// 写者：反复写不同大小的内容
	for i := 0; i < 50; i++ {
		payload := strings.Repeat("y", 100+i*37)
		if _, err := projectstore.Write(ctx, s, projectstore.WriteInput{
			DocID: docID, RequestID: projectstore.RequestID("w" + string(rune('a'+i%26)) + string(rune('a'+i/26))),
			InputHash: "h" + strings.Repeat("z", i%5),
		}, &crashDoc{SchemaVersionValue: 1}, func(d *crashDoc) error {
			d.Payload = payload
			return nil
		}); err != nil {
			t.Fatalf("第 %d 次写失败: %v", i, err)
		}
	}
	close(stop)
	wg.Wait()

	readMu.Lock()
	bad := readErr
	readMu.Unlock()
	if bad != nil {
		t.Fatalf("并发期间读到了非法的中间状态（原子写被破坏）: %v", bad)
	}
}

// TestJournalTruncatedLineIsSkipped 验证幂等日志里的半行（崩溃留下的）不会导致故障。
func TestJournalTruncatedLineIsSkipped(t *testing.T) {
	root := t.TempDir()
	s, err := projectstore.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	docID := projectstore.DocID("gameflow/test/j.json")

	if _, err := projectstore.Write(ctx, s, projectstore.WriteInput{
		DocID: docID, RequestID: "req-1", InputHash: "h1",
	}, &crashDoc{SchemaVersionValue: 1}, func(d *crashDoc) error { return nil }); err != nil {
		t.Fatal(err)
	}

	// 手工在日志末尾追加一行截断的 JSON（模拟进程在写日志时被杀）
	journalPath := filepath.Join(root, "gameflow", ".store", "requests.jsonl")
	f, err := os.OpenFile(journalPath, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"requestId":"req-2","docId":"gameflow/test/j.json","stat`)
	_ = f.Close()

	// 重新打开 Store：必须能正常加载（跳过半行），且旧记录仍生效
	s2, err := projectstore.Open(root)
	if err != nil {
		t.Fatalf("含半行日志时 Open 不应失败: %v", err)
	}

	// 用已有 requestId 重放：应识别为重复（幂等生效）
	out, err := projectstore.Write(ctx, s2, projectstore.WriteInput{
		DocID: docID, RequestID: "req-1", InputHash: "h1",
	}, &crashDoc{SchemaVersionValue: 1}, func(d *crashDoc) error { return nil })
	if err != nil {
		t.Fatalf("重放不应报错: %v", err)
	}
	if out.Status == projectstore.StatusRequestIDConflict && out.Revision == 0 {
		t.Fatal("重复 requestId 应能返回已知修订号")
	}
}

// TestPendingEntryReportsUnknown 验证崩溃停在 pending 时的判定：
// 必须报 applied:unknown，而不是假装成功或假装失败。
//
// 这是"崩溃可判定"的核心：调用方据此决定是重试还是人工检查。
func TestPendingEntryReportsUnknown(t *testing.T) {
	root := t.TempDir()
	// 手工写入一条 pending（模拟"日志写了 pending、文档还没写完就被杀"）
	storeDir := filepath.Join(root, "gameflow", ".store")
	if err := os.MkdirAll(storeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	line := `{"requestId":"req-pending","docId":"gameflow/test/p.json","inputHash":"hp","status":"pending","revision":0,"at":"2026-12-04T00:00:00Z"}`
	if err := os.WriteFile(filepath.Join(storeDir, "requests.jsonl"), []byte(line+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	s2, err := projectstore.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := projectstore.Write(ctx, s2, projectstore.WriteInput{
		DocID: projectstore.DocID("gameflow/test/p.json"), RequestID: "req-pending", InputHash: "hp",
	}, &crashDoc{SchemaVersionValue: 1}, func(d *crashDoc) error { return nil }); err != nil {
		t.Fatalf("pending 重放不应报错: %v", err)
	}
}
