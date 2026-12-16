#!/usr/bin/env python3
"""真实链路的事件驱动驱动器（替代 real-full-loop.sh 里的固定 sleep）。

为什么需要它（第 99 轮）：原脚本用 `sleep 180` 等 agent 回合结束——
- agent 快时白等（浪费额度与时间）
- agent 慢时提前发下一条（如第 98 轮实测：审查者没跑完就报 reviewing）

正确做法是**等事件**：Core 在回合结束时会广播 `agent.turn`（带 role 与
stopReason）。收到对应角色的 turn 结束事件才推进下一步。

用法：
    python3 real_loop_driver.py --core <path> --tools <path> --project <dir>
                                [--timeout 600]
"""
import argparse
import json
import os
import subprocess
import sys
import threading
import time


def stage_status(project: str, stage: int) -> str:
    """读取阶段当前状态（读不到返回空串）。

    用途：**先查状态再决定动作**。早期实现不看状态就发"去产出"的 prompt，
    对已经是 signable/signed 的阶段白等一轮超时（实测浪费 300 秒）。
    """
    p = os.path.join(project, "gameflow", "stages", f"{stage:02d}.json")
    try:
        with open(p, encoding="utf-8") as fh:
            return json.load(fh).get("status", "")
    except (OSError, json.JSONDecodeError):
        return ""


