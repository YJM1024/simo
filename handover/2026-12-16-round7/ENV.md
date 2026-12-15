# 第 7 轮重跑环境说明

本文件记录第 7 轮重跑交接包对应的目录、仓库、工具和会话日志状态。除注明外，核对时间为 2026-12-16，路径为本机实际路径。原始会话日志的冻结时间以包内 `MANIFEST.md` 为准。

## 一、目录

- 项目工作区（simo）：`E:\dsh_home\workspaces\agent`
- 框架仓：`E:\dsh_home\workspaces\agent\moxian-framework`
- 交接分支工作目录：`E:\dsh_home\handover\simo-round7-20261216`
- 交接包输出目录：`E:\dsh_home\handover\simo-round7-20261216\handover\2026-12-16-round7`
- 阶段 1 暂存目录：`E:\dsh_home\handover\round7-package-stage`
- 原始会话日志根目录：`E:\dsh_home\sessions\--E-dsh_home-workspaces-agent--`

阶段 1 开始时暂存目录不存在，由本次打包新建，打包结束后保留。交接包文件先写入暂存目录，再压缩为交接包单文件。交接分支工作目录在本次打包中只新增 `handover/2026-12-16-round7/` 下的四个文件，没有修改其它文件，也没有提交或推送。

## 二、仓库与提交

- 项目仓（simo）远端 origin：`git@github.com:YJM1024/simo.git`
- 框架仓远端 origin：`git@github.com:YJM1024/moxian-framework.git`
- `origin/main`：`940cddc41561233efe7b90f231c4607f0669ce9b`
- 交接分支 `handover/round7-20261216`：当前提交 `940cddc41561233efe7b90f231c4607f0669ce9b`，与基线相同，尚未产生新提交
- 本地 main：`54c2448cae583fb13de5d8c6c6245a2da7417290`
- 框架仓 main 与 origin/main：`f142ecec0b60fd94849dc8de69cae95d99ac0109`

本次用 git 只读命令核对提交关系，没有执行 fetch，结果以本地已存的 `origin/main` 引用为准。`git rev-list --left-right --count origin/main...main` 输出 `242 11`，即本地 main 有 11 个提交不在 origin/main，origin/main 有 242 个提交不在本地 main。交接分支从远端 main `940cddc41561233efe7b90f231c4607f0669ce9b` 新建，当前提交与基线相同，尚未产生新提交。本包测试循环材料取自当前项目工作区 `E:\dsh_home\workspaces\agent`，交接分支只在新增的 `handover/2026-12-16-round7/` 目录放本包，不包含本地 main 的独有提交，也不把测试循环文档、脚本、规格或 `.tmp` 放到仓库正常路径。该分支是交接快照，不能直接合并进项目主分支来期待获得这些文件。

交接分支工作目录由 `E:\dsh_home\workspaces\agent\.git\worktrees\simo-round7-20261216` 管理。该工作目录中不存在本包 `test-loop/` 所列的测试循环文档、`scripts/loop-*`、`specs/changes/CHG-FILE-*` 与 `.tmp` 路径，`AGENTS.md`、`docs/process/ARTIFACTS.md` 与 `scripts/README.md` 的同名文件大小也和项目工作区不同。本包这些材料取自项目工作区当前内容，交接分支的正常路径中没有这些文件。

## 三、工具环境

- Node：`E:\dsh_home\dsh-runtimes\dsh-primary-runtime\dependencies\node\bin\node.exe`，版本 v24.22.3
- PowerShell：`C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`，版本 5.1.26100.10248
- Git：`E:\dsh_home\tools\PortableGit\cmd\git.exe`

Node 不在本会话的 PATH 中，调用固定统计脚本需要使用上面的绝对路径。本会话的 PATH 中没有 `pwsh`，`C:\Program Files\PowerShell\7\pwsh.exe` 也不存在，可用的 PowerShell 解释器是 5.1。Git 可执行文件存在，但本会话的 PATH 中没有 git，调用时需要使用绝对路径。

## 四、框架路径

`SIMO_FRAMEWORK_ROOT` 在本会话进程、Windows 用户级与机器级均为空。实际框架目录是 `E:\dsh_home\workspaces\agent\moxian-framework`。项目 `AGENTS.md` 所述默认路径 `../moxian-framework` 对应 `E:\dsh_home\workspaces\moxian-framework`，该目录不存在，默认路径在本机不成立。

