package workflow

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"gameflow/internal/projectstore"
)

// StageDocID 返回阶段文档的磁盘路径（docs/06：gameflow/stages/01.json … 10.json）。
func StageDocID(id int) projectstore.DocID {
	return projectstore.DocID(fmt.Sprintf("gameflow/stages/%02d.json", id))
}

// Load 从磁盘读取一个阶段。
func Load(s *projectstore.Store, id int) (*Stage, error) {
	return projectstore.ReadDoc[*Stage](s, StageDocID(id))
}

// Save 把阶段写回磁盘。
//
// requestId 是幂等键；expected 是乐观并发期望（nil 表示不校验）。
// 状态机的内存变更与磁盘写入都必须经这里，才不会出现"内存已变、磁盘没变"。
func Save(ctx context.Context, s *projectstore.Store, st *Stage,
	requestID projectstore.RequestID, expected *int64,
) (projectstore.Outcome[*Stage], error) {
	// 幂等哈希基于除 revision 外的内容：同一份目标状态重复提交应命中重放。
	probe := *st
	probe.RevisionValue = 0
	payload, err := json.Marshal(probe)
	if err != nil {
		return projectstore.Outcome[*Stage]{}, err
	}
	sum := sha256.Sum256(payload)
	hash := "sha256:" + hex.EncodeToString(sum[:])

	return projectstore.Write(ctx, s, projectstore.WriteInput{
		DocID:            StageDocID(st.ID),
		RequestID:        requestID,
		InputHash:        hash,
		ExpectedRevision: expected,
	}, NewStage(st.ID, st.Name), func(next *Stage) error {
		rev := next.RevisionValue
		*next = *st
		next.RevisionValue = rev // revision 由 store 分配
		return nil
	})
}

// ApplyAndSave 是"应用事件并落盘"的组合操作，供 Core 的命令层直接调用。
//
// 顺序：读 → 应用（内存）→ 若已应用则写盘（带 expectedRevision）。
// 写盘失败时内存修改不会外泄（Stage 是本次调用内的副本）。
func ApplyAndSave(ctx context.Context, s *projectstore.Store, id int, ev Event, in Input,
	requestID projectstore.RequestID,
) (Result, *Stage, error) {
	st, err := Load(s, id)
	if err != nil {
		return Result{}, nil, err
	}
	expected := st.RevisionValue
	res := Apply(st, ev, in)
	if !res.Applied {
		return res, st, nil
	}

	out, err := Save(ctx, s, st, requestID, &expected)
	if err != nil {
		return res, nil, err
	}
	if out.Status != projectstore.StatusOK {
		return res, nil, fmt.Errorf("保存阶段失败: %s", out.Status)
	}
	return res, out.Doc, nil
}
