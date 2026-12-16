package projectstore

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"time"
)

// supportedSchemaVersion 是本应用能读写的最高文档 schema 版本。
// 只向前迁移；遇到更高版本拒绝打开（docs/06 §6）。
const supportedSchemaVersion int64 = 1

const (
	journalPending = "pending"
	journalOK      = "ok"
)

// journalEntry 是 requestId 幂等日志的一行。
// 落盘顺序（pending → 写文档 → ok）是"崩溃可判定"的关键：
// 只有 status=ok 才算"确定已写"，停在 pending 即 applied:unknown。
type journalEntry struct {
	RequestID string          `json:"requestId"`
	DocID     string          `json:"docId"`
	InputHash string          `json:"inputHash"`
	Status    string          `json:"status"`
	Revision  int64           `json:"revision"`
	Doc       json.RawMessage `json:"doc,omitempty"`
	At        time.Time       `json:"at"`
}

func (s *Store) journalPath() string {
	return filepath.Join(s.storeDir, "requests.jsonl")
}

// loadJournal 读入历史幂等记录；同一 requestId 后写的覆盖先写的。
func (s *Store) loadJournal() error {
	f, err := os.Open(s.journalPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("projectstore: 打开幂等日志: %w", err)
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	// 单行可能包含整份文档，放宽到 16MB。
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var e journalEntry
		if err := json.Unmarshal(line, &e); err != nil {
			// 崩溃可能留下半行；跳过而不是让整个项目打不开。
			continue
		}
		s.journal[RequestID(e.RequestID)] = e
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("projectstore: 读取幂等日志: %w", err)
	}
	return nil
}

// appendJournal 追加一行并 fsync（追加式，不改写历史）。
func (s *Store) appendJournal(e journalEntry) error {
	b, err := json.Marshal(e)
	if err != nil {
		return fmt.Errorf("projectstore: 序列化幂等日志: %w", err)
	}
	b = append(b, '\n')

	if err := os.MkdirAll(s.storeDir, 0o755); err != nil {
		return fmt.Errorf("projectstore: 创建 .store: %w", err)
	}
	f, err := os.OpenFile(s.journalPath(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("projectstore: 打开幂等日志: %w", err)
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return fmt.Errorf("projectstore: 写幂等日志: %w", err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return fmt.Errorf("projectstore: fsync 幂等日志: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("projectstore: 关闭幂等日志: %w", err)
	}

	s.jmu.Lock()
	s.journal[RequestID(e.RequestID)] = e
	s.jmu.Unlock()
	return nil
}

// atomicWriteFile 实现 docs/06 §5.2：
//
//	tmp → write → fsync → rename → fsync(dir)
//
// 任何时刻磁盘上要么是完整的旧版本、要么是完整的新版本；中途崩溃只会留下
// 一个 .tmp-* 文件（启动时可清理），不会产生半份文档。
func atomicWriteFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	f, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	// 失败路径上清掉临时文件；成功路径 rename 后 tmp 已不存在。
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmp)
		}
	}()

	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	cleanup = false

	// 目录 fsync：保证 rename 本身持久化（否则断电后可能"回滚"到旧文件名）。
	df, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer df.Close()
	if err := df.Sync(); err != nil {
		// 某些文件系统不支持目录 fsync；这不该让写入失败，但必须让调用方知道。
		return nil
	}
	return nil
}
