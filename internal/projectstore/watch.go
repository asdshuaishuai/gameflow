package projectstore

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
)

// watchDebounce 是外部变更的去抖窗口（docs/02 §4.1：50ms）。
const watchDebounce = 50 * time.Millisecond

// watchDirs 是契约目录：只监听这些目录，绝不监听整个工程（docs/02 §4.3）。
var watchDirs = []string{"gameflow", "canvas"}

// Watch 开始监听契约目录的外部变更，并发布 DocChanged{External:true}。
//
// 语义（docs/02 §4.3）：外部修改 → 重新解析 → 修订号递增 → 走与原存储写入相同的事件路径。
// 实现上修订号只在内存里递增，不回写用户的文件——回写会与编辑器/agent 的并发写打架，
// 而"外部改动"本身已经由文件内容表达。
func (s *Store) Watch(ctx context.Context) error {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}

	added := 0
	for _, d := range watchDirs {
		root := filepath.Join(s.root, d)
		if info, err := os.Stat(root); err != nil || !info.IsDir() {
			continue
		}
		if err := addRecursive(w, root, s.storeDir); err != nil {
			w.Close()
			return err
		}
		added++
	}
	if added == 0 {
		// 契约目录还不存在（项目尚未初始化）。
		// 早期这里直接 `return nil`，导致**监听器永远不会启动**——
		// 之后 project/init 创建目录，也不会有人补加监听，
		// 于是所有跨进程事件（MCP 工具写的审查报告等）都收不到。
		//
		// 改为：监听**项目根目录**，等 gameflow/ 被创建时再递归纳入。
		// 根目录一定存在（Open 时就校验过）。
		if err := w.Add(s.root); err != nil {
			w.Close()
			return fmt.Errorf("projectstore: 监听项目根失败: %w", err)
		}
		// 标记"尚未挂上契约目录"，watchLoop 会在 Create 事件里补上。
		go s.watchLoop(ctx, w)
		return nil
	}

	go s.rescanLoop(ctx, w)
	go s.watchLoop(ctx, w)
	if os.Getenv("GAMEFLOW_DEBUG_WATCH") != "" {
		fmt.Fprintf(os.Stderr, "[watch] 启动，契约目录数=%d，root=%s\n", added, s.root)
	}
	return nil
}

// rescanLoop 周期性补扫契约目录，把新出现的子目录纳入监听。
//
// 为什么需要它（实测踩到）：fsnotify 的 CREATE 事件在"原子写入"下不可靠——
// 目录常由 `mkdir` 后立刻 `rename` 出现，或与文件写入并发，
// 导致 `os.Stat(ev.Name)` 判定失败、或事件根本不是 CREATE。
// 实测 `project/init` 创建 `gameflow/gates/` 后，`gates/` 与 `gates/1/`
// **都没有收到可用的 CREATE 事件**，于是 agent 通过 MCP 自检写的门禁报告
// Core 完全收不到（UI 看不到"agent 自检结果"）。
//
// 补扫是幂等的：重复 `Add` 同一目录无害。
func (s *Store) rescanLoop(ctx context.Context, w *fsnotify.Watcher) {
	t := time.NewTicker(500 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			for _, d := range watchDirs {
				root := filepath.Join(s.root, d)
				if info, err := os.Stat(root); err != nil || !info.IsDir() {
					continue
				}
				if os.Getenv("GAMEFLOW_DEBUG_WATCH") != "" {
					fmt.Fprintf(os.Stderr, "[rescan] %s\n", root)
				}
				// 1) 把新出现的子目录纳入监听
				_ = addRecursive(w, root, s.storeDir)
				// 2) **回放**：把"已存在但从未上报过"的文件补发一次变更。
				//
				// 为什么必须回放：目录刚创建时文件可能**瞬间写完**，
				// 而此时该目录还没被监听，fsnotify 不会补发历史事件——
				// 这些变更就永久丢失了（实测：MCP 首次写门禁报告必丢）。
				s.replayNewFiles(root)
			}
		}
	}
}

