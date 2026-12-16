package workflow

import (
	"context"
	"fmt"

	"gameflow/internal/projectstore"
)

// Recheck 在"重跑受影响检查且全部通过"后做两件事：
//
//  1. 把 currentGate 指向这次新的报告（签署必须绑定最新证据）；
//  2. 若阶段带 stale 标记，清除它。
//
// 它不是一次状态转移（状态保持 signable），因此不进 §2.2 的转移表；docs/03 §5.4
// 明确："重跑检查后：若所有 blocking 检查仍 pass → 清除 stale，但签署仍需重新确认"。
//
// 前置条件（缺一不可，否则不做任何改动）：
//   - 阶段存在且状态为 signable
//   - 门禁结论为 pass
func Recheck(ctx context.Context, s *projectstore.Store, stageID int,
	gate GateRef, requestID projectstore.RequestID,
) (clearedStale bool, changed bool, st *Stage, err error) {
	st, lerr := Load(s, stageID)
	if lerr != nil {
		return false, false, nil, lerr
	}

	// G10（docs/03 §3.6）：已签署阶段重跑门禁 → gateRevision 变但内容未变，
	// **不撤销签署**，但要更新签署绑定的 gateRevision 并标记"需重新确认"。
	//
	// 判别依据是 baselineHash（内容指纹），不是 gateRevision：
	// 内容真变了由 T17（UpstreamChange）负责撤销，不走这里。
	if st.Status == StatusSigned && gate.Overall == "pass" && st.Signoff != nil {
		if st.Signoff.GateRevision == gate.Revision {
			return false, false, st, nil // 修订号未变，无需处理
		}
		next := cloneStage(st)
		next.CurrentGate = &GateRef{Revision: gate.Revision, Overall: gate.Overall, Path: gate.Path}
		next.Signoff.GateRevision = gate.Revision
		// 内容基线未变 → 签署依然有效，但人应重新确认（记录在账本，UI 提示）。
		next.Signoff.NeedsReconfirm = true

		expected := st.RevisionValue
		out, serr := Save(ctx, s, next, requestID, &expected)
		if serr != nil {
			return false, false, nil, serr
		}
		if out.Status != projectstore.StatusOK {
			return false, false, nil, fmt.Errorf("签署复核落盘失败: %s", out.Status)
		}
		// changed=true 表示"发生了需要上层记录 reconfirmed 的变更"
		return false, true, out.Doc, nil
	}

	if st.Status != StatusSignable || gate.Overall != "pass" {
		return false, false, st, nil
	}

	cleared := st.Flags.Stale
	next := st
	next.Flags.Stale = false
	next.CurrentGate = &GateRef{Revision: gate.Revision, Overall: gate.Overall, Path: gate.Path}

	expected := st.RevisionValue
	out, serr := Save(ctx, s, next, requestID, &expected)
	if serr != nil {
		return false, false, nil, serr
	}
	if out.Status != projectstore.StatusOK {
		return false, false, nil, fmt.Errorf("复核落盘失败: %s", out.Status)
	}
	return cleared, true, out.Doc, nil
}
