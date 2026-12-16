// Package project 负责项目初始化与 gameflow.yaml（docs/06 §3.1）。
//
// 初始化做两件事：写配置文件、按十阶段模板创建阶段文档。它是"新项目向导"的
// 后端（docs/05 §10），也是让流程能从阶段 1 一路走起来的前提。
package project

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"gopkg.in/yaml.v3"

	"gameflow/internal/gate"
	"gameflow/internal/projectstore"
	"gameflow/internal/workflow"
)

// ConfigPath 是配置文件相对项目根的路径。
const ConfigPath = "gameflow.yaml"

// Config 是 gameflow.yaml 的 Go 视图（M1 只实现必要字段，其余按文档保留扩展位）。
type Config struct {
	SchemaVersion int `yaml:"schemaVersion"`
	Project       struct {
		Name   string `yaml:"name"`
		Engine struct {
			ID       string `yaml:"id"`       // phaser | melonjs | godot | flame
			Version  string `yaml:"version"`  // 精确版本，禁止 floating
			Template string `yaml:"template"` // web-phaser4 | web-melonjs | ...
			Support  string `yaml:"support"`  // priority | deferred
		} `yaml:"engine"`
		Template string `yaml:"template"`
		// Vision 是项目级视觉验收开关（docs/03 §6.4）。
		//
		// 它必须是**项目配置**而不是"当前有没有连图像能力的 agent"：
		// 门禁结论不能随运行期状态变化——同一份产出在不同上下文下
		// 判 pass/error，会让签署失去确定性与可比性（实测踩到过）。
		Vision VisionConfig `yaml:"vision"`
		// DisabledStages 是**新建项目时**声明的禁用阶段（docs/03 §8）。
		//
		// 只能通过 stageTemplate 预声明，模板产生首个 signed 后冻结——
		// 运行时不得增删（那是绕过验收的路径）。这里只存声明结果，
		// 冻结校验在项目侧（见 FrozenDisabledStages）。
		DisabledStages []int `yaml:"disabledStages,omitempty"`
	} `yaml:"project"`

	StageTemplate string `yaml:"stageTemplate"`

	// Roles 是角色 → agent 的绑定（docs/03 §4.2）。
	//
	// 默认 reviewer = producer，但规范建议交叉审查——
	// 同一个 agent 又产出又审查，等于自己给自己判分。
	// vision 必须绑定到声明了 promptCapabilities.image 的 agent，
	// 否则 L2 记 error 并阻止签署（G8）。
	Roles struct {
		Producer RoleBinding `yaml:"producer"`
		Reviewer RoleBinding `yaml:"reviewer"`
		Vision   RoleBinding `yaml:"vision"`
	} `yaml:"roles"`

	// CustomChecks 是项目追加的自定义检查项（docs/03 §8）。
	//
	// 规则：ID 必须以 `custom.` 开头，且不得与基线同名——
	// 同名即等于覆盖，会绕开"severity 不可配置"的保护。
	CustomChecks []gate.CustomSpec `yaml:"customChecks,omitempty"`

	Limits struct {
		MaxReviewRounds       int  `yaml:"maxReviewRounds"`
		AutoRunGateAfterAgent bool `yaml:"autoRunGateAfterAgent"` // 回合结束自动跑门禁
		PermissionTimeoutMS   int  `yaml:"permissionTimeoutMs"`
	} `yaml:"limits"`
}

// Default 返回一个可直接使用的默认配置（Phaser 4.x + 自动门禁）。
func boolPtr(b bool) *bool { return &b }

