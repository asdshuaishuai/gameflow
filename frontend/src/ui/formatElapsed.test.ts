import { formatElapsed } from "../App";

describe("formatElapsed（状态栏运行计时）", () => {
  it("缺失开始时间返回 0:00", () => {
    expect(formatElapsed(undefined, 0)).toBe("0:00");
  });

  it("按秒格式化为 m:ss", () => {
    const now = Date.now();
    // 3 分 21 秒前开始
    expect(formatElapsed(now - (3 * 60 + 21) * 1000, 1)).toMatch(/^3:2[01]$/);
  });

  it("超过一小时带小时位", () => {
    const now = Date.now();
    const out = formatElapsed(now - (3600 + 120) * 1000, 1);
    expect(out).toMatch(/^1:0[12]:\d\d$/);
  });

  it("未来时间不会显示负数", () => {
    expect(formatElapsed(Date.now() + 100000, 1)).toBe("0:00");
  });
});

import { nextStepHint } from "../App";

describe("nextStepHint（状态 → 下一步提示）", () => {
  it("每个已知状态都给非空提示", () => {
    for (const s of ["idle", "running", "gatable", "reviewing", "signable", "signed", "halted"]) {
      expect(nextStepHint(s).length).toBeGreaterThan(0);
    }
  });

  it("未知状态返回空串（不崩）", () => {
    expect(nextStepHint("weird")).toBe("");
  });
});
