#!/usr/bin/env python3
"""校验结项报告里的规模数据与实际一致（防止报告过时）。

起因：结项报告（docs/09）停留在第 51 轮的快照，之后 12 轮的工作
（真实验证、6 类一致性校验）都没反映进去，甚至第 114 行还写着
"额度耗尽"——而额度在第 59 轮就恢复了。

**文档里最容易过时的就是这类"统计数字"**，因为它们不参与编译、不影响测试。
"""
import re
import subprocess
import sys
from pathlib import Path

root = Path(".").resolve()


def sh(cmd):
    return subprocess.run(cmd, shell=True, capture_output=True, text=True, cwd=root).stdout.strip()


def count_lines(patterns):
    files = []
    for pat in patterns:
        files += [p for p in root.glob(pat) if ".tmpbuild" not in str(p) and "/tools/" not in str(p)]
    total = 0
    for f in files:
        total += len(f.read_text(errors="ignore").splitlines())
    return total


def count_tests(pattern, regex):
    total = 0
    for p in root.glob(pattern):
        if ".tmpbuild" in str(p):
            continue
        total += len(re.findall(regex, p.read_text(errors="ignore"), re.M))
    return total


actual = {
    "go_lines": count_lines(["cmd/**/*.go", "internal/**/*.go"]),
    "go_tests": count_tests("**/*_test.go", r"^func Test[A-Za-z]"),
    "go_pkgs": len([d for d in (root / "internal").iterdir() if d.is_dir()]),
    "ts_lines": count_lines(["frontend/src/**/*.ts", "frontend/src/**/*.tsx"]),
    "fe_tests": count_tests("frontend/src/**/*.test.ts*", r"\bit\("),
    "docs": len(list((root / "docs").glob("*.md"))),
    "scripts": len(list((root / "scripts").iterdir())),
}

report = (root / "docs" / "09-结项报告.md").read_text()


def check(label, key, pattern, tolerance=0.02):
    m = re.search(pattern, report)
    if not m:
        # 不静默通过：正则没匹配到说明**报告格式变了**或该字段被删了，
        # 两种情况都意味着这项校验失去了作用，必须报出来。
        # （第 71/72 轮的教训：允许跳过，但不允许悄悄跳过。）
        print(f"  FAIL {label}: 报告里找不到对应字段（格式可能已变，本项校验失效）")
        return False
    stated = int(m.group(1).replace(",", ""))
    real = actual[key]
    if real == 0:
        # 实际统计为 0 通常说明脚本自身的采集逻辑出错，不能当成"没问题"。
        print(f"  FAIL {label}: 实际统计为 0（采集逻辑异常，非报告问题）")
        return False
    # 允许 2% 误差（行数统计口径可能略有差异）
    diff = abs(stated - real) / real
    if diff > tolerance:
        print(f"  FAIL {label}: 报告写 {stated}，实际 {real}（偏差 {diff:.0%}）")
        return False
    print(f"  ok   {label}: {stated}")
    return True


print("=== 结项报告数据校验 ===")
ok = True
ok &= check("Go 行数", "go_lines", r"\| Go 代码 \| ([\d,]+) 行")
ok &= check("Go 测试数", "go_tests", r"\| Go 代码 \| [\d,]+ 行 / (\d+) 测试")
ok &= check("Go 包数", "go_pkgs", r"\| Go 代码 \| [\d,]+ 行 / \d+ 测试 / (\d+) 包")
ok &= check("前端行数", "ts_lines", r"\| 前端代码 \| ([\d,]+) 行")
ok &= check("前端测试数", "fe_tests", r"\| 前端代码 \| [\d,]+ 行 / (\d+) 测试")
ok &= check("文档份数", "docs", r"\| 设计文档 \| (\d+) 份")
ok &= check("脚本数", "scripts", r"\| 脚本 \| (\d+) 个")

# Core 命令数与 MCP 工具数此前**无人监管**，实测已失真两轮
# （报告写 34 命令，实际 39）。这类"看起来稳定的数字"最容易腐烂。
# 用契约生成物与 MCP 注册表作为事实来源，不靠人工同步。


def count_core_commands():
    """从契约单一事实来源数命令（internal/contract/commands.go）。

    注意正则必须锚定"命令定义"而不是"任何 Name 字段"：
    字段定义也长这样 `{Name: "name", Type: "string"}`，
    用 `\\{Name:\\s*"` 会把字段误计为命令（实测过：虚报）。
    命令定义的特征是紧随其后有 `Group:`。
    """
    src = (root / "internal" / "contract" / "commands.go").read_text()
    return len(re.findall(r'\{Name:\s*"[^"]+",\s*Group:\s*"', src))


def count_mcp_tools():
    """从 MCP 注册表数工具（internal/mcpserver/server.go）。

    同理要锚定 `Name: "gameflow_xxx"`——MCP 工具名固定以 gameflow_ 开头，
    不会与字段定义混淆。
    """
    src = (root / "internal" / "mcpserver" / "server.go").read_text()
    return len(re.findall(r'Name:\s+"gameflow_[a-z_]+"', src))


m = re.search(r"\| Core 命令 \| (\d+)", report)
if not m:
    print("  FAIL Core 命令数: 报告里找不到（本项校验失效）")
    ok = False
else:
    stated = int(m.group(1))
    real = count_core_commands()
    if real == 0:
        print("  FAIL Core 命令数: 契约里数到 0 条（采集异常）")
        ok = False
    elif stated != real:
        print(f"  FAIL Core 命令数: 报告写 {stated}，契约里 {real}")
        ok = False
    else:
        print(f"  ok   Core 命令数: {stated}")

m = re.search(r"\| MCP 工具 \| (\d+)", report)
if not m:
    print("  FAIL MCP 工具数: 报告里找不到（本项校验失效）")
    ok = False
else:
    stated = int(m.group(1))
    real = count_mcp_tools()
    if real == 0:
        print("  FAIL MCP 工具数: 注册表里数到 0 个（采集异常）")
        ok = False
    elif stated != real:
        print(f"  FAIL MCP 工具数: 报告写 {stated}，注册表里 {real}")
        ok = False
    else:
        print(f"  ok   MCP 工具数: {stated}")

# 检查过时陈述：不应该再说"额度耗尽"作为阻塞项
if re.search(r"^\|\s*\*{0,2}真实 agent 链路回归\*{0,2}\s*\|.*额度耗尽", report, re.M):
    print("  FAIL 报告仍把『额度耗尽』列为阻塞项（已在第 59 轮解除）")
    ok = False
else:
    print("  ok   无过时的额度阻塞陈述")

print("结论:", "一致" if ok else "报告已过时，请更新 docs/09")
sys.exit(0 if ok else 1)