## 五、原始会话日志

日志根目录为 `E:\dsh_home\sessions\--E-dsh_home-workspaces-agent--`，每个会话目录中只有 `session.v4.jsonl.zstd`。包内共 17 份日志，其中 16 份计入全口径的 16 个会话，另 1 份是报告核验会话 `run7r-report-verify`（`2bf13185-3b5a-4ba9-8319-1c95287c3ead`），不在这 16 个会话内。原始会话日志的冻结时间以包内 `MANIFEST.md` 为准，日志按冻结快照原样复制，内容未改、未转写。`main` 的计入请求数为 88，属于结算口径；其日志在统计截止后继续追加了报告核验、交接审计和本次交接操作，是更大的超集，479 个请求和 91,556,897 token 只适用于 `2026-12-16T00:52:56.118+08:00` 的统计时间窗。标签、原始会话目录、计入请求数、冻结字节数、修改时间与 SHA256 见 `MANIFEST.md`。

## 六、打包范围与排除

`.tmp/r6*` 与 `.tmp/r7*` 顶层目录合计 3,401,841,216 字节（3.17 GiB）。其中名为 `decode` 的解码缓存目录（多数位于 `engine/decode`）合计 3,348,280,153 字节，`decode-tool` 目录为 32,915,553 字节，两类解码缓存合计 3,381,195,706 字节，占 99.4%；其余 20,645,510 字节是其它文件。这一块不是代码仓库副本，不进入交接包。交接包只纳入任务列明的文档、变更规格、第 7 轮小体量证据和第 6 轮对照小文件，没有纳入任何 engine/、decode/ 或 decode-tool/ 缓存目录，也没有纳入根目录 HANDOFF.md、历史交接包、旧第 7 轮 CHG-FILE-177 与 CHG-FILE-178 材料、.git、node_modules、构建产物和凭证文件。交接包 `test-loop/` 共 196 个文件、8,531,676 字节，`sessions/` 共 17 个文件、25,545,358 字节，`round7-handover-20261216.zip` 内共 216 个文件。

## 七、路径差异与对照材料

包内材料相对任务清单有两处根路径差异和一处临时目录差异，均已按实际路径纳入，第 6 轮九类基线也已补入。下面列出这些差异与第 6 轮对照材料的纳入范围。原项目文件均未改动。

- `TASK-BOARD.md` 实际位于 `docs/plan/TASK-BOARD.md`，`FRAMEWORK-TEST-LOOP-ARCHIVE.md` 实际位于 `docs/process/FRAMEWORK-TEST-LOOP-ARCHIVE.md`，均已按实际相对路径纳入。
- 任务清单中的 `.tmp/r7-config` 不存在，实际目录为 `.tmp/r7r-config`，已按实际路径纳入其 3 个文件。
- 第 7 轮报告引用的 `.tmp/r6-metrics/structure.json` 已纳入，同目录的 `structure.md` 与 `analyze-r6.mjs` 也一并纳入；该目录的 `decode/`、`decode-tool/` 缓存及其它非基线文件未纳入。`.tmp/r7-settle/data/structure.json` 的 `baseline` 字段记录了该来源和基线总量 10,079,925。

第 6 轮对照材料纳入 `.tmp/r6-report` 的 5 个现有报告文件和 `.tmp/r6-settle` 的 `report.md` 与 `data/` 顶层 4 个文件（`report.md`、`requests.jsonl`、`sessions.json`、`summary.json`），合计 5 个文件；源目录 `.tmp/r6-settle` 另有 19 个 `.mjs` 脚本、11 个非脚本输出（`actions-final.jsonl`、`main-notext.txt`、`main-prev.txt`、`new-actions.txt`、`new-actions-u.md`、`previous-summary.md`、`requests-final.json`、`requests-final.md`、`requests-final-report.md`、`savings-audit.json`、`savings-audit.md`）与 `data/engine/` 缓存未纳入。第 6 轮对照同时纳入 `.tmp/r6-metrics` 的 `structure.json`、`structure.md`、`analyze-r6.mjs` 3 个文件。第 7 轮前置改动材料纳入 `.tmp/r7-prechange/` 下除 engine 与 decode 缓存外的 91 个文件，包括 `change-record.md`、`verify.md` 与 `tests/` 下的测试输出；这些测试输出的 engine/decode 缓存未纳入。包内不包含这些目录下的任何 engine、decode 或 decode-tool 缓存。