func Default(name string) *Config {
	c := &Config{SchemaVersion: 1, StageTemplate: "default"}
	c.Project.Name = name
	c.Project.Engine.ID = "phaser"
	c.Project.Engine.Version = "4.2.1"
	c.Project.Engine.Template = "web-phaser4"
	c.Project.Engine.Support = "priority"
	c.Project.Template = "default-2d-sprite"
	c.Limits.MaxReviewRounds = 3
	c.Limits.AutoRunGateAfterAgent = true
	c.Limits.PermissionTimeoutMS = 600000
	// 默认开启视觉验收：本项目定位为带 L2 视觉门禁的生产线，
	// 若项目确实不用视觉，显式配 project.vision.enabled=false。
	c.Project.Vision.Enabled = boolPtr(true)
	// 默认 reviewer = producer（docs/03 §4.2）；UI 会提示建议交叉审查。
	c.Roles.Producer.Agent = "claude"
	c.Roles.Reviewer.Agent = "" // 空 = 跟随 producer
	c.Roles.Vision.Agent = ""   // 空 = 由能力探测选图像 agent
	return c
}

// StageNames 是十阶段的默认名称（docs/03 §1.1）。
var StageNames = map[int]string{
	1:  "立项与类型选择",
	2:  "剧情与世界观",
	3:  "玩法设计",
	4:  "数值设计",
	5:  "关卡设计",
	6:  "人物设计",
	7:  "AI 素材生成",
	8:  "精灵图与视频抽帧",
	9:  "游戏骨架搭建",
	10: "Demo 集成验收",
}

// InitResult 是初始化的结果。
type InitResult struct {
	ProjectRoot string `json:"projectRoot"`
	ConfigPath  string `json:"configPath"`
	Created     []int  `json:"createdStages"`
	Existing    []int  `json:"existingStages"`
	// Files 记录被创建/跳过的非阶段文件（如 gameflow/AGENTS.md）。
	CreatedFiles []string `json:"createdFiles,omitempty"`
	SkippedFiles []string `json:"skippedFiles,omitempty"`
	Config       *Config  `json:"config"`
}

// Init 初始化一个项目：写 gameflow.yaml（若不存在），并补齐缺失的阶段文档。
//
// 幂等：已存在的配置与阶段不会被覆盖（重复初始化是安全的）。
// AgentsMDProvider 允许调用方注入 AGENTS.md 内容（避免 project 依赖 mcpserver）。
var AgentsMDProvider func() string

func Init(ctx context.Context, s *projectstore.Store, cfg *Config) (InitResult, error) {
	if cfg == nil {
		cfg = Default("未命名项目")
	}
	if cfg.SchemaVersion == 0 {
		cfg.SchemaVersion = 1
	}
	if cfg.Project.Engine.Version == "" {
		return InitResult{}, errors.New("project: engine.version 必填（禁止浮动版本）")
	}

	root := s.Root()
	if err := os.MkdirAll(root, 0o755); err != nil {
		return InitResult{}, err
	}

	cfgPath := filepath.Join(root, ConfigPath)
	res := InitResult{ProjectRoot: root, ConfigPath: ConfigPath, Config: cfg}

	// AGENTS.md：agent 契约说明，随项目分发（docs/06 §2）。
	// 存在则不覆盖——用户可能按自己团队调整过。
	if AgentsMDProvider != nil {
		agentsPath := filepath.Join(root, "gameflow", "AGENTS.md")
		if _, err := os.Stat(agentsPath); os.IsNotExist(err) {
			if err := os.MkdirAll(filepath.Dir(agentsPath), 0o755); err == nil {
				if werr := os.WriteFile(agentsPath, []byte(AgentsMDProvider()), 0o644); werr == nil {
					res.CreatedFiles = append(res.CreatedFiles, "gameflow/AGENTS.md")
				}
			}
		} else {
			res.SkippedFiles = append(res.SkippedFiles, "gameflow/AGENTS.md")
		}
	}

	// 配置：存在则不覆盖（保护用户手改）。
	if _, err := os.Stat(cfgPath); os.IsNotExist(err) {
		b, merr := yaml.Marshal(cfg)
		if merr != nil {
			return InitResult{}, fmt.Errorf("project: 序列化配置: %w", merr)
		}
		if werr := os.WriteFile(cfgPath, b, 0o644); werr != nil {
			return InitResult{}, fmt.Errorf("project: 写配置: %w", werr)
		}
	}

	// 阶段文档：缺哪个建哪个。
	for _, stage := range []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10} {
		if _, err := workflow.Load(s, stage); err == nil {
			res.Existing = append(res.Existing, stage)
			continue
		}
		st := workflow.NewStage(stage, StageNames[stage])
		st.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
		out, err := workflow.Save(ctx, s, st,
			projectstore.RequestID(fmt.Sprintf("init-stage-%d", stage)), nil)
		if err != nil {
			return InitResult{}, fmt.Errorf("project: 创建阶段 %d: %w", stage, err)
		}
		if out.Status != projectstore.StatusOK {
			return InitResult{}, fmt.Errorf("project: 创建阶段 %d 失败: %s", stage, out.Status)
		}
		res.Created = append(res.Created, stage)
	}
	return res, nil
}

