// Package projectstore 是磁盘契约的唯一读写口（docs/02 §4、docs/06 §5）。
//
// 它保证四件事：
//  1. 原子落盘：任何时刻磁盘上要么是旧版本、要么是新版本（tmp → fsync → rename → dir fsync）。
//  2. 乐观并发：写入必须匹配 expectedRevision，否则 conflict:revision。
//  3. 幂等：同一 requestId + 同一输入哈希 → 返回上次结果；哈希不同 → conflict:request_id。
//  4. 崩溃可判定：写入中途崩溃 → applied:unknown（"不知道写没写"），绝不能假装成功。
//
// 上层（工作流、门禁、MCP 工具、UI）只能经由本包读写 gameflow/ 与 canvas/。
package projectstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Status 是一次写入的结果分类（docs/06 §5.3）。
type Status string

const (
	// StatusOK 确定已写（或幂等重放命中）。
	StatusOK Status = "ok"
	// StatusRevisionConflict 确定未写：expectedRevision 不匹配。
	StatusRevisionConflict Status = "conflict:revision"
	// StatusRequestIDConflict 确定未写：同一 requestId 但输入不同。
	StatusRequestIDConflict Status = "conflict:request_id"
	// StatusUnknown 不确定：写入过程中崩溃，必须重读确认，不要盲目重试。
	StatusUnknown Status = "applied:unknown"
)

// DocID 是相对项目根的文档路径，例如 "gameflow/stages/4.json"。
// 它是本包唯一的文档标识方式——磁盘上是什么文件，docId 就是什么。
type DocID string

// RequestID 是幂等键（ULID 字符串）。
type RequestID string

// Document 是可由本包读写的文档类型。
type Document interface {
	// SchemaVersion 返回文档 schema 版本。
	SchemaVersion() int64
	// Revision 返回当前修订号。
	Revision() int64
	// SetRevision 由本包在写入前调用，置为新修订号。
	SetRevision(int64)
}

// WriteInput 是一次写入的元数据。
type WriteInput struct {
	DocID     DocID
	RequestID RequestID
	// ExpectedRevision 为 nil 表示"不校验"（仅用于新建或内部初始化）。
	ExpectedRevision *int64
	// InputHash 是调用方对请求输入的稳定哈希（如 sha256 of 请求 JSON）。
	// 幂等判定完全依赖它：同 requestId + 同 hash = 重放；不同 hash = 冲突。
	InputHash string
}

// Outcome 是写入结果。Doc 在 StatusOK 时有效。
type Outcome[T Document] struct {
	Status   Status
	Doc      T
	Revision int64
	// Replayed 表示本次是幂等重放（未真正写盘）。
	Replayed bool
}

// DocChanged 是一次文档变更（进程内事件总线，docs/02 §4.3）。
type DocChanged struct {
	DocID        DocID
	Revision     int64
	ChangedPaths []string
	// External 为 true 表示变更来自 store 之外的写入（用户编辑器 / agent 直接写文件）。
	External bool
	At       time.Time
}

// Store 是项目级存储。并发安全：写操作串行化（同进程内单写者语义）。
type Store struct {
	root     string // 已 canonicalize 的绝对路径
	storeDir string // <root>/gameflow/.store

	writeMu sync.Mutex

	jmu     sync.Mutex
	journal map[RequestID]journalEntry

	events chan DocChanged
	drops  int64

	watchMu sync.Mutex
	watches map[string]int64 // 外部变更观察到的修订号（仅内存）
}

// Open 打开（或初始化）一个项目的存储。root 必须已存在。
func Open(root string) (*Store, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("projectstore: 解析根目录: %w", err)
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, fmt.Errorf("projectstore: 根目录不存在或不可访问: %w", err)
	}
	info, err := os.Stat(real)
	if err != nil || !info.IsDir() {
		return nil, fmt.Errorf("projectstore: %q 不是目录", real)
	}

	s := &Store{
		root:     real,
		storeDir: filepath.Join(real, "gameflow", ".store"),
		journal:  make(map[RequestID]journalEntry),
		events:   make(chan DocChanged, 256),
		watches:  make(map[string]int64),
	}
	if err := os.MkdirAll(s.storeDir, 0o755); err != nil {
		return nil, fmt.Errorf("projectstore: 创建 .store: %w", err)
	}
	if err := s.loadJournal(); err != nil {
		return nil, err
	}
	return s, nil
}

