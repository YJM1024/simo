# P9 · 工具与能力 测试计划

状态：**active（2026-12-04：P9 的 7 个 PRD / 14 条 AC 在独立 Chrome 场景 14/14 full；Windows 冻结结果待 QA 回填）** — 产品实现、AC 执行与产物追溯分别核对。
> 产品域 spec：[`../../product/P9-TOOL/spec.md`](../../product/P9-TOOL/spec.md)；TREE：[`../../../docs/product/TREE.md`](../../../docs/product/TREE.md)；TRACEABILITY：[`../../../docs/product/TRACEABILITY.md`](../../../docs/product/TRACEABILITY.md)；独立验收索引：[`../../../docs/product/TRACEABILITY.md`](../../../docs/product/TRACEABILITY.md)。

## 1. 范围与证据口径

- 覆盖本域 7 个 PRD；每个 PRD 至少一个主用例，另设空/错误/权限 3 个域级用例。
- 自动化层级：component / integration / E2E；当前仅登记目标层级，**尚未接线到 CI**。
- 证据：没有实际执行记录就写 `missing`；存在旧测试计划只能写“文件存在，未执行”，不得写“通过”。
- 数据：隔离 fixture + mock；不读取生产数据库/真实用户文件。
- 不跳过：标 `skip` 的用例必须在“当前证据”说明原因与 owner；无原因视为未覆盖。

## 2. 用例

<a id="tc-p9-001"></a>
#### TC-P9-001 · PRD-TOOL-001 工具注册·执行·审计

- 对应 PRD：`PRD-TOOL-001`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从工具与能力入口定位“工具注册·执行·审计”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-TOOL-001-01` 主路径通过；`AC-TOOL-001-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：Vitest unit + integration；isolated Chrome E2E；本地服务/SQLite/真实无害工具运行证明。
- 当前证据：**full** — AC-TOOL-001-01/02 full。注册、启停、同 capability ID 执行、approval ID、持久回执/审计关联，以及空/加载/500/403、真实权限拒绝、重试和唯一副作用均通过。独立报告见 [`p9-runtime-header-refresh.k8B0P9`](../../../../验收记录/司墨后五域-20261203/qa/p9-runtime-header-refresh.k8B0P9/browser/p9/report.json)。
- 实现状态：`implemented`

<a id="tc-p9-002"></a>
#### TC-P9-002 · PRD-TOOL-002 权限·审批·沙盒

- 对应 PRD：`PRD-TOOL-002`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从工具与能力入口定位“权限·审批·沙盒”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-TOOL-002-01` 主路径通过；`AC-TOOL-002-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：Vitest unit + integration；isolated Chrome E2E；本地服务/SQLite/真实无害工具运行证明。
- 当前证据：**full** — AC-TOOL-002-01 full; AC-TOOL-002-02 full。真实授权执行与拒绝、重试读回及权限拒绝路径已验。 同候选 Chrome 与本机 API/原生链路的复验命令见 [`../../../docs/product/TRACEABILITY.md`](../../../docs/product/TRACEABILITY.md)。
- 实现状态：`implemented`

<a id="tc-p9-003"></a>
#### TC-P9-003 · PRD-TOOL-003 Skills 发现与加载

- 对应 PRD：`PRD-TOOL-003`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从工具与能力入口定位“Skills 发现与加载”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-TOOL-003-01` 主路径通过；`AC-TOOL-003-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：Vitest unit + integration；isolated Chrome E2E；本地服务/SQLite/真实无害工具运行证明。
- 当前证据：**full** — AC-TOOL-003-01 full; AC-TOOL-003-02 full。本机 Skills 扫描、启用、详情内容、缺文件禁用原因与恢复已验。 同候选 Chrome 与本机 API/原生链路的复验命令见 [`../../../docs/product/TRACEABILITY.md`](../../../docs/product/TRACEABILITY.md)。
- 实现状态：`implemented`

<a id="tc-p9-004"></a>
#### TC-P9-004 · PRD-TOOL-005 CLI 工具白名单

