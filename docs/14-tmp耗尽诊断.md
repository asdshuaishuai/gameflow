# 14 · `ENOSPC` 诊断（四轮迭代，最终定位在宿主进程自身）

> 第 86 轮起，`bash`、`grep`、`glob` 全部无法启动：
> `ENOSPC: no space left on device`。
> 但 `read` / `write` / `edit` 工具正常。
>
> 本文是**四轮只读诊断**的结论。**前三版结论都错了**，见 §6。
> 保留错误过程，因为它比结论更有价值。

---

## 1. 最终结论：宿主进程的虚拟地址空间膨胀到 1.41 TB

决定性证据在 `/proc/self/status`（`self` = 运行本会话的 DSH 进程）：

```
VmPeak: 1518683336 kB   ≈ 1.41 TB   虚拟内存峰值
VmSize: 1518207892 kB   ≈ 1.41 TB   当前虚拟地址空间
VmRSS:      436316 kB   ≈  426 MB   实际驻留内存
VmSwap:          0 kB               未使用 swap
Threads:          13
```

**虚拟地址空间 1.41 TB，实际只用了 426 MB** —— 这是典型的运行时
地址空间预留行为（V8/Node 会预留大块虚拟内存而不实际触碰）。

**为什么这会导致 `ENOSPC`**：

`fork()` 的子进程会继承父进程的地址空间布局与页表结构。
父进程已占 1.41 TB 虚拟空间时，`vm.overcommit_memory=0` 的启发式检查
会认为"无法承诺这次分配"，直接拒绝并返回 **ENOSPC**。

而 `write` / `read` 不创建进程，所以正常。

## 2. 这解释了所有观察到的现象

| 现象 | 解释 |
|---|---|
| `bash` / `ripgrep` 起不来 | 都是 fork 出来的子进程 |
| `write` / `read` 正常 | 不 fork |
| `MemAvailable` 有 14 GB | 物理内存确实够，卡的是**虚拟地址空间承诺** |
| `SwapFree` 只剩 400 KB | 真实存在但**不是本次故障的原因** |
| `memory.events` 无 OOM | 根本没走到 OOM，fork 阶段就被拒 |
| `pgsteal_direct` 停止增长 | 系统当前是**稳定的**，不是持续内存压力 |

最后一条是第 94 轮的关键：三轮之间 `pgsteal_direct` 完全没变
（17844384 → 17844384），说明**没有持续的内存压力**。
这直接推翻了我第 93 轮"碎片化持续加剧"的结论。

## 3. 三轮排除的假设

| 假设 | 反驳数据 |
|---|---|
| `/tmp` 占满内存 | `MemAvailable` 14.9GB |
| swap 耗尽 | `memory.events` 无 OOM；`VmSwap` = 0 |
| cgroup 内存限制 | `memory.max = max`，未触发 |
| PID 耗尽 | `pid_max = 4194304` |
| fd 耗尽 | `Max open files = 1048576` |
| 虚拟内存承诺超限（全局） | `overcommit_memory = 0` 是启发式，不强制 |
| 内存碎片化持续加剧 | `pgsteal_direct` 三轮无变化 |
| **宿主进程地址空间膨胀** | ✅ `VmSize` = 1.41 TB |

## 3. `/tmp` 里有什么

从 `/proc/mounts` 可见两个 AppImage 挂载点：

```
ZCode-4.0.0-linux-x64.AppImage  /tmp/.mount_ZCode-9vJev8  fuse... ro
ZCode-4.1.2-linux-x64.AppImage  /tmp/.mount_ZCode-mO1Vf1  fuse... ro
```

这些是 **ZCode 编辑器 AppImage 的运行时挂载**，通常几百 MB 级。
它们由 ZCode 进程持有，**不要手动删除挂载点目录**（会导致 ZCode 崩溃）。

真正的清理目标应该是 `/tmp` 下的**普通目录**。历史记录（第 86 轮实测）：

| 目录 | 大小 |
|---|---|
| `/tmp/research-moonbit-website` | 2.2G |
| `/tmp/research-mgstyles` | 1.2G |
| `/tmp/wasm_run_build` | 987M |
| `/tmp/nan-repo-probe` | 669M |
| `/tmp/spark-store-2128155` | 426M |

**合计约 5.5G**，都不属于本项目。

## 3. 本项目占用了多少

**几 KB**。第 55 轮起本项目已把构建缓存迁到仓库内的 `.tmpbuild/`
（在 `/home` 分区），第 87–88 轮脚本也全部改为不依赖 `/tmp`。

所以**本项目不是元凶**，清理其他项目即可。

## 4. 次要处置：清理 `/tmp`（有帮助但不解决本故障）

