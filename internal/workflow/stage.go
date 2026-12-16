// Package workflow 实现阶段状态机（docs/03 §2）。
//
// 它是整个产品"能不能往下走"的唯一判定处：
//   - 7 个状态 + 3 个叠加标记（stale / paused / needsHuman）
//   - 19 条转移，穷举且互斥；未列出的组合一律拒绝
//   - 每次成功转移写一条 stage.transition；被拒绝写 stage.transition.rejected
//   - signed 只能由 T12 产生（且必须满足 canSign 五条件）
package workflow

// Status 是阶段状态（docs/03 §2.1）。
type Status string

const (
	StatusIdle      Status = "idle"
	StatusRunning   Status = "running"
	StatusGatable   Status = "gatable"
	StatusReviewing Status = "reviewing"
	StatusSignable  Status = "signable"
	StatusSigned    Status = "signed"
	StatusHalted    Status = "halted"
)

// Valid 判断是否是已知状态。
func (s Status) Valid() bool {
	switch s {
	case StatusIdle, StatusRunning, StatusGatable, StatusReviewing, StatusSignable, StatusSigned, StatusHalted:
		return true
	}
	return false
}

// AllStatuses 按文档顺序列出全部状态（测试与 UI 共用）。
func AllStatuses() []Status {
	return []Status{StatusIdle, StatusRunning, StatusGatable, StatusReviewing, StatusSignable, StatusSigned, StatusHalted}
}

// Flags 是叠加标记（独立于状态，仅这三个）。
type Flags struct {
	Stale      bool `json:"stale"`
	Paused     bool `json:"paused"`
	NeedsHuman bool `json:"needsHuman"`
}

// SessionRef 是会话映射。
type SessionRef struct {
	Agent           string `json:"agent"`
	NativeSessionID string `json:"nativeSessionId"`
}

// Sessions 是阶段的三类会话。
type Sessions struct {
	Producer *SessionRef `json:"producer,omitempty"`
	Reviewer *SessionRef `json:"reviewer,omitempty"`
	Vision   *SessionRef `json:"vision,omitempty"`
}

// RoundCounts 是轮次计数。
type RoundCounts struct {
	Production int `json:"production"`
	Review     int `json:"review"`
}

// GateRef 指向最近一次门禁报告。
type GateRef struct {
	Revision int64  `json:"revision"`
	Overall  string `json:"overall"` // pass | fail | not_applicable
	Path     string `json:"path"`
}

// ReviewRef 指向最近一次审查报告。
type ReviewRef struct {
	Round   int    `json:"round"`
	Verdict string `json:"verdict"` // pass | fail
	Path    string `json:"path"`
}

// Signoff 是签署记录（docs/06 §3.5）。
type Signoff struct {
	SignedAt      string   `json:"signedAt"`
	GateRevision  int64    `json:"gateRevision"`
	BaselineHash  string   `json:"baselineHash"`
	SignedBy      string   `json:"signedBy,omitempty"`
	WarningsAcked []string `json:"acknowledgedWarnings,omitempty"`
	// NeedsReconfirm 表示"签署仍有效，但门禁被重跑过，人应重新确认"。
	//
	// docs/03 §3.6 G10：产出内容变化才撤销签署（T17）；
	// 单纯重跑检查不撤销，但要让人知道"验收依据更新了"。
	// UI 应据此提示，签核记录里会有 reconfirmed 条目。
	NeedsReconfirm bool `json:"needsReconfirm,omitempty"`
}

// Usage 是阶段用量。
type Usage struct {
	InputTokens  int64    `json:"inputTokens"`
	OutputTokens int64    `json:"outputTokens"`
	CostUSD      *float64 `json:"costUsd"`
	RunMs        int64    `json:"runMs"`
}

// Stage 是 gameflow/stages/<n>.json 的类型化视图（docs/06 §3.2）。
//
// 字段名带 Value 后缀的那些是为了同时满足 projectstore.Document 接口
// （方法不能与字段同名），JSON 字段名仍与契约一致。
type Stage struct {
	SchemaVersionValue int64       `json:"schemaVersion"`
	ID                 int         `json:"id"`
	Name               string      `json:"name"`
	RevisionValue      int64       `json:"revision"`
	Status             Status      `json:"status"`
	Flags              Flags       `json:"flags"`
	Rounds             RoundCounts `json:"rounds"`
	Sessions           Sessions    `json:"sessions"`
	CurrentGate        *GateRef    `json:"currentGate"`
	CurrentReview      *ReviewRef  `json:"currentReview"`
	Signoff            *Signoff    `json:"signoff"`
	// HaltedReason 为 halted 的原因；docs/06 §3.2 示例允许 null，
	// 为了 JSON 干净用 omitempty（读的时候统一按空串处理）。
	HaltedReason string `json:"haltedReason,omitempty"`
	Usage        Usage  `json:"usage"`
	UpdatedAt    string `json:"updatedAt"`

	// Compile-time 用的字段（不落盘）：模板是否声明本阶段零门禁检查项。
	GateModeNone bool `json:"-"`
}

func (s *Stage) SchemaVersion() int64 { return s.SchemaVersionValue }
func (s *Stage) Revision() int64      { return s.RevisionValue }
func (s *Stage) SetRevision(r int64)  { s.RevisionValue = r }

// NewStage 构造一个全新阶段。
func NewStage(id int, name string) *Stage {
	return &Stage{
		SchemaVersionValue: 1,
		ID:                 id,
		Name:               name,
		Status:             StatusIdle,
	}
}