- 对应 PRD：`PRD-TOOL-005`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从工具与能力入口定位“CLI 工具白名单”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-TOOL-005-01` 主路径通过；`AC-TOOL-005-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：Vitest unit + integration；isolated Chrome E2E；本地服务/SQLite/真实无害工具运行证明。
- 当前证据：**full** — AC-TOOL-005-01 full; AC-TOOL-005-02 full。已注册无害 CLI 的真实执行、审批与拒绝边界已验证。 同候选 Chrome 与本机 API/原生链路的复验命令见 [`../../../docs/product/TRACEABILITY.md`](../../../docs/product/TRACEABILITY.md)。
- 实现状态：`implemented`

<a id="tc-p9-005"></a>
#### TC-P9-005 · PRD-TOOL-004 MCP 接入

- 对应 PRD：`PRD-TOOL-004`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从工具与能力入口定位“MCP 接入”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-TOOL-004-01` 主路径通过；`AC-TOOL-004-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：Vitest unit + integration；isolated Chrome E2E；本地服务/SQLite/真实无害工具运行证明。
- 当前证据：**full** — AC-TOOL-004-01 full; AC-TOOL-004-02 full。可信本机 MCP stdio 握手/工具发现/审批执行及连接失败、重试已验。 同候选 Chrome 与本机 API/原生链路的复验命令见 [`../../../docs/product/TRACEABILITY.md`](../../../docs/product/TRACEABILITY.md)。
- 实现状态：`implemented`

<a id="tc-p9-006"></a>
#### TC-P9-006 · PRD-TOOL-006 联网搜索与抓取

- 对应 PRD：`PRD-TOOL-006`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从工具与能力入口定位“联网搜索与抓取”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-TOOL-006-01` 主路径通过；`AC-TOOL-006-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：Vitest unit + integration；isolated Chrome E2E；本地服务/SQLite/真实无害工具运行证明。
- 当前证据：**full** — AC-TOOL-006-01 full; AC-TOOL-006-02 full。已执行真实授权公网搜索与抓取样本，包含失败/权限拒绝后恢复路径。 同候选 Chrome 与本机 API/原生链路的复验命令见 [`../../../docs/product/TRACEABILITY.md`](../../../docs/product/TRACEABILITY.md)。
- 实现状态：`implemented`

<a id="tc-p9-007"></a>
#### TC-P9-007 · PRD-TOOL-007 能力目录 L0–L3

- 对应 PRD：`PRD-TOOL-007`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从工具与能力入口定位“能力目录 L0–L3”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-TOOL-007-01` 主路径通过；`AC-TOOL-007-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：Vitest unit + integration；isolated Chrome E2E；本地服务/SQLite/真实无害工具运行证明。
- 当前证据：**full** — AC-TOOL-007-01 full; AC-TOOL-007-02 full。L0–L3、分页、空节点/禁用态和 L3 schema/content 已验证。 同候选 Chrome 与本机 API/原生链路的复验命令见 [`../../../docs/product/TRACEABILITY.md`](../../../docs/product/TRACEABILITY.md)。
- 实现状态：`implemented`


### 2.x 域级边界用例

<a id="tc-p9-e1"></a>
#### TC-P9-E1 · 空/加载

- 对应 PRD：本域 P0 功能点
- 前置：空数据与加载中状态 的隔离 fixture。
- 步骤：1）准备对应条件；2）执行主路径或越权路径；3）检查提示、数据与恢复。
- 断言：空态可见，加载不闪烁；加载结束进入正确状态；不展示假 0。
- 自动化层级：isolated Chrome + 本机服务
- 当前证据：**full（补充边界）** — AC-TOOL-001-02 在 Chrome 中实际搜索到空目录、保持目录请求在途并观察 loading；首轮结果和截图见其独立报告。旧 action registry contract 仅作为历史 API 证据。

<a id="tc-p9-e2"></a>
#### TC-P9-E2 · 错误/恢复

- 对应 PRD：本域 P0 功能点
- 前置：接口失败、超时或权限不足 的隔离 fixture。
- 步骤：1）准备对应条件；2）执行主路径或越权路径；3）检查提示、数据与恢复。
- 断言：错误提示可见，重试/返回可用；失败不写脏数据、不重复提交。
- 自动化层级：isolated Chrome + 本机服务
- 当前证据：**full（补充边界）** — AC-TOOL-001-02 在 Chrome 中覆盖目录 HTTP 500/403、真实 echo 工具权限拒绝、恢复重试与唯一审批/审计副作用；与 TOOL-002/005/006 的失败/拒绝场景共同构成错误/权限反馈证据。

