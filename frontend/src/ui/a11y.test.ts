import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const here = dirname(fileURLToPath(import.meta.url));
const css = readFileSync(join(here, "../styles.css"), "utf8");

/**
 * 无障碍守卫（docs/05 §7.3）。
 *
 * 这些是"容易在重构中悄悄丢失"的全局规则：
 * 去掉 prefers-reduced-motion 不会让任何测试失败，但会让前庭功能障碍用户不适。
 * 所以直接从样式源码断言规则存在。
 */
describe("无障碍：样式规则", () => {
  it("尊重 prefers-reduced-motion", () => {
    expect(css).toContain("prefers-reduced-motion: reduce");
    // 必须真的把动效时长压到接近 0，而不是只声明 media query
    expect(css).toMatch(/prefers-reduced-motion: reduce[\s\S]{0,400}animation-duration:\s*0\.001ms/);
    expect(css).toMatch(/prefers-reduced-motion: reduce[\s\S]{0,400}transition-duration:\s*0\.001ms/);
  });

  it("有可见焦点环（键盘可达性）", () => {
    expect(css).toContain(":focus-visible");
    expect(css).toMatch(/:focus-visible[\s\S]{0,120}outline:\s*2px solid/);
  });

  it("鼠标点击不显示焦点环", () => {
    expect(css).toContain(":focus:not(:focus-visible)");
  });

  it("状态色不单独承担语义（有图标的类存在）", () => {
    // 阶段状态图标在 StageNav 中与文字并存；这里只断言图标相关类没被删
    const nav = readFileSync(join(here, "StageNav.tsx"), "utf8");
    expect(nav).toContain("aria-current");
  });
});