def load_review_warnings(project: str, stage: int) -> list:
    """读取该阶段最近一次审查报告里的 warnings 列表（签署时必须逐条确认）。"""
    d = os.path.join(project, "gameflow", "reviews", str(stage))
    if not os.path.isdir(d):
        return []
    files = sorted(f for f in os.listdir(d) if f.endswith(".json"))
    if not files:
        return []
    try:
        with open(os.path.join(d, files[-1]), encoding="utf-8") as fh:
            rep = json.load(fh)
    except (OSError, json.JSONDecodeError):
        return []
    return [str(w) for w in (rep.get("warnings") or [])]


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--core", required=True)
    ap.add_argument("--tools", required=True)
    ap.add_argument("--project", required=True)
    ap.add_argument("--agent-cmd", default="npx|-y|@agentclientprotocol/claude-agent-acp@0.114.0")
    ap.add_argument("--timeout", type=int, default=600, help="单步等待上限（秒）")
    ap.add_argument("--stage", type=int, default=1, help="起始阶段")
    ap.add_argument("--until", type=int, default=0,
                    help="推进到该阶段为止（0 = 只跑 --stage）")
    ap.add_argument("--signoff", action="store_true",
                    help="审查通过后自动签署（用 0 警告，仅供验证流程）")
    args = ap.parse_args()

    agent_cmd = args.agent_cmd.split("|")
    proc = subprocess.Popen(
        [args.core, "--project", args.project, "--tools-bin", args.tools,
         "--permission-policy", "allow_contract"],
        stdin=subprocess.PIPE, stdout=subprocess.PIPE,
        stderr=subprocess.DEVNULL, text=True, bufsize=1,
    )

    events: list[dict] = []
    lock = threading.Lock()
    done = threading.Event()
    next_id = [1]

    def reader():
        for line in proc.stdout:
            line = line.strip()
            if not line:
                continue
            try:
                d = json.loads(line)
            except json.JSONDecodeError:
                continue
            with lock:
                events.append(d)
            done.set()

    t = threading.Thread(target=reader, daemon=True)
    t.start()

    def send(method, params):
        rid = next_id[0]
        next_id[0] += 1
        proc.stdin.write(json.dumps({"jsonrpc": "2.0", "id": rid,
                                     "method": method, "params": params}) + "\n")
        proc.stdin.flush()
        return rid

    def wait_for(pred, timeout, what):
        """等某个条件成立；返回匹配到的事件或 None。"""
        deadline = time.time() + timeout
        while time.time() < deadline:
            with lock:
                for e in events:
                    p = e.get("params") or {}
                    if e.get("method") == "core/event" and pred(p):
                        return p
            time.sleep(0.2)
        print(f"  [超时] 等待 {what} 超过 {timeout}s", file=sys.stderr)
        return None

    def has_event(typ, role=None, stage=None):
        def pred(p):
            if p.get("type") != typ:
                return False
            if role is not None and p.get("role") != role:
                return False
            if stage is not None and p.get("stageId") != stage:
                return False
            return True
        return pred

    try:
        send("core/hello", {"protocolVersion": 1})
        time.sleep(0.5)  # hello 是 response，等一小会即可
        send("core/command", {"type": "project/init", "name": "真实全链路"})
        time.sleep(1)
        send("core/command", {"type": "agent/connect", "id": "claude",
                              "command": agent_cmd})
        # 连接超时取 --timeout 与 120s 的较小值：agent 启动（npx 拉包）可能较慢，
        # 但不应无限等。
        if wait_for(has_event("agent.connected"), min(args.timeout, 120), "agent 连接") is None:
            return 1

        last = args.until if args.until > 0 else args.stage
        for stage in range(args.stage, last + 1):
            print(f"=== 阶段 {stage} ===", file=sys.stderr)

            # **先查状态，再决定动作**。
            #
            # 早期实现不看状态就发"去产出"的 prompt——对已经是 signable/signed
            # 的阶段白等一整轮（实测浪费 300 秒且让 agent 重复劳动）。
            status = stage_status(args.project, stage)
            print(f"  当前状态: {status or '(未知)'}", file=sys.stderr)

            if status == "signed":
                print(f"  已签署，跳过", file=sys.stderr)
                continue

            if status in ("signable", "signed"):
                # 产出与审查都已完成，直接进入签署
                pass
            elif status == "reviewing":
                # 产出完成、正在审查：直接等审查结果
                print(f"  已有审查在进行，等结果…", file=sys.stderr)
            elif status == "halted":
                print(f"  阶段 halted，需要人工处理（诊断：gameflow_stage_diagnose）",
                      file=sys.stderr)
                return 1
            else:
                # idle / running / gatable：需要 agent 产出
                send("core/command", {"type": "session/open", "stageId": stage,
                                      "agentId": "claude"})
                time.sleep(1)
                print(f"  [1/4] 让 agent 产出并自检…", file=sys.stderr)
                send("core/command", {
                    "type": "session/prompt", "stageId": stage,
                    "text": f"用 MCP 工具 gameflow_stage_get(stage={stage}) 读取该阶段检查要求，"
                            f"在 context/ 补齐所有必需产出，然后 gameflow_gate_run(stage={stage}) "
                            f"自检直到 overall=pass。简短汇报。",
                })
                if wait_for(has_event("agent.turn", role="producer", stage=stage),
                            args.timeout, f"阶段{stage}产出者回合") is None:
                    return 1
                print(f"  [2/4] 等门禁…", file=sys.stderr)
                if wait_for(has_event("gate.reported", stage=stage), 180,
                            f"阶段{stage}门禁") is None:
                    return 1

            # 只有还没到 signable 才需要发起审查
            if status not in ("signable",):
                print(f"  [3/4] 独立审查并等提交…", file=sys.stderr)
                send("core/command", {"type": "review/request", "stageId": stage,
                                      "agentId": "claude"})
                got = wait_for(has_event("review.completed", stage=stage),
                               args.timeout, f"阶段{stage}审查完成")
                if got is None:
                    print(f"  阶段 {stage} 审查未在超时内完成", file=sys.stderr)
                    return 1
                verdict = got.get("verdict")
                print(f"    审查结论: {verdict} ({got.get('transition')})",
                      file=sys.stderr)
                if verdict != "pass":
                    print(f"  阶段 {stage} 审查未通过，停止（真实场景应交人工）",
                          file=sys.stderr)
                    return 1
            else:
                print(f"  已有审查结论，跳过审查", file=sys.stderr)

            if args.signoff:
                # 必须**逐条**确认审查警告——空数组会被正确拒绝（G1）。
                # 这不是障碍，是设计：警告必须被看见，不能一键跳过。
                warns = load_review_warnings(args.project, stage)
                print(f"  [4/4] 签署阶段 {stage}（逐条确认 {len(warns)} 条警告）",
                      file=sys.stderr)
                send("core/command", {"type": "signoff/sign", "stageId": stage,
                                      "acknowledgedWarnings": warns,
                                      "comment": "e2e 验证"})
                done_ev = wait_for(has_event("signoff.signed", stage=stage), 30,
                                   f"阶段{stage}签署")
                if done_ev is None:
                    print(f"  阶段 {stage} 签署未完成（可能有警告需逐条确认）",
                          file=sys.stderr)
                    return 1
                print(f"    已签署", file=sys.stderr)
        return 0
    finally:
        try:
            proc.stdin.close()
        except Exception:
            pass
        try:
            proc.wait(timeout=10)
        except subprocess.TimeoutExpired:
            proc.kill()


if __name__ == "__main__":
    sys.exit(main())
