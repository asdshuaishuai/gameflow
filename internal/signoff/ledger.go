// Package signoff 维护签署账本（docs/03 §6.5、docs/06 §3.5）。
//
// 账本是 **append-only** 的 JSONL：签署、撤销、重开、重新确认都只追加，
// 绝不改写历史。谁是"当前有效签署"由按序回放推导，而不是就地改状态。
package signoff

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// 记录类型（docs/03 §2.3 的 signoff.* 事件家族）。
const (
	TypeSigned      = "signed"
	TypeRevoked     = "revoked"
	TypeReopened    = "reopened"
	TypeReconfirmed = "reconfirmed"
)

// 撤销原因：只允许两个值（docs/06 §3.5）。
const (
	ReasonUpstreamChanged = "upstream_changed"
	ReasonIntegrityFailed = "integrity_check_failed"
)

// Record 是账本里的一行。
type Record struct {
	Type                 string   `json:"type"`
	At                   string   `json:"at"`
	By                   string   `json:"by,omitempty"`
	GateRevision         int64    `json:"gateRevision,omitempty"`
	BaselineHash         string   `json:"baselineHash,omitempty"`
	AcknowledgedWarnings []string `json:"acknowledgedWarnings,omitempty"`
	Comment              string   `json:"comment,omitempty"`
	Reason               string   `json:"reason,omitempty"`
	Upstream             int      `json:"upstream,omitempty"`
	Detail               string   `json:"detail,omitempty"`
	PreviousSignedAt     string   `json:"previousSignedAt,omitempty"`
}

// Ledger 是某项目的签署账本。
type Ledger struct {
	root string
	mu   sync.Mutex
}

// Open 打开（或初始化）账本。root 是项目根。
func Open(root string) *Ledger {
	return &Ledger{root: root}
}

func (l *Ledger) path(stage int) (string, error) {
	if stage < 1 || stage > 10 {
		return "", fmt.Errorf("signoff: stage 必须在 1..10，实际 %d", stage)
	}
	dir := filepath.Join(l.root, "gameflow", "signoffs")
	return filepath.Join(dir, fmt.Sprintf("%d.jsonl", stage)), nil
}

// Validate 校验一条记录是否合法。At 为空时会被填成当前时间。
func Validate(rec *Record) error {
	if rec == nil {
		return errors.New("signoff: 空记录")
	}
	if rec.At == "" {
		rec.At = time.Now().UTC().Format(time.RFC3339)
	} else if _, err := time.Parse(time.RFC3339, rec.At); err != nil {
		return fmt.Errorf("signoff: at 不是 RFC3339: %w", err)
	}

	switch rec.Type {
	case TypeSigned:
		if rec.By == "" {
			return errors.New("signoff: signed 缺少签署者")
		}
		if rec.GateRevision <= 0 {
			return errors.New("signoff: signed 缺少 gateRevision")
		}
		if rec.BaselineHash == "" {
			return errors.New("signoff: signed 缺少 baselineHash")
		}
	case TypeReconfirmed:
		if rec.By == "" {
			return errors.New("signoff: reconfirmed 缺少确认者")
		}
		if rec.GateRevision <= 0 {
			return errors.New("signoff: reconfirmed 缺少 gateRevision")
		}
	case TypeReopened:
		if rec.By == "" {
			return errors.New("signoff: reopened 缺少操作者")
		}
	case TypeRevoked:
		switch rec.Reason {
		case ReasonUpstreamChanged:
			if rec.Upstream < 1 || rec.Upstream > 10 {
				return errors.New("signoff: upstream_changed 必须带合法的 upstream 阶段号")
			}
		case ReasonIntegrityFailed:
			if strings.TrimSpace(rec.Detail) == "" {
				return errors.New("signoff: integrity_check_failed 必须带 detail")
			}
		default:
			return fmt.Errorf("signoff: 非法撤销原因 %q（只允许 %s / %s）",
				rec.Reason, ReasonUpstreamChanged, ReasonIntegrityFailed)
		}
	default:
		return fmt.Errorf("signoff: 非法记录类型 %q", rec.Type)
	}
	return nil
}

// Append 追加一条记录并 fsync（先校验，校验失败不落盘）。
func (l *Ledger) Append(stage int, rec Record) (Record, error) {
	if err := Validate(&rec); err != nil {
		return Record{}, err
	}
	p, err := l.path(stage)
	if err != nil {
		return Record{}, err
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return Record{}, fmt.Errorf("signoff: 创建目录: %w", err)
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return Record{}, fmt.Errorf("signoff: 打开账本: %w", err)
	}
	defer f.Close()

	b, err := json.Marshal(rec)
	if err != nil {
		return Record{}, err
	}
	b = append(b, '\n')
	if _, err := f.Write(b); err != nil {
		return Record{}, fmt.Errorf("signoff: 追加记录: %w", err)
	}
	if err := f.Sync(); err != nil {
		return Record{}, fmt.Errorf("signoff: fsync 账本: %w", err)
	}
	return rec, nil
}

// Read 读取某阶段的全部记录。
func (l *Ledger) Read(stage int) ([]Record, error) {
	p, err := l.path(stage)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("signoff: 打开账本: %w", err)
	}
	defer f.Close()

	var out []Record
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var rec Record
		if err := json.Unmarshal(line, &rec); err != nil {
			// 崩溃可能留下半行；跳过坏行但不影响已提交记录。
			continue
		}
		out = append(out, rec)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("signoff: 读取账本: %w", err)
	}
	return out, nil
}

// Effective 按序回放账本，返回"当前是否有有效签署"以及最后一次 signed 记录。
//
// 规则：signed → 有效；revoked / reopened → 无效；reconfirmed → 仍有效（只是
// 门禁重跑后的重新确认，不改若签署本身）。
func (l *Ledger) Effective(stage int) (bool, *Record, error) {
	records, err := l.Read(stage)
	if err != nil {
		return false, nil, err
	}
	signed := false
	var last *Record
	for i := range records {
		rec := records[i]
		switch rec.Type {
		case TypeSigned:
			signed = true
			r := rec
			last = &r
		case TypeRevoked, TypeReopened:
			signed = false
		case TypeReconfirmed:
			// 有效签署保持有效，但更新到最近一次确认的门禁修订号。
			if last != nil && rec.GateRevision > 0 {
				r := *last
				r.GateRevision = rec.GateRevision
				r.At = rec.At
				last = &r
			}
		}
	}
	return signed, last, nil
}
