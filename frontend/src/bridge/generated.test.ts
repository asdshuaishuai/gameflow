import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import {
  COMMAND_GROUPS,
  COMMANDS_BY_GROUP,
  CONTRACT_PROTOCOL_VERSION,
  CONTRACT_SCHEMA_VERSION,
  WRITE_COMMANDS,
  type CommandName,
} from "./generated";

const here = dirname(fileURLToPath(import.meta.url));
const protocol = readFileSync(join(here, "protocol.ts"), "utf8");

/**
 * 契约 ↔ 前端手写类型的守护（M5 收尾）。
 *
 * 生成物（generated.ts）来自 Go 契约，是**单一事实来源**。
 * 但 protocol.ts 里的 `CoreCommand` 联合类型仍是手写的——它有更精确的
 * 字面量类型（如 `event: StageEvent`），生成物给不了。
 *
 * 两者的关系：生成物是"全集"，手写联合是"带精确类型的子集"。
 * 手写漏了某条命令 → 前端无法调用它，功能静默缺失。
 * 这个测试就是查这件事。
 */
describe("契约生成物", () => {
  it("版本号与契约一致", () => {
    expect(CONTRACT_SCHEMA_VERSION).toBe(1);
    expect(CONTRACT_PROTOCOL_VERSION).toBe(1);
  });

  it("命令全集覆盖 30+ 条", () => {
    const all = Object.values(COMMANDS_BY_GROUP).flat();
    expect(all.length).toBeGreaterThan(30);
  });

  it("分组齐全", () => {
    for (const g of ["stage", "gate", "review", "signoff", "session", "vision"]) {
      expect(COMMAND_GROUPS).toContain(g);
      expect(COMMANDS_BY_GROUP[g]!.length).toBeGreaterThan(0);
    }
  });

  it("危险操作（写磁盘）被标记", () => {
    // 这几条必须在内，否则 UI 不会提示确认
    for (const must of ["signoff/sign", "stage/apply", "project/init", "impact/analyze"] as CommandName[]) {
      expect(WRITE_COMMANDS).toContain(must);
    }
    // 只读命令不应在内
    expect(WRITE_COMMANDS).not.toContain("gate/get");
    expect(WRITE_COMMANDS).not.toContain("stage/get");
  });
});

describe("手写联合类型 vs 契约全集", () => {
  /** 从 protocol.ts 的 CoreCommand 联合里提取命令名。 */
  function handWrittenCommands(): Set<string> {
    const out = new Set<string>();
    for (const m of protocol.matchAll(/type:\s*"([a-z]+\/[a-z.]+)"/g)) {
      out.add(m[1]!);
    }
    // 单字 command 也覆盖（如 ping）
    for (const m of protocol.matchAll(/\{\s*type:\s*"(ping|hello)"/g)) {
      out.add(m[1]!);
    }
    return out;
  }

  /** 契约里的全部命令（从生成物解析，避免依赖运行时结构）。 */
  function contractCommands(): Set<string> {
    const out = new Set<string>();
    for (const m of readFileSync(join(here, "generated.ts"), "utf8")
      .matchAll(/"([a-z]+\/[a-z.]+)":\s*\{/g)) {
      out.add(m[1]!);
    }
    return out;
  }

  it("生成物与契约结构一致（用于后续比对）", () => {
    const gen = contractCommands();
    const all = new Set(Object.values(COMMANDS_BY_GROUP).flat() as string[]);
    expect(gen.size).toBeGreaterThan(30);
    expect([...gen].filter((c) => !all.has(c))).toEqual([]);
  });

  it("手写联合类型覆盖契约里的全部命令", () => {
    const hand = handWrittenCommands();
    const gen = contractCommands();
    const skip = new Set(["core/hello", "core/state/get"]);
    const missing = [...gen].filter((c) => !skip.has(c) && !hand.has(c));
    expect(missing).toEqual([]);
  });

  it("手写联合类型没有契约外的多余命令（ping 是协议方法，允许）", () => {
    const hand = handWrittenCommands();
    const gen = contractCommands();
    // ping 是协议级探测，不是编排命令——在契约里也登记了，但联合类型里单列合法
    const allowed = new Set(["ping"]);
    const extra = [...hand].filter((c) => !gen.has(c) && !allowed.has(c));
    expect(extra).toEqual([]);
  });
});
