import {
  ackAll,
  ackNotification,
  addNotification,
  autoDismissMs,
  centerItems,
  goesToCenter,
  notificationFromEvent,
  pendingActionCount,
  pendingNoticeCount,
  pruneExpired,
  showsStatusDot,
  stageBadges,
  type Notification,
} from "./notifications";

const mk = (over: Partial<Notification> = {}): Notification => ({
  id: "n1", level: "info", title: "t", at: 1000, ...over,
});

describe("四级通知行为", () => {
  it("只有 info 自动消失（4s）", () => {
    expect(autoDismissMs("info")).toBe(4000);
    expect(autoDismissMs("notice")).toBe(0);
    expect(autoDismissMs("action")).toBe(0);
    expect(autoDismissMs("error")).toBe(0);
  });

  it("只有 action 与 error 进通知中心", () => {
    expect(goesToCenter("action")).toBe(true);
    expect(goesToCenter("error")).toBe(true);
    expect(goesToCenter("notice")).toBe(false);
    expect(goesToCenter("info")).toBe(false);
  });

  it("只有未确认的 action 让状态栏亮琥珀点", () => {
    expect(showsStatusDot([mk({ level: "action" })])).toBe(true);
    expect(showsStatusDot([mk({ level: "action", acked: true })])).toBe(false);
    expect(showsStatusDot([mk({ level: "error" })])).toBe(false);
  });
});

describe("计数", () => {
  it("分别统计 action 与 notice 的未确认数", () => {
    const list = [
      mk({ id: "a", level: "action" }),
      mk({ id: "b", level: "action", acked: true }),
      mk({ id: "c", level: "notice" }),
      mk({ id: "d", level: "info" }),
    ];
    expect(pendingActionCount(list)).toBe(1);
    expect(pendingNoticeCount(list)).toBe(1);
  });
});

describe("通知中心排序", () => {
  it("未确认在前，同类按时间倒序", () => {
    const list = [
      mk({ id: "old-acked", level: "action", at: 3000, acked: true }),
      mk({ id: "new-unacked", level: "action", at: 1000 }),
      mk({ id: "old-unacked", level: "error", at: 500 }),
      mk({ id: "ignored-info", level: "info", at: 9000 }),
    ];
    const items = centerItems(list).map((n) => n.id);
    expect(items).toEqual(["new-unacked", "old-unacked", "old-acked"]);
    expect(items).not.toContain("ignored-info");
  });
});

describe("阶段角标", () => {
  it("只统计未确认的 action 且按阶段聚合", () => {
    const list = [
      mk({ id: "1", level: "action", stageId: 4 }),
      mk({ id: "2", level: "action", stageId: 4 }),
      mk({ id: "3", level: "action", stageId: 5, acked: true }),
      mk({ id: "4", level: "info", stageId: 6 }),
    ];
    expect(stageBadges(list)).toEqual({ 4: 2 });
  });
});

describe("增删与确认", () => {
  it("同 id 替换而不是重复", () => {
    const list = addNotification([mk({ id: "x", title: "old" })], mk({ id: "x", title: "new" }));
    expect(list).toHaveLength(1);
    expect(list[0]!.title).toBe("new");
  });

  it("新通知在最前", () => {
    const list = addNotification([mk({ id: "old" })], mk({ id: "new" }));
    expect(list[0]!.id).toBe("new");
  });

  it("确认单条与全部", () => {
    const list = [mk({ id: "a" }), mk({ id: "b" })];
    expect(ackNotification(list, "a")[0]!.acked).toBe(true);
    expect(ackAll(list).every((n) => n.acked)).toBe(true);
  });

  it("不修改入参（不可变更新）", () => {
    const list = [mk({ id: "a" })];
    addNotification(list, mk({ id: "b" }));
    ackAll(list);
    expect(list[0]!.acked).toBeUndefined();
    expect(list).toHaveLength(1);
  });

  it("超过上限时丢弃最旧的", () => {
    let list: Notification[] = [];
    for (let i = 0; i < 5; i++) list = addNotification(list, mk({ id: `n${i}` }), 3);
    expect(list).toHaveLength(3);
    expect(list[0]!.id).toBe("n4");
  });
});

describe("过期清理", () => {
  it("info 超 4s 被清掉，其余保留", () => {
    const list = [
      mk({ id: "i", level: "info", at: 1000 }),
      mk({ id: "n", level: "notice", at: 1000 }),
      mk({ id: "a", level: "action", at: 1000 }),
    ];
    const kept = pruneExpired(list, 6000).map((n) => n.id);
    expect(kept).toEqual(["n", "a"]);
  });

  it("info 未到 4s 时保留", () => {
    expect(pruneExpired([mk({ level: "info", at: 1000 })], 4000)).toHaveLength(1);
  });
});

describe("从 Core 事件推导通知", () => {
  it("签署成功是 info", () => {
    const n = notificationFromEvent({ type: "signoff.signed", stageId: 3 });
    expect(n?.level).toBe("info");
  });

  it("门禁未通过是 notice（带阻塞项）", () => {
    const n = notificationFromEvent({
      type: "gate.reported", stageId: 4, overall: "fail", blocking: ["s4.attr.parse"],
    });
    expect(n?.level).toBe("notice");
    expect(n?.detail).toContain("s4.attr.parse");
  });

  it("审查通过是 action（要人签署）", () => {
    const n = notificationFromEvent({ type: "review.completed", stageId: 4, verdict: "pass" });
    expect(n?.level).toBe("action");
    expect(n?.actionLabel).toBe("去签署");
  });

  it("审查未通过只是 notice（会自动返工）", () => {
    const n = notificationFromEvent({ type: "review.completed", stageId: 4, verdict: "fail" });
    expect(n?.level).toBe("notice");
  });

  it("权限请求是 action", () => {
    const n = notificationFromEvent({ type: "agent.permission", stageId: 2 });
    expect(n?.level).toBe("action");
  });

  it("agent 断开与门禁异常是 error", () => {
    expect(notificationFromEvent({ type: "agent.disconnected", stageId: 1 })?.level).toBe("error");
    expect(notificationFromEvent({ type: "gate.error", stageId: 1, message: "x" })?.level).toBe("error");
  });

  it("里程碑停在需签署是 action，其它原因不是", () => {
    const a = notificationFromEvent({ type: "milestone.stopped", reason: "needs_signoff" });
    expect(a?.level).toBe("action");
    const b = notificationFromEvent({ type: "milestone.stopped", reason: "budget_exhausted" });
    expect(b?.level).toBe("notice");
  });

  it("无关事件返回 null（不产生噪音）", () => {
    expect(notificationFromEvent({ type: "agent.event" })).toBeNull();
    expect(notificationFromEvent({ type: "stage.transition" })).toBeNull();
  });
});

describe("signoff.requested（agent 请求签署）", () => {
  it("是 action 级（轮到你了），带阶段与跳转标签", () => {
    const n = notificationFromEvent({ type: "signoff.requested", stageId: 5 });
    expect(n?.level).toBe("action");
    expect(n?.stageId).toBe(5);
    expect(n?.actionLabel).toBe("去核对");
    expect(n?.title).toContain("请求你签署");
  });
});
