"""校验用户手册里的事实与实现是否一致（防止文档漂移）。"""
import json, re, subprocess, sys, pathlib

root = pathlib.Path('.')
manual = (root / 'docs' / '08-用户手册.md').read_text()
core = (root / 'cmd' / 'gameflow-core' / 'main.go').read_text()
mcp = (root / 'internal' / 'mcpserver' / 'server.go').read_text()

# Core 命令：优先用契约导出（单一事实来源），失败时回退到源码提取
core_cmds = set()
try:
    out = subprocess.run(['go', 'run', './cmd/gameflow-core', '--dump-contract', 'json'],
                         capture_output=True, text=True, timeout=120)
    if out.returncode == 0:
        data = json.loads(out.stdout)
        core_cmds = {c['name'] for c in data['commands']}
        core_cmds |= {'core/hello', 'core/state/get'}
        print(f"（契约来源：--dump-contract json，{len(core_cmds)} 条命令）")
except Exception as e:
    # 回退到源码提取是**降级**，不是正常路径。
    # 明文告警：契约导出本身可能已损坏，此时校验强度下降。
    print(f"WARN 契约导出失败，降级为源码正则提取（校验强度下降）: {e}")
if not core_cmds:
    # findall 带分组时返回首组；用非捕获组避免
    core_cmds = set(re.findall(r'case "([a-z]+(?:/[a-z.]+)*)":', core))
    core_cmds |= {'core/hello', 'core/state/get'}
    print("WARN 契约来源：源码正则提取（非单一事实来源，建议修好 --dump-contract）")
manual_cmds = set(re.findall(r'`([a-z]+/[a-z.]+)`', manual))
# ACP 方法是 agent 侧的，不算 Core 命令
acp = {'session/new', 'session/resume', 'session/update',
       'session/request_permission', 'session/cancel'}
missing = sorted(manual_cmds - core_cmds - acp)
print(f"命令: 手册 {len(manual_cmds)} 项，Core 实现 {len(core_cmds)} 项，缺失 {len(missing)}")
if missing:
    print("  手册提到但实现没有:", missing)

# MCP 工具
mcp_tools = set(re.findall(r'Name:\s+"(gameflow_[a-z_]+)"', mcp))
manual_tools = set(re.findall(r'gameflow_[a-z_]+', manual))
print(f"MCP: 手册 {len(manual_tools)} 项，实现 {len(mcp_tools)} 项")
extra = sorted(manual_tools - mcp_tools)
absent = sorted(mcp_tools - manual_tools)
if extra:
    print("  手册提到但实现没有:", extra)
if absent:
    print("  实现有但手册没写:", absent)

ok = not missing and not extra and not absent
print("结论:", "一致" if ok else "存在漂移")
sys.exit(0 if ok else 1)