// Root 返回项目根的绝对路径。
func (s *Store) Root() string { return s.root }

// Events 返回变更事件流。消费方需持续读取，满时丢弃并计数。
func (s *Store) Events() <-chan DocChanged { return s.events }

// Drops 返回因通道满被丢弃的事件数。
func (s *Store) Drops() int64 {
	s.jmu.Lock()
	defer s.jmu.Unlock()
	return s.drops
}

func (s *Store) publish(ev DocChanged) {
	select {
	case s.events <- ev:
	default:
		s.jmu.Lock()
		s.drops++
		s.jmu.Unlock()
	}
}

// Read 读取文档原始字节。文档不存在返回 os.ErrNotExist 包装的错误。
func (s *Store) Read(docID DocID) ([]byte, error) {
	path, err := s.resolve(docID)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return b, nil
}

// ReadDoc 读取并解码到 T。
func ReadDoc[T Document](s *Store, docID DocID) (T, error) {
	var zero T
	b, err := s.Read(docID)
	if err != nil {
		return zero, err
	}
	var doc T
	if err := json.Unmarshal(b, &doc); err != nil {
		return zero, fmt.Errorf("projectstore: 解析 %s: %w", docID, err)
	}
	return doc, nil
}

// Write 执行一次受契约保护的写入。
//
// 流程严格按 docs/02 §4.2：
//  1. requestId 已记录 → 按输入哈希判断重放或冲突
//  2. 读当前文档，校验 revision
//  3. 应用 mutator，分配新 revision
//  4. 原子落盘（tmp → fsync → rename → dir fsync）
//  5. 记录 requestId → 结果
//  6. 发布 DocChanged
func Write[T Document](ctx context.Context, s *Store, in WriteInput, proto T, mut func(T) error) (Outcome[T], error) {
	var zero Outcome[T]
	if err := validateWriteInput(in); err != nil {
		return zero, err
	}
	path, err := s.resolve(in.DocID)
	if err != nil {
		return zero, err
	}

	// 幂等检查在锁外做一次快速判定，真正写入时在锁内复核（见下）。
	if out, hit, err := replay[T](s, in); err != nil {
		return zero, err
	} else if hit {
		return out, nil
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	// 锁内复核：避免并发同 requestId 双写。
	if out, hit, err := replay[T](s, in); err != nil {
		return zero, err
	} else if hit {
		return out, nil
	}

	// 读当前文档；不存在时以调用方提供的 proto 作为新建文档的种子。
	cur := proto
	var curRev int64
	if b, rerr := os.ReadFile(path); rerr == nil {
		if err := json.Unmarshal(b, cur); err != nil {
			return zero, fmt.Errorf("projectstore: 现有文档 %s 无法解析: %w", in.DocID, err)
		}
		curRev = cur.Revision()
	} else if !errors.Is(rerr, os.ErrNotExist) {
		return zero, fmt.Errorf("projectstore: 读取 %s: %w", in.DocID, rerr)
	}

	if in.ExpectedRevision != nil && *in.ExpectedRevision != curRev {
		return Outcome[T]{Status: StatusRevisionConflict, Revision: curRev}, nil
	}

	// 应用 mutator。
	next := cur
	if err := mut(next); err != nil {
		return zero, fmt.Errorf("projectstore: mutator 失败（未写盘）: %w", err)
	}
	next.SetRevision(curRev + 1)
	if next.SchemaVersion() > supportedSchemaVersion {
		return zero, fmt.Errorf("projectstore: %s 的 schemaVersion=%d 高于本应用支持的 %d，请升级",
			in.DocID, next.SchemaVersion(), supportedSchemaVersion)
	}

	data, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return zero, fmt.Errorf("projectstore: 序列化: %w", err)
	}
	data = append(data, '\n')

	// 先记 pending 再落盘：崩溃后同 requestId 会被判定为 applied:unknown。
	pending := journalEntry{
		RequestID: string(in.RequestID),
		DocID:     string(in.DocID),
		InputHash: in.InputHash,
		Status:    journalPending,
		Revision:  next.Revision(),
		At:        time.Now().UTC(),
	}
	if err := s.appendJournal(pending); err != nil {
		return zero, err
	}

	if err := atomicWriteFile(path, data); err != nil {
		// 保持 pending 状态：调用方再重试会得到 applied:unknown，符合 docs/06 §5.3。
		return zero, fmt.Errorf("projectstore: 原子落盘 %s: %w", in.DocID, err)
	}

	ok := pending
	ok.Status = journalOK
	ok.Doc = data
	if err := s.appendJournal(ok); err != nil {
		return zero, err
	}

	s.publish(DocChanged{
		DocID:        in.DocID,
		Revision:     next.Revision(),
		ChangedPaths: []string{string(in.DocID)},
		At:           time.Now().UTC(),
	})

	return Outcome[T]{Status: StatusOK, Doc: next, Revision: next.Revision()}, nil
}