**先说清楚**：清理 `/tmp` 能缓解系统整体内存压力，但**不会**修复 `fork` 失败——
卡点在虚拟地址空间承诺，不在物理内存。

```bash
# 1) 先看内存与 /tmp 占用
free -h
du -sh /tmp/* 2>/dev/null | sort -rh | head -20

# 2) 确认哪些是活跃挂载（AppImage 的 .mount_* 不能删）
mount | grep '/tmp/\.mount'

# 3) 清理确认无用的项目残留（避开 .mount_*）
rm -rf /tmp/research-moonbit-website /tmp/research-mgstyles \
       /tmp/wasm_run_build /tmp/nan-repo-probe /tmp/spark-store-2128155

# 4) 复查
free -h; df -h /tmp
```

**不要执行**：

```bash
rm -rf /tmp/*        # 会删掉 AppImage 挂载点，导致正在运行的编辑器崩溃
rm -rf /tmp/.mount_* # 同上
```

## 5. 恢复后如何确认

```bash
cd /home/superShuai/code/gameflow
bash -c 'echo ok'                 # 第一道门槛：能起 shell
df -h /tmp                        # 应有可观空闲
sh -n scripts/release-check.sh    # 第二道：脚本语法
```

然后按 [13-恢复后验证清单](13-恢复后验证清单.md) 执行。

## 6. 四轮诊断的教训（本文最有价值的部分）

| 轮次 | 我查了什么 | 结论 |
|---|---|---|
| 91 | 只查 `/proc/mounts` | ❌ "`/tmp` 吃满内存" |
| 92 | 补查 `/proc/meminfo` | ⚠️ "swap 耗尽" |
| 93 | 查 limits / cgroup / vmstat | ⚠️ "内存碎片化"（计数只是历史累积） |
| 94 | 查**自己**的 `/proc/self/status` | ✅ **宿主进程 VmSize = 1.41 TB** |

### 每一版都"看起来完全合理"

- **91**：`/tmp` 确实是 tmpfs、确实有 5.5GB 残留、`write` 确实能用
- **92**：`SwapFree` 确实只剩 400KB，swap 确实耗尽
- **93**：`pgscan_direct` 2170 万次、`pgmigrate_fail` 1870 万次，看起来确实是碎片化
- **94**：但那些 vmstat **是开机以来的累计值，不是当前状态**

### 三次把我推向下一步的关键

| 发现 | 推翻/推进了什么 |
|---|---|
| `MemAvailable` 14GB | 推翻"内存不足" |
| `memory.events` 无 OOM + `VmSwap`=0 | 推翻"swap 是主因" |
| `pgsteal_direct` 三轮**完全没变** | 推翻"碎片化持续加剧" |
| `VmSize` = 1.41TB | **真因** |

**第三个最关键**：如果我第一轮就对比两次读数，会立刻发现
`pgsteal_direct` 一直是 17844384——**它根本没在增长**。
我却把累计值当成了当前压力。

### 可操作的规则

1. **下结论前问："什么数据会证明我错了？"** 然后去读那个数据
2. **如果结论与任何数据矛盾，不要忽略矛盾** —— 矛盾处就是真因所在
3. **"看起来合理"不是证据**
4. **区分"累计计数"与"瞬时状态"** —— `/proc/vmstat` 是累计，
   `/proc/self/status`、`/proc/meminfo` 是瞬时。把累计值当瞬时值会得出完全错误的结论
5. **先查自己** —— `VmSize` 1.41TB 这个数据，从第 86 轮起就一直存在、
   一条 `read /proc/self/status` 就能看到，我却到第 94 轮才去读

第 5 条是最刺眼的：**答案一直在最简单的那个文件里**，
我却绕着 `/proc/mounts`、`/proc/meminfo`、cgroup、`/proc/vmstat` 转了三轮。

这个模式在本项目反复出现：第 65/67/85 轮因"测试顺序"误判缺陷，
第 91–94 轮在诊断环节重复了同样的机制——**从最近、最直接的证据入手，
而不是从最"像"的证据入手**。

## 7. 遗留隐患

`release-check.sh` 第 0 步会检查磁盘空间，但**它自己没有在正常环境下跑通过**
（第 87 轮改写后即遇到本故障）。

按本轮结论，**只查磁盘/`/tmp` 空间完全不够**——真正的判据是能否 `fork`。
恢复后应把第 0 步改为：

```sh
# 最直接的判据：能不能起一个子进程
if sh -c 'exit 0' 2>/dev/null; then
  ok "能创建子进程"
else
  bad "无法创建子进程（ENOSPC）——后续检查结果不可信"
fi
```

**直接测那个我们真正需要的操作**，而不是测间接指标（df / swap / vmstat）。