// Load 读取项目配置；不存在时返回 Default 与 ok=false。
// VisionConfig 是视觉验收的项目级开关。
//
// 指针语义：nil = 配置文件里没有这一段（旧项目），此时按默认值（启用）处理，
// 向后兼容。显式写远离 enabled: false 才是真的关闭。
// RoleBinding 是"某角色用哪个 agent"的配置（docs/03 §4.2）。
type RoleBinding struct {
	Agent string `yaml:"agent,omitempty"`
	// Mode 是该 agent 的工作模式（如 default / plan），透传给 session 配置。
	Mode string `yaml:"mode,omitempty"`
}

// AgentForRole 返回某角色绑定的 agent id；未绑定时返回空串（由调用方回退）。
func (c *Config) AgentForRole(role string) string {
	if c == nil {
		return ""
	}
	switch role {
	case "producer":
		return c.Roles.Producer.Agent
	case "reviewer":
		// 规范：默认 reviewer = producer
		if r := c.Roles.Reviewer.Agent; r != "" {
			return r
		}
		return c.Roles.Producer.Agent
	case "vision":
		return c.Roles.Vision.Agent
	}
	return ""
}

// ReviewerSameAsProducer 报告审查者是否与产出者相同（UI 应提示交叉审查）。
func (c *Config) ReviewerSameAsProducer() bool {
	p := c.AgentForRole("producer")
	r := c.AgentForRole("reviewer")
	return p != "" && p == r
}

type VisionConfig struct {
	Enabled *bool `yaml:"enabled"`
}

// IsEnabled 返回视觉验收是否启用（缺省启用）。
func (v VisionConfig) IsEnabled() bool {
	if v.Enabled == nil {
		return true
	}
	return *v.Enabled
}

func Load(root string) (*Config, bool, error) {
	b, err := os.ReadFile(filepath.Join(root, ConfigPath))
	if errors.Is(err, os.ErrNotExist) {
		return Default("未命名项目"), false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var cfg Config
	if err := yaml.Unmarshal(b, &cfg); err != nil {
		return nil, false, fmt.Errorf("project: 解析 %s: %w", ConfigPath, err)
	}
	return &cfg, true, nil
}

// IsStageDisabled 报告某阶段是否被项目显式禁用（docs/03 §3.6 G9）。
//
// 禁用阶段在跨阶段验收中记为 n/a，不参与阻塞——
// 否则"禁用某阶段"与"阶段 10 要求全部上游 signed"会直接冲突，
// 导致项目永远无法完成最终验收。
func (c *Config) IsStageDisabled(stage int) bool {
	if c == nil {
		return false
	}
	for _, s := range c.Project.DisabledStages {
		if s == stage {
			return true
		}
	}
	return false
}

// Save 写回配置文件（gameflow.yaml）。
//
// 只用于**规范允许的可配置项**（docs/03 §8）。不可配置项（severity、
// 阶段集合、基线检查项启用状态）不通过这里改——它们不是配置，是模板资产。
//
// 调用方负责前置校验（例如 MAX_ROUNDS 只能在阶段未进 reviewing 前改）。
func Save(root string, cfg *Config) error {
	if cfg == nil {
		return errors.New("project: 配置为 nil")
	}
	b, err := yaml.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("project: 序列化配置: %w", err)
	}
	path := filepath.Join(root, ConfigPath)
	// 原子写：先写临时文件再 rename，避免半截 YAML 让项目永久损坏。
	tmp := path + ".tmp"
	if werr := os.WriteFile(tmp, b, 0o644); werr != nil {
		return fmt.Errorf("project: 写临时配置: %w", werr)
	}
	if rerr := os.Rename(tmp, path); rerr != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("project: 替换配置: %w", rerr)
	}
	return nil
}