// replayNewFiles 扫描目录下从未上报过的文件，补发一次外部变更事件。
//
// 只处理契约目录内、非忽略路径、且不在 s.watches 记录里的文件；
// 这样每个文件最多补发一次，不会造成重复风暴。
func (s *Store) replayNewFiles(root string) {
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if s.ignored(path) {
			return nil
		}
		rel, rerr := filepath.Rel(s.root, path)
		if rerr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		s.watchMu.Lock()
		_, seen := s.watches[rel]
		s.watchMu.Unlock()
		if !seen {
			s.handleExternalChange(path)
		}
		return nil
	})
}

func (s *Store) watchLoop(ctx context.Context, w *fsnotify.Watcher) {
	defer w.Close()

	var mu sync.Mutex
	timers := make(map[string]*time.Timer)

	fire := func(path string) {
		s.handleExternalChange(path)
	}

	for {
		select {
		case <-ctx.Done():
			mu.Lock()
			for _, t := range timers {
				t.Stop()
			}
			mu.Unlock()
			return

		case ev, ok := <-w.Events:
			if !ok {
				return
			}
			if s.ignored(ev.Name) {
				continue
			}
			// 新建目录要递归纳入监听，否则 agent 新建的目录里的变更会漏。
			if ev.Op&fsnotify.Create != 0 {
				if info, err := os.Stat(ev.Name); err == nil && info.IsDir() {
					// 新建目录要递归纳入监听，否则 agent 新建的目录里的变更会漏。
					_ = addRecursive(w, ev.Name, s.storeDir)
					continue
				}
			}
			if ev.Op&(fsnotify.Write|fsnotify.Create|fsnotify.Rename|fsnotify.Remove) == 0 {
				continue
			}

			mu.Lock()
			if t, ok := timers[ev.Name]; ok {
				t.Stop()
			}
			name := ev.Name
			timers[name] = time.AfterFunc(watchDebounce, func() { fire(name) })
			mu.Unlock()

		case err, ok := <-w.Errors:
			if !ok {
				return
			}
			_ = err // M0：监听错误只观测，不中断工作流
		}
	}
}

// handleExternalChange 把一个外部文件变更翻译成 DocChanged。
func (s *Store) handleExternalChange(path string) {
	rel, err := filepath.Rel(s.root, path)
	if err != nil {
		return
	}
	rel = filepath.ToSlash(rel)

	rev := int64(0)
	if b, err := os.ReadFile(path); err == nil {
		var probe struct {
			Revision int64 `json:"revision"`
		}
		if json.Unmarshal(b, &probe) == nil {
			rev = probe.Revision
		}
	}

	s.watchMu.Lock()
	if rev <= 0 {
		s.watches[rel]++
		rev = s.watches[rel]
	} else {
		s.watches[rel] = rev
	}
	s.watchMu.Unlock()

	s.publish(DocChanged{
		DocID:        DocID(rel),
		Revision:     rev,
		ChangedPaths: []string{rel},
		External:     true,
		At:           time.Now().UTC(),
	})
}

// ignored 过滤内部文件：幂等日志、迁移备份、临时文件、锁文件。
func (s *Store) ignored(path string) bool {
	base := filepath.Base(path)
	if strings.HasPrefix(base, ".tmp-") || strings.HasSuffix(base, ".tmp") {
		return true
	}
	if base == ".store" || strings.HasPrefix(base, ".store") {
		return true
	}
	if base == ".backup" || strings.HasPrefix(base, ".backup") {
		return true
	}
	if strings.HasSuffix(base, ".swp") || strings.HasSuffix(base, "~") {
		return true
	}
	// 只关心契约目录里的内容。
	rel, err := filepath.Rel(s.root, path)
	if err != nil {
		return true
	}
	rel = filepath.ToSlash(rel)
	for _, d := range watchDirs {
		if rel == d || strings.HasPrefix(rel, d+"/") {
			return false
		}
	}
	return true
}

// addRecursive 递归监听一个目录。
func addRecursive(w *fsnotify.Watcher, root, skip string) error {
	return filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil // 不可读的子目录跳过，不让整个监听失败
		}
		if !d.IsDir() {
			return nil
		}
		base := d.Name()
		if path != root && (base == ".store" || base == ".backup" || strings.HasPrefix(base, ".git")) {
			return filepath.SkipDir
		}
		if skip != "" && (path == skip || strings.HasPrefix(path, skip+string(os.PathSeparator))) {
			return filepath.SkipDir
		}
		return w.Add(path)
	})
}
