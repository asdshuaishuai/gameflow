package gate

import (
	"context"
	"strings"
)

// EngineCheck 是一条由 EngineAdapter 提供的检查（docs/03 §3.3 的"阶段 9–10 的引擎相关检查"）。
//
// 关键：门禁只依赖 engine.EngineAdapter 的能力矩阵与统一结果，
// **不 import 任何引擎 SDK**（docs/02 §4.4 的铁律）。
type EngineCheck struct {
	// ID 是检查项 id，如 engine.build。
	ID       string
	Title    string
	Severity Severity
	// Run 由调用方注入（Core 用适配器实现），gate 包不依赖具体引擎。
	Run func(ctx context.Context, root string) CheckResult
}

// EngineChecks 把一组引擎检查包装成 Spec 兼容的执行函数。
//
// 用法：Core 拿到某引擎的适配器后，构造这些检查并注册进门禁清单。
func EngineChecks(ec ...EngineCheck) []Spec {
	out := make([]Spec, 0, len(ec))
	for _, c := range ec {
		run := c.Run
		out = append(out, Spec{
			ID: c.ID, Layer: 1, Title: c.Title, Severity: c.Severity,
			Kind: KindEngineCheck,
			// 把具体实现塞进闭包，Spec 保持纯数据形态
			engineRun: run,
		})
	}
	return out
}

// KindEngineCheck 是"由引擎适配器提供的检查"的类型标记。
const KindEngineCheck Kind = "engine.check"

// engineCheck 执行引擎检查。
func engineCheck(ctx context.Context, cc *CheckContext) (string, string, []Evidence) {
	if cc.Spec.engineRun == nil {
		return StatusError, "引擎检查未注册实现", nil
	}
	res := cc.Spec.engineRun(ctx, cc.Root)
	return res.Status, res.Detail, res.Evidence
}

// 辅助：把适配器的诊断转成检查结果。
func diagStatus(diags []struct {
	Severity string
	Message  string
}) (string, string) {
	var errs []string
	for _, d := range diags {
		if d.Severity == "error" {
			errs = append(errs, d.Message)
		}
	}
	if len(errs) > 0 {
		return StatusFail, strings.Join(errs, "；")
	}
	return StatusPass, "工程文件齐备"
}
