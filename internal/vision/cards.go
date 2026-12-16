package vision

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"gameflow/internal/projectstore"
)

// cardDoc 是评分卡在磁盘上的形态（与 mcpserver 写入的结构一致）。
type cardDoc struct {
	Scorecard
	RevisionValue int64 `json:"revision"`
}

func (d *cardDoc) SchemaVersion() int64 { return d.Scorecard.SchemaVersionValue() }
func (d *cardDoc) Revision() int64      { return d.RevisionValue }
func (d *cardDoc) SetRevision(v int64)  { d.RevisionValue = v }

// LoadCard 读取某阶段某个 L2 检查的评分卡；不存在返回 os.ErrNotExist。
func LoadCard(root string, stage int, checkID string) (*Scorecard, error) {
	full := filepath.Join(root, filepath.FromSlash(string(DocID(stage, checkID))))
	b, err := os.ReadFile(full)
	if err != nil {
		return nil, err
	}
	var doc cardDoc
	if err := json.Unmarshal(b, &doc); err != nil {
		return nil, fmt.Errorf("vision: 解析评分卡 %s: %w", checkID, err)
	}
	card := doc.Scorecard
	if card.CheckID == "" {
		card.CheckID = checkID
	}
	return &card, nil
}

// LoadCards 批量读取某阶段声明的 L2 检查评分卡（缺失的记为 nil）。
func LoadCards(root string, stage int, checkIDs []string) map[string]*Scorecard {
	out := make(map[string]*Scorecard, len(checkIDs))
	for _, id := range checkIDs {
		if c, err := LoadCard(root, stage, id); err == nil {
			out[id] = c
		}
	}
	return out
}

// SaveCard 校验并落盘一张评分卡（Core 的人工兜底路径与 MCP 工具共用）。
//
// by 记录提交者（"agent" / "human:<name>"），这是可审计性的一部分：
// 视觉结论由谁给出，事后必须能查。
func SaveCard(ctx context.Context, store *projectstore.Store, root string,
	card *Scorecard, requestID projectstore.RequestID) (string, error) {

	if card == nil {
		return "", fmt.Errorf("vision: 缺少评分卡")
	}
	if card.SchemaVersion == 0 {
		card.SchemaVersion = 1
	}
	if card.EvaluatedAt == "" {
		card.EvaluatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	if err := Validate(card); err != nil {
		return "", err
	}

	docID := DocID(card.Stage, card.CheckID)
	out, err := projectstore.Write(ctx, store, projectstore.WriteInput{
		DocID:     docID,
		RequestID: requestID,
		InputHash: fmt.Sprintf("vision:%d:%s:%s:%s", card.Stage, card.CheckID, card.Verdict, card.SubmittedBy),
	}, &cardDoc{Scorecard: Scorecard{SchemaVersion: 1, Stage: card.Stage, CheckID: card.CheckID}},
		func(next *cardDoc) error {
			rev := next.RevisionValue
			next.Scorecard = *card
			next.RevisionValue = rev
			return nil
		})
	if err != nil {
		return "", err
	}
	if out.Status != projectstore.StatusOK {
		return "", fmt.Errorf("vision: 写评分卡失败: %s", out.Status)
	}
	return string(docID), nil
}
