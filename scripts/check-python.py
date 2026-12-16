#!/usr/bin/env python3
"""Python 脚本静态检查：语法 + 未定义名称。

为什么需要（第 111 轮）：`real_loop_driver.py` 缺 `import os`，
跑真实链路时在**签署这一步**才崩——前面几十分钟的 agent 调用全浪费。
这类错误 `python3 -m py_compile` 抓不到（语法是对的），
必须做名字解析才能发现。

Go 有 `go vet`，Python 一直裸奔。这个脚本补上那一环。

退出码：0 = 通过，1 = 有问题。
"""
import ast
import builtins
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
TARGETS = sorted(ROOT.glob("scripts/*.py"))
# 内置名 + 常见隐式名
BUILTINS = set(dir(builtins)) | {"__file__", "__name__", "__doc__"}


def collect_defined(tree: ast.AST) -> set:
    names = set()
    for n in ast.walk(tree):
        if isinstance(n, (ast.Import, ast.ImportFrom)):
            for a in n.names:
                names.add(a.asname or a.name.split(".")[0])
        elif isinstance(n, (ast.FunctionDef, ast.AsyncFunctionDef, ast.ClassDef)):
            names.add(n.name)
        elif isinstance(n, ast.Name) and isinstance(n.ctx, ast.Store):
            names.add(n.id)
        elif isinstance(n, ast.arg):
            names.add(n.arg)
        # 推导式/with 绑定的名字
        elif isinstance(n, (ast.For, ast.comprehension)):
            tgt = n.target
            for sub in ast.walk(tgt):
                if isinstance(sub, ast.Name):
                    names.add(sub.id)
        elif isinstance(n, ast.ExceptHandler) and n.name:
            names.add(n.name)
        elif isinstance(n, (ast.With, ast.AsyncWith)):
            for item in n.items:
                if item.optional_vars is not None:
                    for sub in ast.walk(item.optional_vars):
                        if isinstance(sub, ast.Name):
                            names.add(sub.id)
    return names


def check(path: Path) -> list:
    problems = []
    try:
        src = path.read_text(encoding="utf-8")
        tree = ast.parse(src, filename=str(path))
    except SyntaxError as e:
        return [f"语法错误 第{e.lineno}行: {e.msg}"]

    defined = collect_defined(tree)
    for node in ast.walk(tree):
        if isinstance(node, ast.Name) and isinstance(node.ctx, ast.Load):
            if node.id not in defined and node.id not in BUILTINS:
                problems.append(
                    f"第{node.lineno}行 使用了未定义的名称 `{node.id}`"
                    "（是否漏了 import 或赋值？）"
                )
    return problems


def main() -> int:
    bad = 0
    for p in TARGETS:
        probs = check(p)
        rel = p.relative_to(ROOT)
        if probs:
            bad += 1
            print(f"  FAIL {rel}")
            for m in probs[:6]:
                print(f"       {m}")
        else:
            print(f"  ok   {rel}")
    print()
    if bad:
        print(f"{bad} 个脚本有问题")
        return 1
    print(f"全部 {len(TARGETS)} 个 Python 脚本通过")
    return 0


if __name__ == "__main__":
    sys.exit(main())
