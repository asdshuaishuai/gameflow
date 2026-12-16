package signoff

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Request 是一次"产出就绪、请求人工签署"的记录。
//
// 它**不是**签署本身：签署只能由人在 T12 完成。请求记录的作用是
// 把"agent 认为可以了"这件事留下痕迹，供 UI 通知与事后审计。
type Request struct {
	Stage        int      `json:"stage"`
	At           string   `json:"at"`
	By           string   `json:"by"` // agent
	Summary      string   `json:"summary,omitempty"`
	GateRevision int64    `json:"gateRevision,omitempty"`
	Warnings     []string `json:"warnings,omitempty"`
}

// RequestsPath 返回某阶段签署请求日志的路径（相对项目根）。
func RequestsPath(stage int) string {
	return fmt.Sprintf("gameflow/signoffs/%d.requests.jsonl", stage)
}

// AppendRequest 追加一条签署请求记录（append-only、fsync）。
func AppendRequest(root string, rec Request) (string, error) {
	if rec.Stage < 1 || rec.Stage > 10 {
		return "", fmt.Errorf("signoff: stage 必须在 1..10，实际 %d", rec.Stage)
	}
	if rec.At == "" {
		rec.At = time.Now().UTC().Format(time.RFC3339)
	}
	if _, err := time.Parse(time.RFC3339, rec.At); err != nil {
		return "", fmt.Errorf("signoff: at 不是 RFC3339: %w", err)
	}
	if rec.By == "" {
		rec.By = "agent"
	}

	rel := RequestsPath(rec.Stage)
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return "", err
	}
	b, err := json.Marshal(rec)
	if err != nil {
		return "", err
	}
	b = append(b, '\n')

	f, err := os.OpenFile(full, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if _, err := f.Write(b); err != nil {
		return "", err
	}
	if err := f.Sync(); err != nil {
		return "", err
	}
	return rel, nil
}

// ReadRequests 读取某阶段的签署请求记录。
func ReadRequests(root string, stage int) ([]Request, error) {
	full := filepath.Join(root, filepath.FromSlash(RequestsPath(stage)))
	f, err := os.Open(full)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var out []Request
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var rec Request
		if json.Unmarshal(line, &rec) != nil {
			continue // 崩溃留下的半行跳过
		}
		out = append(out, rec)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// PendingRequest 返回最近一次"仍在等待人签署"的请求。
//
// 判定：请求的 gateRevision 不早于当前签署对应的 gateRevision，且该阶段尚无
// 更晚的有效签署。调用方只需关心"有没有人请我签字"。
func PendingRequest(root string, stage int, currentGateRevision int64) *Request {
	reqs, err := ReadRequests(root, stage)
	if err != nil || len(reqs) == 0 {
		return nil
	}
	for i := len(reqs) - 1; i >= 0; i-- {
		r := reqs[i]
		if currentGateRevision > 0 && r.GateRevision > 0 && r.GateRevision < currentGateRevision {
			continue // 请求基于旧门禁，已过期
		}
		return &r
	}
	return nil
}

// HasRequestAt 判断是否已就当前门禁版本请求过签署（避免重复通知）。
func HasRequestAt(root string, stage int, gateRevision int64) bool {
	reqs, err := ReadRequests(root, stage)
	if err != nil {
		return false
	}
	for _, r := range reqs {
		if r.GateRevision == gateRevision {
			return true
		}
	}
	return false
}
