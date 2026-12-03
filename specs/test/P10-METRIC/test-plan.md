# P10 · 指标 测试计划

状态：**执行证据已回写（2026-12-04；冻结候选 `1a8c67c2` 的 P10 同 SHA 双平台 PRD 场景 6/6 pass，域级边界 3 partial；AC 12/12 full）** — AC 执行率与追溯覆盖率分开统计；P10 当前追溯为 6 covered / 0 partial / 0 gap。
> 产品域 spec：[`../../product/P10-METRIC/spec.md`](../../product/P10-METRIC/spec.md)；TREE：[`../../../docs/product/TREE.md`](../../../docs/product/TREE.md)；TRACEABILITY：[`../../../docs/product/TRACEABILITY.md`](../../../docs/product/TRACEABILITY.md)。

<!-- EVIDENCE-SUMMARY-20261204 -->
> **2026-12-04 独立真实浏览器证据**：旧候选 `7a8a16dadd99c0f118372377fd7d5ecc55c2fc67` 的 macOS 与 Windows Chrome 158 均通过 12/12；冻结候选 `1a8c67c2fab14108fa708358ed0d0d02a5739f9c` 的 P10 同 SHA 场景也完整通过。真实任务/消息样本、p50/p90、7/30 天对比、告警阈值持久化与 CSV 下载均已回读；冻结候选原件、CSV 与截图定位由[十域验收记录](../ten-domain-acceptance.md)索引。整站 Windows 唯一失败属于 P1 依赖启动 500ms SLO，不影响 P10 的 12/12 full。PRD 场景用例 **6 pass / 0 partial / 0 missing**；域级边界 **0 pass / 3 partial / 0 missing**。六类追溯产物在当前 [CHG-LEGACY-P10-METRIC 补充](../../changes/CHG-LEGACY-P10-METRIC/spec.md#p10-current-prd-ac)逐项映射；P10 当前为 6 covered / 0 partial / 0 gap。

| PRD / AC | 真实浏览器结果 | 证据定位 |
|---|---|---|
| METRIC-001-01/02 | full / full | 空窗口、真实指标、服务错/403/离线与恢复；`p10-001`, `004`, `011`–`014` |
| METRIC-002-01/02 | full / full | 完成/取消任务真实分子分母及零样本边界；`p10-005`, `010` |
| METRIC-003-01/02 | full / full | 回复与 TTFT 真实 p50/p90、错误/403/离线与重试；`p10-006`, `011`–`013` |
| METRIC-004-01/02 | full / full | 7d/30d 切换、时区、今日 partial、375px 与键盘；`p10-004`, `007`, `015` |
| METRIC-005-01/02 | full / full | 明细真实样本、失败隐藏旧数据、重试恢复；`p10-008`, `016`–`017` |
| METRIC-006-01/02 | full / full | CSV 下载、真实窗口比较、真实阈值告警持久化、禁止错误/403 导出；`p10-009`, `018` |
| 截图与 CSV | — | 同 SHA 的浏览器报告、截图与 CSV 由[十域验收记录](../ten-domain-acceptance.md)索引；CSV 为 `simo-metrics-7d-Asia-Shanghai.csv`（218 bytes） |

## 1. 范围与证据口径

- 覆盖本域 6 个 PRD；每个 PRD 至少一个主用例，另设空/错误/权限 3 个域级用例。
- 自动化层级：component / integration / E2E；已有 Vitest 与 CDP E2E 执行，**CI 仍未接线**。
- 证据：没有实际执行记录就写 `missing`；存在旧测试计划只能写“文件存在，未执行”，不得写“通过”。
- 数据：隔离 fixture + mock；不读取生产数据库/真实用户文件。
- 不跳过：标 `skip` 的用例必须在“当前证据”说明原因与 owner；无原因视为未覆盖。

## 2. 用例

<a id="tc-p10-001"></a>
#### TC-P10-001 · PRD-METRIC-001 系统性能指标

- 对应 PRD：`PRD-METRIC-001`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从指标入口定位“系统性能指标”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-METRIC-001-01` 主路径通过；`AC-METRIC-001-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：component/integration + real-browser E2E（独立 Chrome 158）
- 当前证据：**pass** — `AC-METRIC-001-01/02` 独立 Chrome 158 全通过：真实会话/任务/消息样本形成指标，空态、服务错误、403、离线与重试恢复均验证。截图 `p10-001`, `p10-004`, `p10-011`–`p10-014`；报告见本文件证据汇总。
- 实现状态：`implemented`

<a id="tc-p10-002"></a>
#### TC-P10-002 · PRD-METRIC-002 任务质量指标

- 对应 PRD：`PRD-METRIC-002`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从指标入口定位“任务质量指标”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-METRIC-002-01` 主路径通过；`AC-METRIC-002-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：component/integration + real-browser E2E（独立 Chrome 158）
- 当前证据：**pass** — `AC-METRIC-002-01/02` 独立 Chrome 158 全通过：由真实完成/取消任务核对完成率分子分母，并验证零样本边界不造假。截图 `p10-005`, `p10-010`；报告见本文件证据汇总。
- 实现状态：`implemented`

<a id="tc-p10-003"></a>
#### TC-P10-003 · PRD-METRIC-003 延迟 p50/p90

- 对应 PRD：`PRD-METRIC-003`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从指标入口定位“延迟 p50/p90”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-METRIC-003-01` 主路径通过；`AC-METRIC-003-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：component/integration + real-browser E2E（独立 Chrome 158）
- 当前证据：**pass** — `AC-METRIC-003-01/02` 独立 Chrome 158 全通过：真实采样显示回复与 TTFT p50/p90；服务错误、403 与离线状态区分，重试后恢复。截图 `p10-006`, `p10-011`–`p10-013`；报告见本文件证据汇总。
- 实现状态：`implemented`

<a id="tc-p10-004"></a>
#### TC-P10-004 · PRD-METRIC-004 7/30 天窗口与 partial

- 对应 PRD：`PRD-METRIC-004`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从指标入口定位“7/30 天窗口与 partial”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-METRIC-004-01` 主路径通过；`AC-METRIC-004-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：component/integration + real-browser E2E（独立 Chrome 158）
- 当前证据：**pass** — `AC-METRIC-004-01/02` 独立 Chrome 158 全通过：真实 7 天/30 天窗口切换，核对时区、当日未完整状态、窄屏无外溢且键盘可达。截图 `p10-004`, `p10-007`, `p10-015`；报告见本文件证据汇总。
- 实现状态：`implemented`

<a id="tc-p10-005"></a>
#### TC-P10-005 · PRD-METRIC-005 明细表与口径说明

- 对应 PRD：`PRD-METRIC-005`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从指标入口定位“明细表与口径说明”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-METRIC-005-01` 主路径通过；`AC-METRIC-005-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：component/integration + real-browser E2E（独立 Chrome 158）
- 当前证据：**pass** — `AC-METRIC-005-01/02` 独立 Chrome 158 全通过：真实样本按日列入明细；错误时隐藏旧数据，重试后恢复。截图 `p10-008`, `p10-016`, `p10-017`；报告见本文件证据汇总。
- 实现状态：`implemented`

<a id="tc-p10-006"></a>
#### TC-P10-006 · PRD-METRIC-006 导出·对比·告警

- 对应 PRD：`PRD-METRIC-006`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从指标入口定位“导出·对比·告警”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-METRIC-006-01` 主路径通过；`AC-METRIC-006-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：integration + real-browser E2E（独立 Chrome 158）
- 当前证据：**pass** — `AC-METRIC-006-01/02` 全通过；导出真实 CSV（`simo-metrics-7d-Asia-Shanghai.csv`, 218 bytes），验证窗口对比、以真实样本触发告警、阈值配置持久化及错误/403 时禁止导出旧数据。CSV 与截图由[十域验收记录](../ten-domain-acceptance.md)索引。
- 实现状态：`implemented`（追溯覆盖 covered，产物链见 [当前 PRD AC 补充](../../changes/CHG-LEGACY-P10-METRIC/spec.md#p10-current-prd-ac)）


### 2.x 域级边界用例

<a id="tc-p10-e1"></a>
#### TC-P10-E1 · 空/加载

- 对应 PRD：本域 P0 功能点
- 前置：空数据与加载中状态 的隔离 fixture。
- 步骤：1）准备对应条件；2）执行主路径或越权路径；3）检查提示、数据与恢复。
- 断言：空态可见，加载不闪烁；加载结束进入正确状态；不展示假 0。
- 自动化层级：component/integration（待接线）
- 当前证据：**partial** — 真浏览器 AC-METRIC-001-02 与 006-02 覆盖指标空窗口和导出边界；独立域级边界用例尚未覆盖各数据子域全部空/加载组合，保持 partial。

<a id="tc-p10-e2"></a>
#### TC-P10-E2 · 错误/恢复

- 对应 PRD：本域 P0 功能点
- 前置：接口失败、超时或权限不足 的隔离 fixture。
- 步骤：1）准备对应条件；2）执行主路径或越权路径；3）检查提示、数据与恢复。
- 断言：错误提示可见，重试/返回可用；失败不写脏数据、不重复提交。
- 自动化层级：component/integration（待接线）
- 当前证据：**partial** — 真浏览器 AC-METRIC-001-02/003-02/005-02/006-02 验证服务错误、403、离线、旧明细隐藏、导出禁止及重试；独立边界用例尚未覆盖超时组合，保持 partial。

<a id="tc-p10-e3"></a>
#### TC-P10-E3 · 响应式/键盘/权限

- 对应 PRD：本域 P0 功能点
- 前置：375px、键盘与权限边界 的隔离 fixture。
- 步骤：1）准备对应条件；2）执行主路径或越权路径；3）检查提示、数据与恢复。
- 断言：无横向溢出；键盘可完成主路径；越权被默认拒绝。
- 自动化层级：component/integration（待接线）
- 当前证据：**partial** — 真浏览器 AC-METRIC-004-02 验证 375px 无横向溢出及键盘操作；AC-METRIC-006-02 验证权限拒绝导出；独立边界用例仍缺覆盖面，保持 partial。


## 3. 验收映射（A1–A8）

| A | 覆盖用例 | 说明 |
|---|---|---|
| A1 | 每个 PRD 的 `TC-P10-NNN` | P0 主路径逐项执行；证据见各用例“当前证据”，未覆盖项仍 missing |
| A2 | `TC-P10-E1` / `TC-P10-E2` | 空/加载/错误/权限反馈 |
| A3 | `TC-P10-E3` | 键盘/焦点；纯后端域 N/A |
| A4 | `TC-P10-E3` | 375px；纯后端域 N/A |
| A5 | 所有用例 | 无假 0/假成功；未实现项标注 |
| A6 | `TC-P10-E3` + 权限相关 PRD | 默认拒绝/隔离 |
| A7 | 本文件 §4 | unimplemented 不进入通过统计 |
| A8 | 本表 + §4 | 每项有证据/缺口字段 |

## 4. 未实现与缺口

- **功能实现状态**：6 项 PRD 均有可运行实现；实现轴与追溯覆盖轴分开计算。
- **用例级证据**：6 个 PRD 场景 **pass 6 / partial 0 / missing 0**；3 个域级边界 **pass 0 / partial 3 / missing 0**。
- **AC 场景执行**：12/12 条 AC 为 `passed` 且 `scope=full`。追溯覆盖为 **6 covered / 0 partial / 0 gap**；域级异常态边界的三个独立用例仍标 partial，不替代 AC 矩阵。
- **功能边界**：独立域级边界矩阵尚未完整覆盖；不能把 AC 场景通过率误读为全产物追溯覆盖率。
- **证据**：独立 macOS 与 Windows Chrome 158，SHA `7a8a16dadd99c0f118372377fd7d5ecc55c2fc67`；macOS 验证真实 CSV `simo-metrics-7d-Asia-Shanghai.csv`，两平台截图由[十域验收记录](../ten-domain-acceptance.md)索引。
- **复跑入口**：`node frontend/e2e/five/build.mjs <out>/build`；`node frontend/e2e/five/isolated.mjs <out>/build/build.json <out>/browser 43010 p10`。复跑结果按 SHA 追加到[十域验收记录](../ten-domain-acceptance.md)。

## 5. 执行后的回写

1. 每个用例记录命令、环境、时间、结果（pass/fail/skip+原因）。
2. 结果写回本文件“当前证据”，并在 `../../../docs/product/TRACEABILITY.md` 更新覆盖状态。
3. 失败必须开缺陷/变更包；不得只改测试断言来“通过”。

> **冻结候选状态**：`1a8c67c2fab14108fa708358ed0d0d02a5739f9c` 的 P10 双平台场景已全通过；冻结候选索引和截图定位见 [`ten-domain-acceptance.md`](../ten-domain-acceptance.md)。整站剩余失败仅为 P1 依赖启动 500ms SLO。
