# 司墨十域签收索引

验收依据是冻结基线 `47874f14c7b7a71defbda555c12dcb594aa3ec5c`。基线固定 213 项场景，其中 60 项关键，归属 73 个功能点。以下候选与原始证据均使用完整 SHA 标识。报告中的 Chromium 进程由系统安装的 Chrome 提供。脚本化模型仅固定测试输入，执行器、浏览器、数据库、权限校验、生成产物和原生进程使用实际程序。

## 正式候选

Windows、Linux 正式工作流和 macOS 本机验收均检出发布审阅源码 `2c7552e94e6a053ffa3a71859c08c6ad280b2686`。常规作业由同名审阅分支推送直接启动，独立重载工作流检出相同源码。与前一个通过完整矩阵的 `4725c46` 相比，只有四个 Go 测试文件变化，具体为 Python 审批、调度行为及两个 P8 恢复路径。签收索引另有文档提交。 [审阅源码](https://github.com/YJM1024/simo/tree/2c7552e94e6a053ffa3a71859c08c6ad280b2686)

| 门禁 | 计量方式 | 要求 |
| --- | --- | ---: |
| Go 单元 | 已执行语句数 / 全部语句数 | 95% |
| Go 集成 | 已执行语句数 / 全部语句数 | 95% |
| 前端单元 | 已执行行数 / 全部生产源码行数 | 95% |
| 前端集成 | 已执行行数 / 全部生产源码行数 | 95% |
| 十域端到端整项通过 | 同候选完整断言及 SHA 匹配原图 | 171/213 |
| 关键场景 | 同候选完整断言 | 60/60 |
| 真机功能 | 主路径及必要关键边界的真实用户结果 | 73/73 |

“每个功能点的全部 AC 都实测”另列分子和分母。浏览器播放步骤、原图和实际安装/升级/回滚证据的详细映射，以同候选矩阵为准。

## 复跑

在指定候选的干净 checkout 安装 `frontend` 与 `frontend/e2e` 锁定的依赖。准备本机已安装的 Chrome、完整 PowerShell 和含 Office/PDF 包的 Python。验收使用本机空闲回环端口和独立数据目录。

```sh
export SIMO_CHROME=/absolute/path/to/chrome
export CHROME_BIN="$SIMO_CHROME"
export SIMO_PWSH=/absolute/path/to/pwsh
export SIMO_PYTHON=/absolute/path/to/python3
export SIMO_EXPECT_SCOPED_OWNER=1
export SIMO_COVERAGE_OUTPUT=/absolute/path/to/evidence/coverage

node frontend/e2e/five/build.mjs /absolute/path/to/evidence/build
node frontend/e2e/five/isolated.mjs /absolute/path/to/evidence/build/build.json /absolute/path/to/evidence/browser 42800 all
node scripts/five-domain-coverage.mjs
```

Windows 在安装系统 Chrome、Office/PDF Python 依赖并指明 `SIMO_PWSH`、`SIMO_PYTHON`、`SIMO_CHROME` 后，可在仓库根使用与 CI 相同的端到端构建命令。

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File deploy\ci.ps1 -GoPackageJobs 2 -GoTestTimeout 20m -GoLayerCoverage
```

Windows 的原生验证命令和依赖见 [端到端工作流](../../.github/workflows/e2e.yml) 与 [原生安装脚本](../../frontend/e2e/five/windows-portable.ps1)。同版本 Go 检查、包级日志及旧版评估入口见 [质量工作流](../../.github/workflows/ci.yml)。普通源码覆盖范围与各个层级的排除项以 [覆盖率脚本](../../scripts/five-domain-coverage.mjs) 的出参为准。

## 同一候选的实测结果

| 运行平台 | 层级 | 命中 / 生产分母 | 95% 门槛 |
| --- | --- | ---: | --- |
| macOS | Go 单元 | 22,050/23,201（95.0390%） | 通过 |
| macOS | 前端单元 | 4,160/4,370（95.1945%） | 通过 |
| Windows | Go 单元 | 22,077/23,235（95.0161%） | 通过 |
| macOS | Go 集成 | 22,052/23,201（95.0476%） | 通过 |
| macOS | 前端集成 | 4,159/4,370（95.1716%） | 通过 |
| Windows | Go 集成 | 22,075/23,235（95.0075%） | 通过 |

| 真实浏览器 | 场景集 | 原始脚本断言通过 | 失败 | 验证 SHA-256 的 PNG 原图 |
| --- | ---: | ---: | ---: | ---: |
| macOS 系统 Chrome | 51 | 312/312 | 0 | 604 |
| Windows 系统 Chrome | 51 | 312/312 | 0 | 605 |

| 业务域 | 完整验收场景 | 完整关键场景 | 功能点真机实测 | 所有 AC 均完整的功能点 |
| --- | ---: | ---: | ---: | ---: |
| P1 会话域 | 48/57 | 16/16 | 14/14 | 7/14 |
| P2 任务与执行 | 29/31 | 10/10 | 6/6 | 4/6 |
| P3 工作台与视图 | 9/10 | 3/3 | 5/5 | 4/5 |
| P4 文件与交付物 | 30/31 | 8/8 | 6/6 | 5/6 |
| P5 记忆 | 12/12 | 1/1 | 6/6 | 6/6 |
| P6 团队与智能体 | 12/12 | 2/2 | 6/6 | 6/6 |
| P7 调度 | 10/10 | 4/4 | 5/5 | 5/5 |
| P8 设置与系统 | 24/24 | 10/10 | 12/12 | 12/12 |
| P9 工具与能力 | 14/14 | 4/4 | 7/7 | 7/7 |
| P10 指标 | 12/12 | 2/2 | 6/6 | 6/6 |
| 合计 | 200/213（93.8967%） | 60/60 | 73/73 | 62/73 |

[原件 SHA-256 清单](ten-domain-evidence.sha256) 收录 1,597 个文件，清单 SHA-256 为 `364fd9634e5cf76d4d43b18e535d07b3367345650ff5098597d2a12f61731abb`。

## 尚未完整实测的验收场景

| 场景 | 规格项 | 验收状态 |
| --- | --- | --- |
| `AC-CONV-001-02` | `PRD-CONV-001` | 部分已验 |
| `AC-CONV-002-02` | `PRD-CONV-002` | 部分已验 |
| `AC-CONV-004-02` | `PRD-CONV-004` | 部分已验 |
| `AC-CONV-004-03` | `PRD-CONV-004` | 部分已验 |
| `AC-CONV-006-02` | `PRD-CONV-006` | 部分已验 |
| `AC-SYNC-002-02` | `PRD-SYNC-002` | 未核 |
| `AC-SYNC-004-02` | `PRD-SYNC-004` | 部分已验 |
| `AC-CONV-009-04` | `PRD-CONV-009` | 未核 |
| `AC-CONV-009-18` | `PRD-CONV-009` | 未核 |
| `AC-TASK-006-06` | `PRD-TASK-006` | 部分已验 |
| `AC-TASK-004-02` | `PRD-TASK-004` | 部分已验 |
| `AC-WORK-005-02` | `PRD-WORK-005` | 部分已验 |
| `AC-FILE-006-02` | `PRD-FILE-006` | 部分已验 |

## 原件

| 平台与内容 | 复验作业 |
| --- | --- |
| Windows Go 单元、集成、历史评估和真实打包 | [正式 Windows CI](https://github.com/YJM1024/simo/actions/runs/47269103107/job/144827001318) · [原始覆盖率和历史评估归档](https://github.com/YJM1024/simo/actions/runs/47269103107/artifacts/15811780541) |
| Windows 系统 Chrome 十域 | [正式 Windows Chrome](https://github.com/YJM1024/simo/actions/runs/47269103101/job/144827001109) · [原始截图及报告](https://github.com/YJM1024/simo/actions/runs/47269103101/artifacts/15810468305) |
| Windows 原生便携包安装、升级和回退 | [正式 Windows 便携包](https://github.com/YJM1024/simo/actions/runs/47269103101/job/144827001505) · [原生安装归档](https://github.com/YJM1024/simo/actions/runs/47269103101/artifacts/15809859018) |
| 带负载的任务启动、依赖、取消和重载 | [独立 Windows 重载](https://github.com/YJM1024/simo/actions/runs/47269185237/job/144827281766) · [原始时序归档](https://github.com/YJM1024/simo/actions/runs/47269185237/artifacts/15811090636) |
| Linux 前端、后端、SDD 和追溯 | [正式 Linux 质量检查](https://github.com/YJM1024/simo/actions/runs/47269103107/job/144827000987) |

完整证据目录位于工作区旁的 `验收记录/司墨后五域-20261203/qa`。macOS 原件目录为 `official-2c7552e-mac.Y7iUXH`。Windows 下载归档目录为 `official-2c7552e-windows.r9xOAp`。逐项矩阵位于同一证据目录下的 `qualification-official-2c7552e.93CDBs`。CI 归档保留 Chrome 报告与截图、便携包验收、Go 日志和覆盖率档案。Windows 原始 profile 的五个专用生产文件均纳入分母。macOS 与 Windows 的 Go 独立分母分别报告。Mac 的 Go 行来自同一提交的另一干净工作区，原始 profile 和 JSONL 随整体验收保存。GitHub Actions 归档可能过期，完整副本及校验记录保存在本地。原件校验命令从证据根运行。

```sh
LC_ALL=C LANG=C shasum -a 256 -c /absolute/path/to/simo/specs/test/ten-domain-evidence.sha256
```

## 设备与实测边界

- macOS 本机运行版本 13.7.8（22H730），架构 arm64，系统 Chrome 158.0.8127.108。
- Windows GitHub 托管 Windows Server 2025（10.0.26100）amd64，系统 Chrome 158.0.8127.89。原生服务 PID 5944，启动和停止的两个输出流均收到 EOF，分别耗时 2785 和 389 毫秒。下载包正式版本 `2c7552e94e6a`，升级后版本 `2c7552e94e6a`，真实回退版本 `47874f14c7b7`，升级和回退均可读原会话消息。
- Linux 正式质量门禁在 GitHub 托管 Ubuntu 26.04.1 LTS amd64 运行。

## 兼容决定与真实时序

P6 新建模板成员时，团队角色和子会话 owner 在同一事务持久化。历史模板成员若已有会话 owner，读取与升级保留该值。需要将历史成员绑定到团队中的动态角色时，先核对目标团队成员投影，再在目标子会话显式保存 agentId 为该角色的完整标识。公开 PUT /api/sessions/{sessionId}/owner 的回读、团队成员投影以及另一团队的 SQLite 记录均在 TestIntegrationI95TeamTemplateInheritanceAndOwnerRoundTrip 验证。

Windows 早期 C0 冷请求曾实测 9,276 毫秒才完成 POST。前一候选 4725 的真实 Windows C0 又出现一次 16,345 毫秒的 POST，服务内部处理耗时 16,302 毫秒，19,143 毫秒显示回复，距离原 20 秒截止还有 857 毫秒。同窗会话树和消息读取曾分别为 6,933、9,230 毫秒。两次独立仪表诊断仍在原 20 秒窗口内，各用 851、1,423 毫秒显示 C0，未复现该长尾。原始证据无法确定 16 秒请求的根因。 [Windows 冷启动诊断](https://github.com/YJM1024/simo/actions/runs/47266352352/artifacts/15809233169)

| 平台 | C0 POST / 终态 / 页面可见（毫秒） | C1 POST / 终态 / 页面可见（毫秒） |
| --- | ---: | ---: |
| macOS | 203 / 690 / 694 | 369 / 841 / 844 |
| Windows | 423 / 1,004 / 1,007 | 325 / 927 / 930 |

两平台都从同一实际请求读取终态和显示，并核对零任务、零方案、零子会话。

正式全量 Chrome 的任一前置依赖用时，macOS 为 17 毫秒，Windows 为 64 毫秒，同任务首个可见终态均为 3/3 步。Windows 独立 Chrome 三轮启动耗时 136、169、154 毫秒，取消可见耗时 80.651、65.393、65.267 毫秒。Windows Go 原生重载四轮持久时间差 159、189、173、220 毫秒，执行器回调 286.456、330.892、302.178、317.27 毫秒。每轮均在原 500 毫秒上限内。事件排序、预算恢复和迟到确认也在同负载归档内。

前一候选 4725 的真实断层对照通过独立回环代理延迟目标会话的 WebSocket 升级。首次任务列表真实为零，任务完成及末收据先落盘，收到服务器订阅确认后在同页打开相同任务。对照保存于 `mac-4725c46-real-initial-gap.oOEC3I`。正式源码的正常连接结果随十域浏览器原件保存。

## Windows 完整 Go 复核

前一候选 4725 的第一次完整作业错误发生在 `TestIntegrationOfflinePythonApprovalsUseNativeProcessAndOutputStorage/mock:python-file` 的离线回复等待。该次未进入审批调用，临时工作区也没有写入目标文件。原覆盖率单元为 22,077/23,235，集成为 22,073/23,235，集成比 95% 少一条语句。两版覆盖轮廓的同生产区间对比中变化集中在 WebSocket 和调度清理，尚不能把这一条归因给 Python 业务。131 条可执行历史评估均通过，另外 13 条在原脚本中明列 PENDING。 [第一次的 Go 日志与原始覆盖率](https://github.com/YJM1024/simo/actions/runs/47263616575/artifacts/15808262471)

4725 同一源码完整复跑中，原 Python 文件子项 2.03 秒通过，Windows Go 两层各 22,076/23,235，历史评估 131/131。首次和重复作业均保存，覆盖率档案分开核算。 [同源码完整复跑原件](https://github.com/YJM1024/simo/actions/runs/47266264503/artifacts/15809173848)

正式 2c7552e Windows 完整复验没有 Go 失败。单元通过 942 项、2248 个子项，有 4 项、1 个子项按平台条件跳过，6 个包未匹配本层测试。集成通过 843 项、542 个子项，有 3 项、3 个子项按平台条件跳过，6 个包未匹配本层测试。完整历史评估四组分别通过 34/34、29/29、25/25、43/43，原脚本另有 13 条 PENDING。正式 ZIP 与日志均可复验。

## 先前候选

首次完整候选 `1a8c67c2fab14108fa708358ed0d0d02a5739f9c` 的 Windows Chrome 记录了任一前置启动 549 毫秒，Windows Go 两层未达 95%。Linux 真 Chrome 文档故障已经在隔离的有真实 Chrome/Office Python 环境复现和验证。原始记录留在工作区旁的 `qa/frozen-1a8c67c-checkpoint.md` 与 `qa/windows-repair-checkpoint.md`。[首次 Windows Chrome](https://github.com/YJM1024/simo/actions/runs/47203286750/job/144600485662) · [Linux 原故障的原生复验](https://github.com/YJM1024/simo/actions/runs/47205233100/job/144607433535)

同一 `aadb7c8` 的规格实测为 197/213、关键 60/60、功能点 73/73。Windows Go 集成原生覆盖仅差一条，历史评估的团队成员用例及两平台非关键浏览器项存在失败。原始文件保留在 `qualification-aadb7c8-exact-both.KrISIF`。后续恢复了首次订阅前完成任务的页面对账、可独立复现的依赖用例顺序、轻量任务端到端观察期和公开团队动作的历史评估。

`2801e51` 同源的初次全面复核，Windows Go 双层、Linux 原标准、Windows 原生安装和 131 条历史评估通过。Chrome 见到右栏组错误被订阅后的短投影清空、普通 P2 重试被自动投影额外请求干扰，也在工作台图表重绘期间见到瞬时空的 DOM 读取。原版本报告与确切旧红、新绿及修复后一并保存。

Windows 原并发浏览器的最终 16.225 秒确认和 12.964 秒标读来自这一版原始产物。两轮同一源码、同一原脚本的对照各有 11 个任务完成，第一轮聊天最慢 4.598 秒、第二轮确认最慢 640 毫秒。单独诊断版再跑两轮，均读回 11 个终态、22 条首尾收据和 220 条事件，各轮最大请求耗时 337、240 毫秒，原长尾未复现。诊断版在实际压力中观察到 SQLite 连接等待，历史故障现场缺相同的采样，超时根因未确定。 [同码对照](https://github.com/YJM1024/simo/actions/runs/47262146024/job/144803924313) · [独立 SQLite 观测](https://github.com/YJM1024/simo/actions/runs/47262949728/job/144806640686)

## SDD 和追溯门禁

基线 `47874f14c7b7a71defbda555c12dcb594aa3ec5c` 的 SDD 检查有 68 条失败。独立候选 `224fc219041bbd7e3b3dcfcee0c894892ab8a5bd` 运行标准命令 `npm run check:sdd` 和 `npm run check:trace`，分别通过 805 项和 702 项检查，两份报告均为 0 条失败。冻结候选再次运行同一命令。macOS 分别通过 813 和 738 项，Linux 分别通过 813 和 738 项。

```sh
node /absolute/path/to/baseline/scripts/check-sdd.mjs --root /absolute/path/to/baseline --json > baseline-sdd.json
node /absolute/path/to/candidate/scripts/check-sdd.mjs --root /absolute/path/to/candidate --json > candidate-sdd.json
node /absolute/path/to/baseline/scripts/check-trace.mjs --root /absolute/path/to/baseline --json > baseline-trace.json
node /absolute/path/to/candidate/scripts/check-trace.mjs --root /absolute/path/to/candidate --json > candidate-trace.json
```

| 阶段 | SDD 失败数 | Trace 失败数 | 证据记录 |
| --- | ---: | ---: | --- |
| 冻结基线 `47874f1` | 68 | 0 | `qa/sdd-baseline-comparison.BrqbN9` |
| 映射补全后 `1fed568` | 35 | 0 | `qa/sdd-change-replay.rVMCgZ` |
| 独立复验 `224fc219` | 0 | 0 | `qa/sdd-closed.8vDHTU` |

基线与中间候选按规则、文件路径和原始提示的多重集逐条对齐。中间候选消除 `CHG-CONV-006` 的 33 条 Covers 缺失。后续变更补齐剩余规范编号、任务和测试计划索引、Covers 与可复跑证据。原始脚本退出码随各阶段保留。
