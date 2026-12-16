package mcpserver

import (
	"regexp"
	"sort"
	"strings"
	"testing"
)

// TestAgentsMDListsAllRealTools 是重要守护：
// AGENTS.md 里提到的工具必须与真实注册的工具一致。
//
// 为什么重要：这份文件随项目分发、agent 会直接读它。
// 如果它列了一个不存在的工具，agent 会调用失败；
// 如果它漏了一个工具，agent 不知道能用它（比如漏了 diagnose 就会白白卡住）。
func TestAgentsMDListsAllRealTools(t *testing.T) {
	// 真实注册的工具清单（与 NewServer 里 AddTool 的名字一致）
	real := []string{
		"gameflow_stage_get",
		"gameflow_project_status",
		"gameflow_artifact_read",
		"gameflow_gate_run",
		"gameflow_stage_diagnose",
		"gameflow_session_status",
		"gameflow_review_submit",
		"gameflow_vision_submit",
		"gameflow_signoff_request",
		"gameflow_vision_sheet",
		"gameflow_vision_render_svg",
		"gameflow_canvas_get",
		"gameflow_canvas_upsert_node",
		"gameflow_canvas_check",
	}

	for _, name := range real {
		if !strings.Contains(AgentsMD, name) {
			t.Errorf("AGENTS.md 未提及已注册的工具 %q（agent 将不知道能用它）", name)
		}
	}

	// 反向：AGENTS.md 里出现的 gameflow_* 名字必须都是真实存在的
	re := regexp.MustCompile(`gameflow_[a-z_]+`)
	found := map[string]bool{}
	for _, m := range re.FindAllString(AgentsMD, -1) {
		found[m] = true
	}
	realSet := map[string]bool{}
	for _, n := range real {
		realSet[n] = true
	}
	var extra []string
	for name := range found {
		if !realSet[name] {
			extra = append(extra, name)
		}
	}
	sort.Strings(extra)
	if len(extra) > 0 {
		t.Errorf("AGENTS.md 提到了不存在的工具：%v（agent 会调用失败）", extra)
	}
}

// TestAgentsMDStatesHardRules 验证硬规则必须有明文：
// 不能自签、结论必须结构化、不能改状态文件、门禁独立判定。
//
// 这四条如果没写清楚，agent 一定会做错——它们是"违反即破坏系统"的规则。
func TestAgentsMDStatesHardRules(t *testing.T) {
	rules := []struct {
		name string
		want string
	}{
		{"不能自签", "你不能签署"},
		{"结论必须结构化", "不会被识别"},
		{"不能改状态文件", "不要碰编排器的文件"},
		{"门禁独立判定", "门禁是独立判定的"},
		{"L2 缺卡是 error", "缺评分卡会判 error"},
		{"先自检", "写完先自检"},
		// 工具缺失是真实踩过三次坑的场景（没传 / 传错 / 相对路径），
		// agent 必须知道此时该停下报告，而不是用通用工具瞎折腾。
		{"工具缺失时停止", "工具可用"},
		{"工具缺失不要绕过", "不要用通用工具"},
	}
	for _, r := range rules {
		if !strings.Contains(AgentsMD, r.want) {
			t.Errorf("AGENTS.md 缺少硬规则「%s」（应含 %q）", r.name, r.want)
		}
	}
}

// TestAgentsMDExplainsFourLayers 验证门禁四层有说明（agent 理解了层次才不会误判）。
func TestAgentsMDExplainsFourLayers(t *testing.T) {
	for _, layer := range []string{"L0", "L1", "L2", "L3"} {
		if !strings.Contains(AgentsMD, layer) {
			t.Errorf("AGENTS.md 应说明门禁 %s 层", layer)
		}
	}
}

// TestAgentsMDHasTroubleshooting 验证"卡住了怎么办"有可执行指引。
func TestAgentsMDHasTroubleshooting(t *testing.T) {
	if !strings.Contains(AgentsMD, "卡住了怎么办") {
		t.Error("AGENTS.md 应有排障指引")
	}
	if !strings.Contains(AgentsMD, "gameflow_stage_diagnose") {
		t.Error("排障指引应指向 diagnose 工具")
	}
}
