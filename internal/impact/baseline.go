package impact

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gameflow/internal/projectstore"
)

// Manifest 是某阶段签署时的基线快照（docs/03 §5.4）。
//
// 它只记录"该阶段的产出文件"与"当时检查项结论"，不做全工作区快照
// （OhMyGame 的检查点膨胀教训）。
type Manifest struct {
	SchemaVersionValue int64             `json:"schemaVersion"`
	RevisionValue      int64             `json:"revision"`
	Stage              int               `json:"stage"`
	ContentHash        string            `json:"contentHash"`
	SignedAt           string            `json:"signedAt"`
	GateRevision       int64             `json:"gateRevision"`
	Files              map[string]string `json:"files"`  // rel path → sha256
	Checks             map[string]string `json:"checks"` // checkID → status
}

func (m *Manifest) SchemaVersion() int64 { return m.SchemaVersionValue }
func (m *Manifest) Revision() int64      { return m.RevisionValue }
func (m *Manifest) SetRevision(v int64)  { m.RevisionValue = v }

// rawReport 用来把当时的 GateReport 原样存进基线目录（docs/03 §5.4 的 report.json）。
type rawReport struct {
	SchemaVersionValue int64           `json:"schemaVersion"`
	RevisionValue      int64           `json:"revision"`
	Payload            json.RawMessage `json:"payload"`
}

func (r *rawReport) SchemaVersion() int64 { return r.SchemaVersionValue }
func (r *rawReport) Revision() int64      { return r.RevisionValue }
func (r *rawReport) SetRevision(v int64)  { r.RevisionValue = v }

// HashFile 计算单个文件的内容哈希。
func HashFile(root, rel string) (string, error) {
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

// StageOutputFiles 列出某阶段的产出文件（约定 context/0N_*）。
func StageOutputFiles(root string, stage int) ([]string, error) {
	pattern := filepath.Join(root, "context", fmt.Sprintf("%02d_*", stage))
	matches, err := filepath.Glob(pattern)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, m := range matches {
		info, err := os.Stat(m)
		if err != nil || info.IsDir() {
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

// HashStageOutputs 计算某阶段全部产出文件的哈希。
func HashStageOutputs(root string, stage int) (map[string]string, error) {
	files, err := StageOutputFiles(root, stage)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(files))
	for _, rel := range files {
		h, err := HashFile(root, rel)
		if err != nil {
			return nil, err
		}
		out[rel] = h
	}
	return out, nil
}

// ContentHash 把文件哈希集合折叠成一个稳定指纹（路径排序后参与计算）。
func ContentHash(files map[string]string) string {
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)

	h := sha256.New()
	for _, p := range paths {
		h.Write([]byte(p))
		h.Write([]byte{0})
		h.Write([]byte(files[p]))
		h.Write([]byte{0})
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

// BaselineDocID 返回基线清单的磁盘路径：gameflow/baseline/<stage>/<contentHash>/manifest.json。
func BaselineDocID(stage int, contentHash string) projectstore.DocID {
	short := strings.TrimPrefix(contentHash, "sha256:")
	if len(short) > 16 {
		short = short[:16]
	}
	return projectstore.DocID(fmt.Sprintf("gameflow/baseline/%d/%s/manifest.json", stage, short))
}

// ReportDocID 返回基线目录里的报告副本路径。
func ReportDocID(stage int, contentHash string) projectstore.DocID {
	short := strings.TrimPrefix(contentHash, "sha256:")
	if len(short) > 16 {
		short = short[:16]
	}
	return projectstore.DocID(fmt.Sprintf("gameflow/baseline/%d/%s/report.json", stage, short))
}

// SaveBaseline 把基线（清单 + 当时的门禁报告副本）落盘。基线不可变，只增不改。
func SaveBaseline(ctx context.Context, s *projectstore.Store, m *Manifest,
	gateReport json.RawMessage, requestID projectstore.RequestID,
) (projectstore.Outcome[*Manifest], error) {
	out, err := projectstore.Write(ctx, s, projectstore.WriteInput{
		DocID:     BaselineDocID(m.Stage, m.ContentHash),
		RequestID: requestID,
		InputHash: fmt.Sprintf("baseline:%d:%s", m.Stage, m.ContentHash),
	}, &Manifest{SchemaVersionValue: 1}, func(next *Manifest) error {
		rev := next.RevisionValue
		*next = *m
		next.RevisionValue = rev
		return nil
	})
	if err != nil {
		return out, err
	}
	if len(gateReport) > 0 {
		if _, err := projectstore.Write(ctx, s, projectstore.WriteInput{
			DocID:     ReportDocID(m.Stage, m.ContentHash),
			RequestID: requestID + "-report",
			InputHash: fmt.Sprintf("baseline-report:%d:%s", m.Stage, m.ContentHash),
		}, &rawReport{SchemaVersionValue: 1}, func(next *rawReport) error {
			rev := next.RevisionValue
			next.Payload = gateReport
			next.RevisionValue = rev
			return nil
		}); err != nil {
			return out, err
		}
	}
	return out, nil
}

// LatestBaseline 读取某阶段最近一次签署的基线。
//
// 基线目录以内容哈希命名、没有天然顺序，因此取"目录中 mtime 最新"的那份；
// manifest 自身带 SignedAt，必要时也可改用时间比较。
func LatestBaseline(s *projectstore.Store, stage int) (*Manifest, error) {
	dir := filepath.Join(s.Root(), "gameflow", "baseline", fmt.Sprintf("%d", stage))
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, os.ErrNotExist
		}
		return nil, err
	}
	var newest string
	var newestTime int64
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if info.ModTime().UnixNano() > newestTime {
			newestTime = info.ModTime().UnixNano()
			newest = e.Name()
		}
	}
	if newest == "" {
		return nil, os.ErrNotExist
	}
	return projectstore.ReadDoc[*Manifest](s,
		projectstore.DocID(fmt.Sprintf("gameflow/baseline/%d/%s/manifest.json", stage, newest)))
}
