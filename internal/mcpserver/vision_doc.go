package mcpserver

import "gameflow/internal/vision"

// visionCardDoc 让评分卡能以 projectstore.Document 的形式落盘。
//
// 之所以包一层：vision.Scorecard 里没有 schemaVersion 的 int64/revision 语义，
// 而存储层需要"文档修订号"。JSON 仍是扁平结构，外部读者不受影响。
type visionCardDoc struct {
	SchemaVersionValue int64 `json:"schemaVersion"`
	RevisionValue      int64 `json:"revision"`
	vision.Scorecard
}

func (d *visionCardDoc) SchemaVersion() int64 { return d.SchemaVersionValue }
func (d *visionCardDoc) Revision() int64      { return d.RevisionValue }
func (d *visionCardDoc) SetRevision(v int64)  { d.RevisionValue = v }
