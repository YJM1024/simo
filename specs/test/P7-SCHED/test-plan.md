# P7 · 调度 测试计划

状态：**执行证据已回写（2026-12-04；冻结候选 `1a8c67c2` 的 P7 同 SHA 双平台 PRD 场景 5/5 pass，域级边界 3 partial；AC 10/10 full）** — AC 执行率与追溯覆盖率分开统计；P7 当前追溯为 5 covered / 0 partial / 0 gap。
> 产品域 spec：[`../../product/P7-SCHED/spec.md`](../../product/P7-SCHED/spec.md)；TREE：[`../../../docs/product/TREE.md`](../../../docs/product/TREE.md)；TRACEABILITY：[`../../../docs/product/TRACEABILITY.md`](../../../docs/product/TRACEABILITY.md)。

<!-- EVIDENCE-SUMMARY-20261204 -->
> **2026-12-04 真实浏览器证据**：旧候选 `7a8a16dadd99c0f118372377fd7d5ecc55c2fc67` 的 macOS 与 Windows Chrome 158 均通过 10/10；冻结候选 `1a8c67c2fab14108fa708358ed0d0d02a5739f9c` 的 P7 同 SHA 场景也完整通过，最终跨域原件由[十域验收记录](../ten-domain-acceptance.md)索引。冻结候选整站 Windows 唯一失败属于 P1 依赖启动 500ms SLO，不影响 P7 的 10/10 full。PRD 场景用例 **5 pass / 0 partial / 0 missing**；域级边界 **0 pass / 3 partial / 0 missing**。六类追溯产物在当前 [CHG-LEGACY-P7-SCHED 补充](../../changes/CHG-LEGACY-P7-SCHED/spec.md#p7-current-ac核验补充)逐项映射；P7 当前为 5 covered / 0 partial / 0 gap。
>
> **2026-11-21 补充**：新增 `TestP7ScheduleEmptyAndNotFoundContract`（`backend/cmd/simo/contract_edges_test.go`），覆盖空调度列表、未知 id 的 GET/PATCH/DELETE/run-now 404 JSON、非法 JSON 400；E1、E2 由 missing 升为 partial。该测试不覆盖前端空/错误态、不覆盖权限/375，不升级 PRD covered。

## 1. 范围与证据口径

- 覆盖本域 5 个 PRD；每个 PRD 至少一个主用例，另设空/错误/权限 3 个域级用例。
- 自动化层级：component / integration / E2E；当前仅登记目标层级，**尚未接线到 CI**。
- 证据：没有实际执行记录就写 `missing`；存在旧测试计划只能写“文件存在，未执行”，不得写“通过”。
- 数据：隔离 fixture + mock；不读取生产数据库/真实用户文件。
- 不跳过：标 `skip` 的用例必须在“当前证据”说明原因与 owner；无原因视为未覆盖。

## 2. 用例

<a id="tc-p7-001"></a>
#### TC-P7-001 · PRD-SCHED-001 定时任务 CRUD

- 对应 PRD：`PRD-SCHED-001`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从调度入口定位“定时任务 CRUD”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-SCHED-001-01` 主路径通过；`AC-SCHED-001-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：integration + real-browser E2E（Chrome 158）
- 当前证据：**pass** — `AC-SCHED-001-01` 与 `AC-SCHED-001-02` 在独立 SHA `7a8a16dadd99c0f118372377fd7d5ecc55c2fc67f842439456bfaae6ba742737dd7d4e5b5` 全通过；真实创建/编辑/删除及空列表、接口错误/重试路径，截图 `p7-001`, `p7-002`, `p7-011`, `p7-012`。报告 [十域验收记录](../ten-domain-acceptance.md)。
- 实现状态：`implemented`（冻结候选产品 AC 已在真浏览器验证；追溯覆盖 covered）

<a id="tc-p7-002"></a>
#### TC-P7-002 · PRD-SCHED-002 列表与下次运行时间

- 对应 PRD：`PRD-SCHED-002`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从调度入口定位“列表与下次运行时间”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-SCHED-002-01` 主路径通过；`AC-SCHED-002-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：integration + real-browser E2E（Chrome 158）
- 当前证据：**pass** — `AC-SCHED-002-01/02` 全通过；真实列表、下次运行时间、空列表、接口错误恢复均可见。证据截图 `p7-001`, `p7-003`, `p7-011`, `p7-012`，报告 [十域验收记录](../ten-domain-acceptance.md)。
- 实现状态：`implemented`（追溯覆盖 covered）

<a id="tc-p7-003"></a>
#### TC-P7-003 · PRD-SCHED-003 立即运行与幂等

- 对应 PRD：`PRD-SCHED-003`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从调度入口定位“立即运行与幂等”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-SCHED-003-01` 主路径通过；`AC-SCHED-003-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：integration + real-browser E2E（Chrome 158）
- 当前证据：**pass** — `AC-SCHED-003-01/02` 全通过；立即运行后以 HTTP 无缓存轮询实际终态；重复触发仅产生一次运行，取消/错误恢复路径通过。证据截图 `p7-004`, `p7-014`；报告 [十域验收记录](../ten-domain-acceptance.md)。
- 实现状态：`implemented`（追溯覆盖 covered）

<a id="tc-p7-004"></a>
#### TC-P7-004 · PRD-SCHED-004 重复规则与时区

- 对应 PRD：`PRD-SCHED-004`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从调度入口定位“重复规则与时区”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-SCHED-004-01` 主路径通过；`AC-SCHED-004-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：integration + real-browser E2E（Chrome 158）
- 当前证据：**pass** — `AC-SCHED-004-01/02` 全通过；界面配置 cron 与时区、可见下次运行时间，非法时区显示可恢复错误。证据截图 `p7-003`, `p7-005`, `p7-006`, `p7-007`；报告 [十域验收记录](../ten-domain-acceptance.md)。
- 实现状态：`implemented`（追溯覆盖 covered）

<a id="tc-p7-005"></a>
#### TC-P7-005 · PRD-SCHED-005 失败·重试·通知

- 对应 PRD：`PRD-SCHED-005`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从调度入口定位“失败·重试·通知”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-SCHED-005-01` 主路径通过；`AC-SCHED-005-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：integration + real-browser E2E（Chrome 158）
- 当前证据：**pass** — `AC-SCHED-005-01/02` 全通过；触发真实失败、从会话入口读取持久通知、重试后回读结果，并验证进程重启后回执仍在且无重复通知。证据截图 `p7-008`–`p7-010`, `p7-015`；报告 [十域验收记录](../ten-domain-acceptance.md)。
- 实现状态：`implemented`（追溯覆盖 covered）


### 2.x 域级边界用例

<a id="tc-p7-e1"></a>
#### TC-P7-E1 · 空/加载

- 对应 PRD：本域 P0 功能点
- 前置：空数据与加载中状态 的隔离 fixture。
- 步骤：1）准备对应条件；2）执行主路径或越权路径；3）检查提示、数据与恢复。
- 断言：空态可见，加载不闪烁；加载结束进入正确状态；不展示假 0。
- 自动化层级：integration（API 级，未接线）
- 当前证据：**partial** — 独立真实浏览器检查 AC-SCHED-001-02 (`7a8a16dadd99c0f118372377fd7d5ecc55c2fc67`) 验证空列表与错误恢复，截图 `p7-001`。综合本域多个 AC，边界用例没有单独完整覆盖全部 loading 与权限条件，保持 partial。

<a id="tc-p7-e2"></a>
#### TC-P7-E2 · 错误/恢复

- 对应 PRD：本域 P0 功能点
- 前置：接口失败、超时或权限不足 的隔离 fixture。
- 步骤：1）准备对应条件；2）执行主路径或越权路径；3）检查提示、数据与恢复。
- 断言：错误提示可见，重试/返回可用；失败不写脏数据、不重复提交。
- 自动化层级：integration（API 级，未接线）
- 当前证据：**partial** — 独立真实浏览器检查 AC-SCHED-001-02/002-02/005-02 验证接口失败提示、重试恢复与失败通知；边界用例本身未覆盖数据库故障/超时矩阵，保持 partial。

<a id="tc-p7-e3"></a>
#### TC-P7-E3 · 响应式/键盘/权限

- 对应 PRD：本域 P0 功能点
- 前置：375px、键盘与权限边界 的隔离 fixture。
- 步骤：1）准备对应条件；2）执行主路径或越权路径；3）检查提示、数据与恢复。
- 断言：无横向溢出；键盘可完成主路径；越权被默认拒绝。
- 自动化层级：integration（API 级，未接线）
- 当前证据：**partial** — 独立真实浏览器截图 `p7-013` 验证 375px 与键盘状态；完整权限边界尚未独立覆盖，保持 partial。


## 3. 验收映射（A1–A8）

| A | 覆盖用例 | 说明 |
|---|---|---|
| A1 | 每个 PRD 的 `TC-P7-NNN` | P0 主路径逐项执行；证据见各用例“当前证据” |
| A2 | `TC-P7-E1` / `TC-P7-E2` | 空/加载/错误/权限反馈 |
| A3 | `TC-P7-E3` | 键盘/焦点；纯后端域 N/A |
| A4 | `TC-P7-E3` | 375px；纯后端域 N/A |
| A5 | 所有用例 | 无假 0/假成功；未实现项标注 |
| A6 | `TC-P7-E3` + 权限相关 PRD | 默认拒绝/隔离 |
| A7 | 本文件 §4 | unimplemented 不进入通过统计 |
| A8 | 本表 + §4 | 每项有证据/缺口字段 |

## 4. 未实现与缺口

- **功能实现状态**：5 项 PRD 均有可运行实现；此为实现轴，不代表追溯覆盖已闭环。
- **用例级证据**：5 个 PRD 场景 **pass 5 / partial 0 / missing 0**；3 个域级边界 **pass 0 / partial 3 / missing 0**。
- **AC 场景执行**：10/10 条 AC 为 `passed` 且 `scope=full`。追溯覆盖为 **5 covered / 0 partial / 0 gap**；域级异常态边界的三个独立用例仍标 partial，不替代 AC 矩阵。
- **未覆盖**：域级权限与数据库超时组合矩阵尚未逐项独立完成；不得把 AC 场景通过率误读为全产物追溯覆盖率。
- **证据**：独立 macOS Chrome 158，SHA `7a8a16dadd99c0f118372377fd7d5ecc55c2fc67f842439456bfaae6ba742737dd7d4e5b5`；截图由[十域验收记录](../ten-domain-acceptance.md)索引。调度真实状态使用无缓存 HTTP 轮询确认。
- **复跑入口**：`node frontend/e2e/five/build.mjs <out>/build`；`node frontend/e2e/five/isolated.mjs <out>/build/build.json <out>/browser 43010 p7`。复跑结果按 SHA 追加到[十域验收记录](../ten-domain-acceptance.md)。

## 5. 执行后的回写

1. 每个用例记录命令、环境、时间、结果（pass/fail/skip+原因）。
2. 结果写回本文件“当前证据”，并在 `../../../docs/product/TRACEABILITY.md` 更新覆盖状态。
3. 失败必须开缺陷/变更包；不得只改测试断言来“通过”。

> **冻结候选状态**：`1a8c67c2fab14108fa708358ed0d0d02a5739f9c` 的 P7 双平台场景已全通过；冻结候选索引和截图定位见 [`ten-domain-acceptance.md`](../ten-domain-acceptance.md)。整站剩余失败仅为 P1 依赖启动 500ms SLO。
