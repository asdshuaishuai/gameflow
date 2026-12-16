import { useEffect, useState } from "react";
import {
  ackAll,
  ackNotification,
  centerItems,
  pendingActionCount,
  pendingNoticeCount,
  showsStatusDot,
  type Notification,
} from "./notifications";

export interface ToastStackProps {
  items: Notification[];
  onAck: (id: string) => void;
  onJump?: (stageId: number) => void;
}

const LEVEL_LABEL: Record<Notification["level"], string> = {
  info: "信息",
  notice: "注意",
  action: "需处理",
  error: "错误",
};

/**
 * Toast 堆叠（右下角）。
 *
 * 按 docs/05 §9：info 自动消失（由上层 prune 处理），notice 需点击。
 * **不是模态框**——不遮挡交互、可堆叠、可忽略。
 */
export function ToastStack({ items, onAck, onJump }: ToastStackProps) {
  // 只显示 toast 类（info / notice），action 与 error 进通知中心
  const visible = items.filter((n) => n.level === "info" || n.level === "notice").slice(0, 4);
  if (visible.length === 0) return null;

  return (
    <div className="toasts" role="log" aria-label="通知">
      {visible.map((n) => (
        <div key={n.id} className={"toast toast--" + n.level} role="status">
          <span className="toast__badge">{LEVEL_LABEL[n.level]}</span>
          <span className="toast__title">{n.title}</span>
          {n.detail ? <span className="toast__detail">{n.detail}</span> : null}
          {n.stageId != null && onJump ? (
            <button type="button" className="toast__jump" onClick={() => onJump(n.stageId!)}>
              前往
            </button>
          ) : null}
          <button
            type="button"
            className="toast__close"
            aria-label="关闭通知"
            onClick={() => onAck(n.id)}
          >
            ×
          </button>
        </div>
      ))}
    </div>
  );
}

export interface NotificationBellProps {
  items: Notification[];
  onOpen: () => void;
}

/** 状态栏的通知铃铛（带计数与琥珀点）。 */
export function NotificationBell({ items, onOpen }: NotificationBellProps) {
  const actions = pendingActionCount(items);
  const notices = pendingNoticeCount(items);
  const total = actions + notices;
  return (
    <button
      type="button"
      className={"bell" + (showsStatusDot(items) ? " bell--urgent" : "")}
      onClick={onOpen}
      aria-label={`通知中心（${total} 条待处理）`}
    >
      <span aria-hidden>🔔</span>
      {total > 0 ? <span className="bell__count">{total}</span> : null}
    </button>
  );
}

export interface NotificationCenterPanelProps {
  items: Notification[];
  onAck: (id: string) => void;
  onAckAll: () => void;
  onJump?: (stageId: number) => void;
  onClose: () => void;
}

/** 通知中心面板（action + error，直到处理）。 */
export function NotificationCenterPanel({
  items,
  onAck,
  onAckAll,
  onJump,
  onClose,
}: NotificationCenterPanelProps) {
  const list = centerItems(items);
  return (
    <aside className="notifcenter" aria-label="通知中心">
      <header className="notifcenter__head">
        <h2>通知中心</h2>
        <button type="button" onClick={onAckAll}>
          全部已读
        </button>
        <button type="button" onClick={onClose} aria-label="关闭">
          ×
        </button>
      </header>
      {list.length === 0 ? (
        <p className="hint">没有需要处理的事项。</p>
      ) : (
        <ul className="notifcenter__list">
          {list.map((n) => (
            <li key={n.id} className={"notifcenter__item notifcenter__item--" + n.level + (n.acked ? " is-acked" : "")}>
              <span className="notifcenter__badge">{LEVEL_LABEL[n.level]}</span>
              <span className="notifcenter__title">{n.title}</span>
              {n.detail ? <p className="hint">{n.detail}</p> : null}
              <div className="notifcenter__actions">
                {n.stageId != null && onJump ? (
                  <button type="button" onClick={() => onJump(n.stageId!)}>
                    {n.actionLabel ?? "前往"}
                  </button>
                ) : null}
                {!n.acked ? (
                  <button type="button" onClick={() => onAck(n.id)}>
                    标为已处理
                  </button>
                ) : (
                  <span className="hint">已处理</span>
                )}
              </div>
            </li>
          ))}
        </ul>
      )}
    </aside>
  );
}

/** 简化的事件驱动 hook：把 Core 事件变成通知，并驱动 toast 自动消失。 */
export function useNotificationFeed() {
  const [items, setItems] = useState<Notification[]>([]);
  const [open, setOpen] = useState(false);

  // info 级自动消失（4s）
  useEffect(() => {
    if (items.length === 0) return;
    const t = setInterval(() => {
      setItems((prev) => {
        const now = Date.now();
        const kept = prev.filter((n) => {
          if (n.level !== "info") return true;
          return now - n.at < 4000;
        });
        return kept.length === prev.length ? prev : kept;
      });
    }, 1000);
    return () => clearInterval(t);
  }, [items.length]);

  return {
    items,
    setItems,
    open,
    setOpen,
    ack: (id: string) => setItems((prev) => ackNotification(prev, id)),
    ackAll: () => setItems((prev) => ackAll(prev)),
  };
}