// replay 判断 requestId 是否可以重放（Go 不允许泛型方法，故为包级函数）。
func replay[T Document](s *Store, in WriteInput) (Outcome[T], bool, error) {
	s.jmu.Lock()
	defer s.jmu.Unlock()

	e, ok := s.journal[in.RequestID]
	if !ok {
		return Outcome[T]{}, false, nil
	}
	if e.InputHash != in.InputHash {
		return Outcome[T]{Status: StatusRequestIDConflict}, true, nil
	}
	if e.Status == journalPending {
		// 上次写入可能在落盘过程中崩溃；只有 status=ok 才算确定已写。
		return Outcome[T]{Status: StatusUnknown, Revision: e.Revision}, true, nil
	}
	var doc T
	if len(e.Doc) > 0 {
		if err := json.Unmarshal(e.Doc, &doc); err != nil {
			return Outcome[T]{}, false, fmt.Errorf("projectstore: 重放结果无法解析: %w", err)
		}
	}
	return Outcome[T]{Status: StatusOK, Doc: doc, Revision: e.Revision, Replayed: true}, true, nil
}

func validateWriteInput(in WriteInput) error {
	if in.DocID == "" {
		return errors.New("projectstore: 缺少 DocID")
	}
	if in.RequestID == "" {
		return errors.New("projectstore: 缺少 RequestID（幂等键必需）")
	}
	if in.InputHash == "" {
		return errors.New("projectstore: 缺少 InputHash（幂等判定必需）")
	}
	return nil
}

// resolve 做路径安全校验（docs/06 §5.4）：
// 相对项目根、禁止 .. 与绝对路径、解析符号链接后仍须在根内。
func (s *Store) resolve(docID DocID) (string, error) {
	rel := string(docID)
	if rel == "" {
		return "", errors.New("projectstore: 空 docId")
	}
	if filepath.IsAbs(rel) {
		return "", fmt.Errorf("projectstore: docId 不能是绝对路径: %q", rel)
	}
	sep := string(os.PathSeparator)
	for _, seg := range strings.Split(rel, sep) {
		if seg == ".." {
			return "", fmt.Errorf("projectstore: docId 含 .. 段: %q", rel)
		}
	}
	clean := filepath.Clean(rel)
	full := filepath.Join(s.root, clean)
	if full != s.root && !strings.HasPrefix(full, s.root+sep) {
		return "", fmt.Errorf("projectstore: docId 逃出项目根: %q", rel)
	}

	// 符号链接：对已存在的父目录求 realpath，必须仍在根内。
	dir := filepath.Dir(full)
	if realDir, err := filepath.EvalSymlinks(dir); err == nil {
		if realDir != s.root && !strings.HasPrefix(realDir, s.root+sep) {
			return "", fmt.Errorf("projectstore: docId 的父目录经符号链接逃出项目根: %q", rel)
		}
	}
	return full, nil
}
