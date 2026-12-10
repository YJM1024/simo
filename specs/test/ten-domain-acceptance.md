# 司墨十域签收索引

验收依据是冻结基线 `47874f14c7b7a71defbda555c12dcb594aa3ec5c`。基线固定 213 项场景，其中 60 项关键，归属 73 个功能点。以下候选与原始证据均使用完整 SHA 标识。报告中的 Chromium 进程由系统安装的 Chrome 提供。脚本化模型仅固定测试输入，执行器、浏览器、数据库、权限校验、生成产物和原生进程使用实际程序。

## 正式候选

Windows、Linux 正式工作流和 macOS 本机验收均检出发布审阅源码 `855aa8e40b888439115edea89cc2b6724ed71f67`。该候选包含任务分页首次点击修复、能力目录刷新响应错序修复、保留原五秒判据的 Go 失败诊断，基于可见任务就绪状态的用例修订，会话列表重排时保留重命名焦点和选区，以及保留较新工具操作反馈的修复。未读搜索用例按规格在加载后1秒核读未读点，首次挂载与1秒采样都存原始观测。此前完整通过的 2c7552e、文档提交触发的失败和分页候选 28fc13d 的原件继续保留。 [审阅源码](https://github.com/YJM1024/simo/tree/855aa8e40b888439115edea89cc2b6724ed71f67)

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
| macOS | Go 单元 | 22,049/23,201（95.0347%） | 通过 |
| macOS | 前端 单元 | 4,212/4,422（95.2510%） | 通过 |
| Windows | Go 单元 | 22,075/23,235（95.0075%） | 通过 |
| macOS | Go 集成 | 22,051/23,201（95.0433%） | 通过 |
| macOS | 前端 集成 | 4,213/4,422（95.2736%） | 通过 |
| Windows | Go 集成 | 22,076/23,235（95.0118%） | 通过 |

| 真实浏览器 | 场景集 | 原始脚本断言通过 | 失败 | 验证 SHA-256 的 PNG 原图 |
| --- | ---: | ---: | ---: | ---: |
| macOS 系统 Chrome | 51 | 312/312 | 0 | 605 |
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

[原件 SHA-256 清单](ten-domain-evidence.sha256) 收录 1,978 个文件，清单 SHA-256 为 `bedfc8c081825ab6b3e48a660c444599791cb11ee663a3cea5c0c1728c3d2c9b`。

本轮新增的 P6–P10 共 72/72 个完整验收场景。十域仍有10个场景部分实测、3个场景待核。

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
| Windows Go 单元、集成、历史评估和真实打包 | [正式 Windows CI](https://github.com/YJM1024/simo/actions/runs/48604421327/job/149375620994) · [原始覆盖率和历史评估归档](https://github.com/YJM1024/simo/actions/runs/48604421327/artifacts/16437061670) |
| Windows 系统 Chrome 十域 | [正式 Windows Chrome](https://github.com/YJM1024/simo/actions/runs/48604421424/job/149359238525) · [原始截图及报告](https://github.com/YJM1024/simo/actions/runs/48604421424/artifacts/16433598620) |
| Windows 原生便携包安装、升级和回退 | [正式 Windows 便携包](https://github.com/YJM1024/simo/actions/runs/48604421424/job/149359237652) · [原生安装归档](https://github.com/YJM1024/simo/actions/runs/48604421424/artifacts/16431898824) |
| Linux 前端、后端、SDD 和追溯 | [正式 Linux 质量检查](https://github.com/YJM1024/simo/actions/runs/48604421327/job/149359236744) |
| Windows 早期同源独立重载基线 | [2c7552e 原生时序归档](https://github.com/YJM1024/simo/actions/runs/47269185237/artifacts/15811090636) |

完整证据目录位于工作区旁的 `验收记录/司墨后五域-20261203/qa`。macOS 原件位于 `official-855aa8e-mac.MxSoBd`，Windows 原件位于 `official-855aa8e-windows.NRnAHg`，逐项矩阵位于 `qualification-855aa8e-complete.ZF0rKC`。Windows 的五个专用生产文件全部计入覆盖分母。macOS 官方四层来自同一提交的另一干净工作区，原始 profile 和 JSONL 随整体验收保存。GitHub Actions 归档可能过期，完整副本及校验记录保存在本地。原件校验命令从证据根运行。

```sh
LC_ALL=C LANG=C shasum -a 256 -c /absolute/path/to/simo/specs/test/ten-domain-evidence.sha256
```

## 设备与实测边界

- macOS 本机运行版本 13.7.8（22H730），架构 arm64，系统 Chrome 158.0.8127.108。
- Windows GitHub 托管 Windows Server 2025（10.0.26100）amd64，系统 Chrome 158.0.8127.89。原生服务 PID 7604，启动和停止输出流均收到 EOF，分别耗时 1683 和 258 毫秒。全新安装和升级版本均为 `855aa8e40b88`，真实回退版本 `47874f14c7b7`，升级与回退均核读了原会话消息。
- Linux 正式质量门禁在 GitHub 托管 Ubuntu 26.04.1 LTS amd64 运行。

## 兼容决定与真实时序

P6 新建模板成员时，团队角色和子会话 owner 在同一事务持久化。历史模板成员若已有会话 owner，读取与升级保留该值。需要将历史成员绑定到团队中的动态角色时，先核对目标团队成员投影，再在目标子会话显式保存 agentId 为该角色的完整标识。公开 PUT /api/sessions/{sessionId}/owner 的回读、团队成员投影以及另一团队的 SQLite 记录均在 TestIntegrationI95TeamTemplateInheritanceAndOwnerRoundTrip 验证。

Windows 早期 C0 冷请求曾实测 9,276 毫秒才完成 POST。前一候选 4725 的真实 Windows C0 又出现一次 16,345 毫秒的 POST，服务内部处理耗时 16,302 毫秒，19,143 毫秒显示回复，距离原 20 秒截止还有 857 毫秒。同窗会话树和消息读取曾分别为 6,933、9,230 毫秒。两次独立仪表诊断仍在原 20 秒窗口内，各用 851、1,423 毫秒显示 C0，未复现该长尾。原始证据无法确定 16 秒请求的根因。 [Windows 冷启动诊断](https://github.com/YJM1024/simo/actions/runs/47266352352/artifacts/15809233169)

| 平台 | C0 POST / 终态 / 页面可见（毫秒） | C1 POST / 终态 / 页面可见（毫秒） |
| --- | ---: | ---: |
| macOS | 54 / 534 / 537 | 273 / 896 / 898 |
| Windows | 871 / 2,885 / 2,889 | 280 / 2,838 / 2,841 |

两平台都从同一实际请求读取终态和显示，并核对零任务、零方案、零子会话。

正式全量 Chrome 的任一前置依赖用时，macOS 为 9 毫秒，Windows 为 173 毫秒。同任务首个可见终态均为 3/3 步。2c7552e 已签收的 Windows 原生独立重载执行器回调最高 330.893 毫秒，同轮保留事件排序、预算恢复和迟到确认原件。

刷新后仅在规定采样点核定已读状态。单行原件保留早期挂载点数、最后变化时间及实际树读取和标记已读请求。

| 平台与阅读入口 | 首次挂载点数 | 规定采样点数 | 实际采样误差（毫秒） |
| --- | ---: | ---: | ---: |
| macOS 同页 | 0 | 0 | 2.1 |
| macOS 跨标签 | 0 | 0 | 1.6 |
| Windows 同页 | 1 | 0 | 3.0 |
| Windows 跨标签 | 0 | 0 | 0.3 |

从有任务的会话单次点击切到主会话时，按切换后1秒核验实际任务按钮、任务数和任务图入口。

| 平台 | 任务区稳定时间（毫秒） | 实际采样（毫秒） | 主会话任务 / 图入口 / 外来任务卡 |
| --- | ---: | ---: | --- |
| macOS | 319.5 | 1006.2 | 0 / 0 / 0 |
| Windows | 335.4 | 1001.4 | 0 / 0 / 0 |

前一候选 4725 的真实断层对照通过独立回环代理延迟目标会话的 WebSocket 升级。首次任务列表真实为零，任务完成及末收据先落盘，收到服务器订阅确认后在同页打开相同任务。对照保存于 `mac-4725c46-real-initial-gap.oOEC3I`。正式源码的正常连接结果随十域浏览器原件保存。

## Windows 完整 Go 复核

前一候选 4725 的第一次完整作业错误发生在 `TestIntegrationOfflinePythonApprovalsUseNativeProcessAndOutputStorage/mock:python-file` 的离线回复等待。该次未进入审批调用，临时工作区也没有写入目标文件。原覆盖率单元为 22,077/23,235，集成为 22,073/23,235，集成比 95% 少一条语句。两版覆盖轮廓的同生产区间对比中变化集中在 WebSocket 和调度清理，尚不能把这一条归因给 Python 业务。131 条可执行历史评估均通过，另外 13 条在原脚本中明列 PENDING。 [第一次的 Go 日志与原始覆盖率](https://github.com/YJM1024/simo/actions/runs/47263616575/artifacts/15808262471)

4725 同一源码完整复跑中，原 Python 文件子项 2.03 秒通过，Windows Go 两层各 22,076/23,235，历史评估 131/131。首次和重复作业均保存，覆盖率档案分开核算。 [同源码完整复跑原件](https://github.com/YJM1024/simo/actions/runs/47266264503/artifacts/15809173848)

855aa8e Windows 完整复验没有 Go 失败。单元通过 942 项和 2248 个子项，有 4 项和 1 个子项按平台条件跳过，6 个包未匹配本层测试。集成通过 843 项和 542 个子项，有 3 项和 3 个子项按平台条件跳过，6 个包未匹配本层测试。历史评估四组分别通过 34/34、29/29、25/25、43/43，原脚本另有 13 条 PENDING。正式二进制 ZIP 与日志均可复验。

## 分页、能力目录与复跑边界

文档提交 75cb727 的 Ubuntu 无覆盖率 run 通过，覆盖率 run 中展开50项后点下一页未显示第51项。真实 Chrome 控制复现显示，旧版精准分页请求发出 0.6 毫秒后被旧状态清理中止。28fc13d 修复后同一步获 HTTP 200，两平台正式页面均读到第51个任务，点上一页保持原50项标识及顺序。两次受控回环 Chrome 另核对切换会话时旧游标确实会停止。 [75cb727 首次 Ubuntu 失败](https://github.com/YJM1024/simo/actions/runs/47271756191/job/144835779438)

28fc13d 的 Windows Chrome 首次发现一次真实目录响应错序。用户提交 MCP 精确搜索，较晚抵达的旧扫描结果把页面恢复为27项。受控 Chrome 使用两个真实 HTTP 响应重放，在相同搜索后把旧 POST 响应交付浏览器。旧版显示27项，最新版保留唯一目标工具，搜索词保持有效。最新正式 P9 仍通过真实 MCP、权限、审批、CLI 与审计路径。 [28fc13d 首次 Windows Chrome](https://github.com/YJM1024/simo/actions/runs/47274411732/job/144844568060)

28fc13d 的 Mac 首轮为311/312。任务已在概览可见，但任务页签点击后未进入目标列表，原轮未采集点击瞬间就绪态。同一源码及原脚本完整第二轮通过312/312。受控复核使真实后端已持久任务的列表响应延迟送达浏览器，旧计数仍为零且按钮可用时一次可信点击可以打开任务页，待列表送达后原任务可打开。最初点击失败的具体原因仍未知。

28fc13d Windows 首次集成在修复内存查询字段后的第二个任务超出五秒等待，测试整体耗时7.24秒。独立诊断保持原五秒门槛，在原邻项与相邻 Chat 负载下通过6/6，六轮用例耗时1.69、1.73、1.81、1.58、1.34和1.47秒，未复现最初的异常。单次失败当时的持久任务终态无原件。 [Windows 首次 Go 原件](https://github.com/YJM1024/simo/actions/runs/47274411602/artifacts/15813721233) · [独立原生负载原件](https://github.com/YJM1024/simo/actions/runs/47277602112/artifacts/15813897479)

22345bf 的 Windows 正式十域与两层 Go 均通过，关键 60/60、真机功能 73/73。Mac 全量又出现一次非关键 AC-CONV-009-03 页签失败，失败原图仍显示目标任务已同步在概览。最终验收源码仅修订该测试的操作时序。先等待当前会话同一任务出现在界面、计数为1，然后仅点击一次，在同任务页签内打开对应 ID。上下文仍须在 1 秒内读取，任务卡仍须在 8 秒内可打开。 [22345bf 正式 CI](https://github.com/YJM1024/simo/actions/runs/47277915367) · [22345bf Windows Chrome](https://github.com/YJM1024/simo/actions/runs/47277915324)

7ddb7a4 的 Windows 浏览器两项工作台断言失败。新会话首条消息把会话落盘后，真实会话树将其移动到主会话下。编辑框重挂载保留已填标题，但失去焦点，可信 Enter 落到页面正文，未发出 PATCH，随后最近活动用例也找不到原行标题。旧版在 macOS 和 Windows 的真实 Chrome 定序对照均复现。修复版同序重挂载把焦点移到新输入框，可信 Enter 一次发出一次 PATCH，HTTP 200，页面重载以同一会话 ID 读回已保存标题和原消息。初次失败、受控对照和最终原脚本结果各自留存。 [7ddb7a4 Windows Chrome 首次报告](https://github.com/YJM1024/simo/actions/runs/47280631103/artifacts/15816349100) · [真实 Windows 受控原件](https://github.com/YJM1024/simo/actions/runs/47283643247/artifacts/15817360607)

15684dd 的 Windows 系统 Chrome 原套通过312/312。Mac 原套和原脚本定向复跑都观察到旧扫描提示覆盖较新的 MCP 检查。两次真实检查均 HTTP 200，之前发出的扫描晚8毫秒和5毫秒返回。当时可连接的 MCP 和精确搜索仍存在。最终修复后，真实 Chrome 在后发检查成功后释放较早扫描响应，保留“连接检查已完成”，服务仍重新读取能力目录，原审批脚本以原动作顺序与时限通过。 [15684dd Windows Chrome](https://github.com/YJM1024/simo/actions/runs/48582636303)

同一 15684dd 的 Windows 全 Go 集成首次有两个离线 Python 用例在审批前超过原八秒回复窗口。两条实际回复分别已有八个和六个增量，SQLite 仍显示 streaming 且无结束时间。该次单元、集成的覆盖率分别为 22,075/23,235 和 22,079/23,235，历史评估131/131。保留首次运行的失败证据。 [15684dd Windows Go首次原件](https://github.com/YJM1024/simo/actions/runs/48582636325/artifacts/16425770516)

eee107c 的 Windows Chrome 首轮已发出目标重命名 PATCH 并收到200，页面却将新名字追加到旧名字后。真实 Chrome 受控树重挂载复现旧版丢失全选、中间选区和插入光标。修复后的三条控制路径分别核对重挂载前后的选区、一次可信 Enter、一次 PATCH、真实会话树和重载同ID后的正确标题。同一首轮有三个独立服务进程出现回环长尾，其中两个聊天 POST 分别用时46.920秒和55.878秒，拖过了原计划及卡片显示窗口。已保留请求时序、超时断言和原图。 [eee107c Windows Chrome 首次报告](https://github.com/YJM1024/simo/actions/runs/48587719685/artifacts/16426708268)

eee107c 的 Windows Chrome 复跑保留单独整轮原件。P3 已通过。P2 文件交付的聊天请求在 8.683 秒后返回 202，超过等待 C2 卡的 8 秒，其后的三条交付断言因缺少先前任务而失败。P1 的部分搜索场景点击时未读点消失，重载时中断一条标记已读请求，随后对同一会话再次标记已读成功。该轮首次读回仍见未读点，同条验收条件的独立完整跨标签检查通过。最初的回环请求长尾未定位到单一根因。 [eee107c Windows Chrome 复跑报告](https://github.com/YJM1024/simo/actions/runs/48587719685/artifacts/16427043185)

a313210 两平台系统 Chrome 各通过312项，原生便携、Linux及六层覆盖门槛均通过，独立计入200/213完整场景、60/60关键、73/73真机。be6b123 将搜索持久已读的两条操作改为文档要求的加载后1秒采样，保留出现后真实完成消息、跨标签阅读、同一会话、标题检索失败与重试。记录初次挂载、最后一次点变化与实际采样误差。采样晚醒期间才出现的零点不会通过。 [a313210 正式 Windows 原始覆盖率](https://github.com/YJM1024/simo/actions/runs/48595617196/artifacts/16431745108) · [a313210 Windows 系统 Chrome 原件](https://github.com/YJM1024/simo/actions/runs/48595617331/artifacts/16431385397)

be6b123 的 Windows 同页已读首次挂载有1点，加载后205.6毫秒清零，规定1秒采样点为0；跨标签同样为0。同轮首次 Chrome 有308/312，其中一条在主会话任务数据尚在途时提前断言按钮，一条在跟进关系数据返回前点击已经展开的概览导致其折叠，另外两条未获得之前场景的关联记录。保留失败的加载态和操作前后原图。最终候选仅修这两份验收脚本，任务归属按切换后1秒取样，跟进关系按实际概览状态决定展开并仍在原8秒内等候。后续两条独立核对真实接口、所属负责人、收据及重复触发结果。 [be6b123 首次 Windows Chrome](https://github.com/YJM1024/simo/actions/runs/48600529891/artifacts/16432391793)

855aa8e 的 Windows Go 首轮有六个集成用例失败。原生任一前置的持久时间是373毫秒，实际执行器回调用时577.3826毫秒，超过500毫秒。任务终态、依赖释放和执行器开始的事件顺序均保留。其余五项分别未在原测试窗口完成两项审批路径、卡片提交的获胜者、流式汇报和负责人工作流。前一轮通过时使用相同生产代码，托管镜像版本不同。目前无证据确定这些长尾的原因。签收表的 Windows Go 数据来自只复跑这个作业的同源码记录。复跑六项均通过，任一前置的持久时间150毫秒，实际执行器回调279.8366毫秒，保持500毫秒判据。Windows 仍存在性能长尾风险。历史真实发送请求最高55.878秒，原因仍待定位。 [855aa8e 首次 Windows Go 作业](https://github.com/YJM1024/simo/actions/runs/48604421327/job/149359236190) · [包含全部六项失败的原始归档](https://github.com/YJM1024/simo/actions/runs/48604421327/artifacts/16434409310)

## 先前候选

`2c7552e94e6a053ffa3a71859c08c6ad280b2686` 已通过同期两平台全51、六层覆盖、200/213 完整场景、60/60 关键和73/73 真机功能。旧 SDD 签收提交和相应清单保留在历史版本。 [2c7552e 正式 CI](https://github.com/YJM1024/simo/actions/runs/47269103107) · [历史原始索引](https://github.com/YJM1024/simo/blob/75cb72751cebab53554bbe766fa66f25d469795b/specs/test/ten-domain-acceptance.md)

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