// CanAdjustMaxReviewRounds 判断当前是否允许调整某阶段的审查轮次上限。
//
// docs/03 §8：`MAX_ROUNDS` 只能在**阶段未进入 reviewing 之前**调整。
// 进入 reviewing 后改上限会让"已经跑过的轮次"失去意义，
// 也会让"第几轮该升级人工"变得不可预期。
func CanAdjustMaxReviewRounds(st *workflow.Stage) error {
	if st == nil {
		return errors.New("阶段不存在")
	}
	switch st.Status {
	case workflow.StatusIdle, workflow.StatusRunning, workflow.StatusGatable, workflow.StatusHalted:
		return nil
	case workflow.StatusReviewing:
		return fmt.Errorf("阶段 %d 已进入 reviewing，不能再调整审查轮次上限"+
			"（会让已跑的轮次失去意义；docs/03 §8）", st.ID)
	case workflow.StatusSignable, workflow.StatusSigned:
		return fmt.Errorf("阶段 %d 已到 %s，调整审查轮次上限无意义", st.ID, st.Status)
	}
	return fmt.Errorf("阶段 %d 状态 %s 不允许调整轮次上限", st.ID, st.Status)
}

// TemplateFrozen 报告项目模板是否已冻结（docs/03 §8）。
//
// 冻结条件：**任一阶段已 signed**。此后阶段集合与禁用声明不得再变——
// 因为验收链已经依据当时的模板产生了历史，改模板会让"当时为什么通过"
// 无法解释，也会成为绕过验收的路径（禁用一个已签署阶段 = 抹掉它的证据）。
//
// 返回 (frozen, 第一个已签署阶段号)。
func TemplateFrozen(stages []*workflow.Stage) (bool, int) {
	for _, st := range stages {
		if st == nil {
			continue
		}
		if st.Status == workflow.StatusSigned {
			return true, st.ID
		}
	}
	return false, 0
}

// ValidateStageSetChange 校验"增删阶段"是否被允许。
//
// 规范（docs/03 §8）：阶段集合/禁用只能在新建项目时通过 stageTemplate 预声明；
// 模板产生首个 signed 后冻结，运行时不得增删阶段。
//
// 注意这不是"还没做的功能"，是**产品不变量**：
// 允许运行中删阶段 = 允许绕过已完成的验收。
func ValidateStageSetChange(stages []*workflow.Stage, adding bool) error {
	frozen, signed := TemplateFrozen(stages)
	if !frozen {
		return nil
	}
	action := "删除/禁用"
	if adding {
		action = "新增"
	}
	return fmt.Errorf("模板已冻结（阶段 %d 已签署），不能%s阶段"+
		"——阶段集合只能在新建项目时通过 stageTemplate 预声明（docs/03 §8）", signed, action)
}

// TemplateSummary 返回模板状态的简短描述（供状态输出与诊断）。
func TemplateSummary(cfg *Config, stages []*workflow.Stage) map[string]any {
	if cfg == nil {
		return map[string]any{"template": "unknown"}
	}
	frozen, signed := TemplateFrozen(stages)
	out := map[string]any{
		"template": cfg.StageTemplate,
		"frozen":   frozen,
	}
	if frozen {
		out["frozenAtStage"] = signed
	}
	if len(cfg.Project.DisabledStages) > 0 {
		out["disabledStages"] = cfg.Project.DisabledStages
	}
	return out
}
