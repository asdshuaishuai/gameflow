import { useEffect, useMemo, useRef, useState } from "react";
import {
  filterCommands,
  groupCommands,
  moveIndex,
  type Command,
} from "./commandPalette";

export interface CommandPaletteProps {
  commands: Command[];
  open: boolean;
  onClose: () => void;
  onRun: (cmd: Command) => void;
}

/**
 * 命令面板（docs/05 §8，`Ctrl+K`）。
 *
 * 键盘优先（I7）：↑↓ 选择、Enter 执行、Esc 关闭。
 * 不使用模态框语义的"阻断"——它是一个浮层，Esc 即可退出，不劫持状态。
 */
export function CommandPalette({ commands, open, onClose, onRun }: CommandPaletteProps) {
  const [query, setQuery] = useState("");
  const [active, setActive] = useState(0);
  const inputRef = useRef<HTMLInputElement>(null);

  const results = useMemo(() => filterCommands(commands, query), [commands, query]);
  const groups = useMemo(() => groupCommands(results), [results]);
  const flat = useMemo(() => groups.flatMap((g) => g.items), [groups]);

  useEffect(() => {
    if (open) {
      setQuery("");
      setActive(0);
      // 聚到输入框（不锁定焦点陷阱，Esc 随时退出）
      const t = setTimeout(() => inputRef.current?.focus(), 0);
      return () => clearTimeout(t);
    }
  }, [open]);

  useEffect(() => {
    if (active >= flat.length) setActive(0);
  }, [flat.length, active]);

  if (!open) return null;

  const runActive = () => {
    const cmd = flat[active];
    if (!cmd) return;
    onRun(cmd);
    onClose();
  };

  // 注意：命令面板**不是** role="dialog"。它是"键盘优先的工具浮层"，
  // 不是阻断式模态（docs/05 I9 禁止模态）。用 dialog 会让读屏器宣告
  // "对话框已打开"并指望焦点被困住，与真实行为不符。
  return (
    <div
      className="palette__overlay"
      role="presentation"
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div className="palette" role="search" aria-label="命令面板">
        <input
          ref={inputRef}
          className="palette__input"
          aria-label="搜索命令"
          placeholder="输入命令…（跳转 / 动作 / 设置 / 帮助）"
          value={query}
          onChange={(e) => {
            setQuery(e.target.value);
            setActive(0);
          }}
          onKeyDown={(e) => {
            if (e.key === "Escape") {
              onClose();
            } else if (e.key === "ArrowDown") {
              e.preventDefault();
              setActive((i) => moveIndex(i, 1, flat.length));
            } else if (e.key === "ArrowUp") {
              e.preventDefault();
              setActive((i) => moveIndex(i, -1, flat.length));
            } else if (e.key === "Enter") {
              e.preventDefault();
              runActive();
            }
          }}
        />

        {flat.length === 0 ? (
          <p className="hint palette__empty">没有匹配的命令</p>
        ) : (
          <div className="palette__results">
            {groups.map((g) => (
              <section key={g.group} className="palette__group">
                <h3 className="palette__grouplabel">{g.label}</h3>
                {g.items.map((c) => {
                  const idx = flat.indexOf(c);
                  return (
                    <button
                      key={c.id}
                      type="button"
                      className={"palette__item" + (idx === active ? " is-active" : "")}
                      onMouseEnter={() => setActive(idx)}
                      onClick={() => {
                        onRun(c);
                        onClose();
                      }}
                    >
                      <span className="palette__title">{c.title}</span>
                      {c.shortcut ? <kbd className="palette__kbd">{c.shortcut}</kbd> : null}
                      {c.needsArgs ? <span className="hint">…</span> : null}
                    </button>
                  );
                })}
              </section>
            ))}
          </div>
        )}

        <footer className="palette__foot hint">
          ↑↓ 选择 · Enter 执行 · Esc 关闭
        </footer>
      </div>
    </div>
  );
}
