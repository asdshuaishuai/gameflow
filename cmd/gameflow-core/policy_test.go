package main

import (
	"testing"

	"gameflow/internal/acpclient"
)

func TestPermissionPolicyReadOnly(t *testing.T) {
	b := newPermissionBroker(PolicyAllowReadOnly)
	read := acpclient.PermissionRequest{Title: "Read File", ToolCall: acpclient.ToolCallSnapshot{Kind: "read"},
		Options: []acpclient.PermissionOption{{ID: "a", Kind: "allow_once"}}}
	if d, ok := b.autoDecide(read); !ok || !d.Allowed {
		t.Fatalf("只读工具应自动允许: %+v ok=%v", d, ok)
	}
	write := acpclient.PermissionRequest{Title: "Edit", ToolCall: acpclient.ToolCallSnapshot{Kind: "edit"},
		Options: []acpclient.PermissionOption{{ID: "a", Kind: "allow_once"}}}
	if d, ok := b.autoDecide(write); !ok || d.Allowed {
		t.Fatalf("写操作不应自动允许: %+v ok=%v", d, ok)
	}

	ask := newPermissionBroker(PolicyAsk)
	if _, ok := ask.autoDecide(read); ok {
		t.Fatal("ask 策略不应自动裁决")
	}
}

// TestPermissionPolicyContract 验证契约内工具放行、任意写仍拒绝。
func TestPermissionPolicyContract(t *testing.T) {
	b := newPermissionBroker(PolicyAllowContract)
	allowOpt := []acpclient.PermissionOption{{ID: "a", Kind: "allow_once"}}

	// gameflow_* 工具：契约内写，放行
	review := acpclient.PermissionRequest{
		Title:    "gameflow: gameflow_review_submit",
		ToolCall: acpclient.ToolCallSnapshot{Kind: "execute", ID: "call_1"},
		Options:  allowOpt,
	}
	if d, ok := b.autoDecide(review); !ok || !d.Allowed {
		t.Fatalf("gameflow_* 工具应放行: %+v ok=%v", d, ok)
	}

	// 只读工具：放行
	read := acpclient.PermissionRequest{
		Title: "Read File", ToolCall: acpclient.ToolCallSnapshot{Kind: "read"}, Options: allowOpt,
	}
	if d, ok := b.autoDecide(read); !ok || !d.Allowed {
		t.Fatalf("只读应放行: %+v", d)
	}

	// 任意文件写 / shell：仍拒绝
	for _, req := range []acpclient.PermissionRequest{
		{Title: "Edit", ToolCall: acpclient.ToolCallSnapshot{Kind: "edit"}, Options: allowOpt},
		{Title: "Terminal", ToolCall: acpclient.ToolCallSnapshot{Kind: "execute"}, Options: allowOpt},
	} {
		if d, ok := b.autoDecide(req); !ok || d.Allowed {
			t.Fatalf("非契约写操作不应放行: %s -> %+v", req.Title, d)
		}
	}
}