<a id="tc-p9-e3"></a>
#### TC-P9-E3 · 响应式/键盘/权限

- 对应 PRD：本域 P0 功能点
- 前置：375px、键盘与权限边界 的隔离 fixture。
- 步骤：1）准备对应条件；2）执行主路径或越权路径；3）检查提示、数据与恢复。
- 断言：无横向溢出；键盘可完成主路径；越权被默认拒绝。
- 自动化层级：integration（API 级，未接线）
- 当前证据：**partial（组件级补充项）** — P9 的 14 条产品 AC 均通过；本域 E2E 使用桌面视口，没有单独以 P9 页面执行 375px/键盘检查。工具控制台的组件要求见 [COMP-system-console R8](../../COMP-system-console/spec.md#2-需求)，此补充项不计入 14 条 PRD AC。旧 2026-11-20 后端权限测试仅是历史证据。


## 3. 验收映射（A1–A8）

| A | 覆盖用例 | 说明 |
|---|---|---|
| A1 | 每个 PRD 的 `TC-P9-NNN` | P0 主路径逐项执行；证据见各用例“当前证据” |
| A2 | `TC-P9-E1` / `TC-P9-E2` | 空/加载/错误/权限反馈 |
| A3 | `TC-P9-E3` | 键盘/焦点；纯后端域 N/A |
| A4 | `TC-P9-E3` | 375px；纯后端域 N/A |
| A5 | 所有用例 | 无假 0/假成功；未实现项标注 |
| A6 | `TC-P9-E3` + 权限相关 PRD | 默认拒绝/隔离 |
| A7 | 本文件 §4 | unimplemented 不进入通过统计 |
| A8 | 本表 + §4 | 每项有证据/缺口字段 |

## 4. 未实现与缺口

- **unimplemented**：无；7 个 PRD 均为 `implemented`，14 条 PRD AC 均为 `full`。
- **精确 Chrome 证据**：提交 `1a8c67c2fab14108fa708358ed0d0d02a5739f9c` 对应的 P9 runner 文件，由 QA 在独立候选 `ec2a429f2d6375a556831676b1521904ec9b054f`（基于 `a45b590` 并叠加同一 P9 文件）执行，14/14 full；AC-TOOL-001-02 有 8 张截图。报告：[`p9-runtime-header-refresh.k8B0P9`](../../../../验收记录/司墨后五域-20261203/qa/p9-runtime-header-refresh.k8B0P9/browser/p9/report.json)。
- **六类产物追溯**：产品 spec、CHANGE、FE/BE 契约、适用 COMP、任务卡按每个 PRD 分列；test-plan 与独立执行证据另列，详见产品 spec §8。最终同 SHA Windows 结果由 QA 固定后补入。
- **形式覆盖历史快照（2026-12-03，source `4e6ba48`）**：Vitest unit 237/237，4060/4266 行（95.17%）；integration 121/121，4058/4266 行（95.12%）。这是历史统计，不代表当前 source。
- **复现入口**：`node frontend/e2e/five/build.mjs <out>/build` 后运行 `node frontend/e2e/five/isolated.mjs <out>/build/build.json <out>/browser 43010 p9`；runner 在独立 SIMO_HOME 中使用真实本机服务与无害 MCP/Skill/CLI fixture。
- **附加组件边界**：E3 的 375px/键盘检查未计入 14 条产品 AC；组件级要求见 [COMP-system-console R8](../../COMP-system-console/spec.md#2-需求)。

## 5. 执行后的回写

1. 每个用例记录命令、环境、时间、结果（pass/fail/skip+原因）。
2. 当前 Chrome 结果已写回本文件；同 SHA Windows 与最终冻结结果由 QA 固定后回填。公共 TREE/TRACEABILITY 在各域文档完成后由总协调统一更新。
3. 失败必须开缺陷/变更包；不得只改测试断言来“通过”。
