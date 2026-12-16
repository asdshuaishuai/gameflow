package agent

import (
	"context"
	"time"

	"gameflow/internal/acpclient/domain"
)

// permissionBroker 处理 session/request_permission 的裁决（docs/02 §3.3 D4）。
//
// 安全默认（docs/00 P5）：没有注入 handler 时一律"取消"，绝不自动允许。
// 超时同样按取消处理，不按允许处理。
type permissionBroker struct {
	handler domain.PermissionHandler
	timeout time.Duration
}

func (b *permissionBroker) decide(ctx context.Context, cancel <-chan struct{}, req domain.PermissionRequest) domain.PermissionDecision {
	// 默认拒绝：没有策略就是取消（agent 侧看到 reject/cancelled）。
	if b.handler == nil {
		return domain.PermissionDecision{Allowed: false}
	}

	type result struct {
		d   domain.PermissionDecision
		err error
	}
	done := make(chan result, 1)
	go func() {
		d, err := b.handler(ctx, req)
		done <- result{d: d, err: err}
	}()

	var timeout <-chan time.Time
	if b.timeout > 0 {
		t := time.NewTimer(b.timeout)
		defer t.Stop()
		timeout = t.C
	}

	select {
	case r := <-done:
		if r.err != nil {
			return domain.PermissionDecision{Allowed: false}
		}
		return r.d
	case <-timeout:
		return domain.PermissionDecision{Allowed: false}
	case <-cancel:
		return domain.PermissionDecision{Allowed: false}
	case <-ctx.Done():
		return domain.PermissionDecision{Allowed: false}
	}
}
