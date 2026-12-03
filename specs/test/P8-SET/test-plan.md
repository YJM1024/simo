# P8 · 设置与系统 测试计划

状态：**active（2026-12-04：按 P8/P9 同候选资格矩阵回写）** — 实现状态与 AC 覆盖独立统计；单条测试通过不等于 PRD 的全部 AC 覆盖。
> 产品域 spec：[`../../product/P8-SET/spec.md`](../../product/P8-SET/spec.md)；TREE：[`../../../docs/product/TREE.md`](../../../docs/product/TREE.md)；TRACEABILITY：[`../../../docs/product/TRACEABILITY.md`](../../../docs/product/TRACEABILITY.md)；独立验收索引：[`../ten-domain-acceptance.md`](../ten-domain-acceptance.md)。

## 1. 范围与证据口径

- 覆盖本域 12 个 PRD；每个 PRD 至少一个主用例，另设空/错误/权限 3 个域级用例。
- 自动化层级：Vitest unit / integration、isolated Chrome E2E；原生恢复/安装生命周期由独立进程验证。域级旧合同用例仍保留为窄范围测试，不代表 AC 验收矩阵。
- 证据：没有实际执行记录就写 `missing`；存在旧测试计划只能写“文件存在，未执行”，不得写“通过”。
- 数据：隔离 fixture + mock；不读取生产数据库/真实用户文件。
- 不跳过：标 `skip` 的用例必须在“当前证据”说明原因与 owner；无原因视为未覆盖。

## 2. 用例

<a id="tc-p8-001"></a>
#### TC-P8-001 · PRD-SET-001 模型与 Provider

- 对应 PRD：`PRD-SET-001`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从设置与系统入口定位“模型与 Provider”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-SET-001-01` 主路径通过；`AC-SET-001-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：Vitest unit + integration；isolated Chrome E2E；适用项合并原生进程证据。
- 当前证据：**full** — AC-SET-001-01/02。真实模型选择、保存、进程重启后回读生效；空/加载/错误/403 清旧、禁保存并重试已验。精确证据和复验入口见 [`../ten-domain-acceptance.md`](../ten-domain-acceptance.md)。
- 实现状态：`implemented`

<a id="tc-p8-002"></a>
#### TC-P8-002 · PRD-SET-002 权限·沙盒·审批

- 对应 PRD：`PRD-SET-002`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从设置与系统入口定位“权限·沙盒·审批”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-SET-002-01` 主路径通过；`AC-SET-002-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：Vitest unit + integration；isolated Chrome E2E；适用项合并原生进程证据。
- 当前证据：**full** — AC-SET-002-01/02。真实作用会话写入、拒绝及空/500/403 禁改和重试均已验；子会话保存不误写 main。精确证据和复验入口见 [`../ten-domain-acceptance.md`](../ten-domain-acceptance.md)。
- 实现状态：`implemented`

<a id="tc-p8-003"></a>
#### TC-P8-003 · PRD-SET-003 外观·主题·语言

- 对应 PRD：`PRD-SET-003`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从设置与系统入口定位“外观·主题·语言”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-SET-003-01` 主路径通过；`AC-SET-003-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：Vitest unit + integration；isolated Chrome E2E；适用项合并原生进程证据。
- 当前证据：**full** — AC-SET-003-01/02。Chrome 验证中英文切换、六个主要产品域导航和主要操作、主题即时应用及刷新恢复；无偏好默认、设置首载等待、存储拒绝与重试。用户输入内容保留；不包含未翻译的用户生成文本。精确证据见验收索引。
- 实现状态：`implemented`

<a id="tc-p8-004"></a>
#### TC-P8-004 · PRD-SET-005 快捷键·关于·版本

- 对应 PRD：`PRD-SET-005`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从设置与系统入口定位“快捷键·关于·版本”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-SET-005-01` 主路径通过；`AC-SET-005-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：Vitest unit + integration；isolated Chrome E2E；适用项合并原生进程证据。
- 当前证据：**full** — AC-SET-005-01/02。快捷键主路径、关于信息、版本空/加载/500/403 与重试均由真实浏览器验证；系统快捷键实测聚焦输入并以 Esc 中止真实持活流。精确证据见验收索引。
- 实现状态：`implemented`

<a id="tc-p8-005"></a>
#### TC-P8-005 · PRD-SET-004 数据目录·备份·恢复

- 对应 PRD：`PRD-SET-004`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从设置与系统入口定位“数据目录·备份·恢复”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-SET-004-01` 主路径通过；`AC-SET-004-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：Vitest unit + integration；isolated Chrome E2E；适用项合并原生进程证据。
- 当前证据：**full** — AC-SET-004-01/02。真实创建/导入/下载/恢复 UI，备份列表空/加载/无效 ZIP/403/重试及精确 ID 集合校验；原生重启恢复、回滚、迁移另有同候选证据。精确证据见验收索引。
- 实现状态：`implemented`

<a id="tc-p8-006"></a>
#### TC-P8-006 · PRD-SET-006 能力管理（MCP/CLI/Skills/目录）

- 对应 PRD：`PRD-SET-006`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从设置与系统入口定位“能力管理（MCP/CLI/Skills/目录）”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-SET-006-01` 主路径通过；`AC-SET-006-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：Vitest unit + integration；isolated Chrome E2E；适用项合并原生进程证据。
- 当前证据：**full** — AC-SET-006-01/02。设置页入口、真实能力目录及空/加载/500/403 清旧、禁用旧操作和重试恢复原 ID 均已验证。精确证据见验收索引。
- 实现状态：`implemented`

<a id="tc-p8-007"></a>
#### TC-P8-007 · PRD-SYS-001 本地单用户与鉴权边界

- 对应 PRD：`PRD-SYS-001`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从设置与系统入口定位“本地单用户与鉴权边界”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-SYS-001-01` 主路径通过；`AC-SYS-001-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：Vitest unit + integration；isolated Chrome E2E；适用项合并原生进程证据。
- 当前证据：**full** — AC-SYS-001-01 full; AC-SYS-001-02 full。同源访问与外部 Host/Origin 拒绝、UI 加载/错误重试均有同候选证据。 精确 Chrome / 原生来源与复验命令见 [`../ten-domain-acceptance.md`](../ten-domain-acceptance.md)。
- 实现状态：`implemented`

<a id="tc-p8-008"></a>
#### TC-P8-008 · PRD-SYS-002 权限 fail-closed

- 对应 PRD：`PRD-SYS-002`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从设置与系统入口定位“权限 fail-closed”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-SYS-002-01` 主路径通过；`AC-SYS-002-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：Vitest unit + integration；isolated Chrome E2E；适用项合并原生进程证据。
- 当前证据：**full** — AC-SYS-002-01 full; AC-SYS-002-02 full。权限拒绝与无待审批、错误会话审批拒绝及 UI fail-closed 已验。 精确 Chrome / 原生来源与复验命令见 [`../ten-domain-acceptance.md`](../ten-domain-acceptance.md)。
- 实现状态：`implemented`

<a id="tc-p8-009"></a>
#### TC-P8-009 · PRD-SYS-004 数据备份·迁移·回滚

- 对应 PRD：`PRD-SYS-004`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从设置与系统入口定位“数据备份·迁移·回滚”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-SYS-004-01` 主路径通过；`AC-SYS-004-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：Vitest unit + integration；isolated Chrome E2E；适用项合并原生进程证据。
- 当前证据：**full** — AC-SYS-004-01 full; AC-SYS-004-02 full。同候选原生重启实际恢复 SQLite/工作区文件、回滚、导入独立数据目录；UI 失败重试可复现。 精确 Chrome / 原生来源与复验命令见 [`../ten-domain-acceptance.md`](../ten-domain-acceptance.md)。
- 实现状态：`implemented`

<a id="tc-p8-010"></a>
#### TC-P8-010 · PRD-SYS-003 健康检查与运行时状态

- 对应 PRD：`PRD-SYS-003`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从设置与系统入口定位“健康检查与运行时状态”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-SYS-003-01` 主路径通过；`AC-SYS-003-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：Vitest unit + integration；isolated Chrome E2E；适用项合并原生进程证据。
- 当前证据：**full** — AC-SYS-003-01/02。健康、运行态、日志分别验证正常、空/在途、500/403 清旧与重试恢复。精确证据见验收索引。
- 实现状态：`implemented`

<a id="tc-p8-011"></a>
#### TC-P8-011 · PRD-SYS-005 日志与审计

- 对应 PRD：`PRD-SYS-005`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从设置与系统入口定位“日志与审计”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-SYS-005-01` 主路径通过；`AC-SYS-005-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：Vitest unit + integration；isolated Chrome E2E；适用项合并原生进程证据。
- 当前证据：**full** — AC-SYS-005-01/02。真实持久审计事件、50 项首屏和 cursor 后续页无重复；空/在途/500/403 后状态准确且可重试。精确证据见验收索引。
- 实现状态：`implemented`

<a id="tc-p8-012"></a>
#### TC-P8-012 · PRD-SYS-006 安装·升级·便携包

- 对应 PRD：`PRD-SYS-006`
- 前置：隔离 fixture（默认会话/任务/文件 mock）；不读取生产数据；准备正常、空、错误三组输入。
- 步骤：
  1. 从设置与系统入口定位“安装·升级·便携包”，记录初始状态；
  2. 执行主路径并观察状态、数据与提示；
  3. 触发空/错误/返回，确认恢复、无重复提交、无脏数据。
- 断言：`AC-SYS-006-01` 主路径通过；`AC-SYS-006-02` 空/错误/边界有可见反馈；状态与关联数据一致。
- 自动化层级：Vitest unit + integration；isolated Chrome E2E；适用项合并原生进程证据。
- 当前证据：**partial** — AC-SYS-006-01 partial; AC-SYS-006-02 full。Chrome 验证了真实校验包下载、平台指引、空/加载/不可用/500/403 与重试；Mac 原生包已验证。缺同候选 Windows 实际安装、升级、回退进程闭环。精确证据见验收索引。
- 实现状态：`implemented`


### 2.x 域级边界用例

<a id="tc-p8-e1"></a>
#### TC-P8-E1 · 空/加载

- 对应 PRD：本域 P0 功能点
- 前置：空数据与加载中状态 的隔离 fixture。
- 步骤：1）准备对应条件；2）执行主路径或越权路径；3）检查提示、数据与恢复。
- 断言：空态可见，加载不闪烁；加载结束进入正确状态；不展示假 0。
- 自动化层级：component/integration（待接线）
- 当前证据：**partial** — 2026-11-21 `go test ./cmd/simo -run TestP8SettingsAndRuntimeContract` PASS（`backend/cmd/simo/contract_edges_test.go`）：`/api/permissions` 返回 `ok:true` + sandbox/approval/modes；`/api/runtime/status` 返回 `ok:true` + activeTasks。未覆盖：前端设置页加载/空态渲染与闪烁，保持 partial。

<a id="tc-p8-e2"></a>
#### TC-P8-E2 · 错误/恢复

- 对应 PRD：本域 P0 功能点
- 前置：接口失败、超时或权限不足 的隔离 fixture。
- 步骤：1）准备对应条件；2）执行主路径或越权路径；3）检查提示、数据与恢复。
- 断言：错误提示可见，重试/返回可用；失败不写脏数据、不重复提交。
- 自动化层级：component/integration（待接线）
- 当前证据：**partial** — 2026-11-21 `go test ./cmd/simo -run TestP8SettingsAndRuntimeContract` PASS：非法 sandbox 返回 400 `invalid_sandbox`，非法 JSON 返回 400 `bad_request`，均不 500、不写错误配置。未覆盖：前端设置页错误提示/重试与真实越权，保持 partial。

<a id="tc-p8-e3"></a>
#### TC-P8-E3 · 响应式/键盘/权限

- 对应 PRD：本域 P0 功能点
- 前置：375px、键盘与权限边界 的隔离 fixture。
- 步骤：1）准备对应条件；2）执行主路径或越权路径；3）检查提示、数据与恢复。
- 断言：无横向溢出；键盘可完成主路径；越权被默认拒绝。
- 自动化层级：component/integration（待接线）
- 当前证据：**partial** — 2026-11-20 `cd backend && go test ./... -count=1 -json`（**223/223 PASS**，exit 0）中的 `TestDefaultPolicy`、`TestCanUseToolOnlyWhenNotAutoApproved`、`TestHookDenyAndAskRule`、`TestHookDenyAndAskRule`；仅覆盖部分路径。未覆盖：设置页键盘/375/真实越权未覆盖；保持 partial。


## 3. 验收映射（A1–A8）

| A | 覆盖用例 | 说明 |
|---|---|---|
| A1 | 每个 PRD 的 `TC-P8-NNN` | P0 主路径逐项执行；证据见各用例“当前证据” |
| A2 | `TC-P8-E1` / `TC-P8-E2` | 空/加载/错误/权限反馈 |
| A3 | `TC-P8-E3` | 键盘/焦点；纯后端域 N/A |
| A4 | `TC-P8-E3` | 375px；纯后端域 N/A |
| A5 | 所有用例 | 无假 0/假成功；未实现项标注 |
| A6 | `TC-P8-E3` + 权限相关 PRD | 默认拒绝/隔离 |
| A7 | 本文件 §4 | unimplemented 不进入通过统计 |
| A8 | 本表 + §4 | 每项有证据/缺口字段 |

## 4. 未实现与缺口

- **unimplemented**：无；实现尚不等同于全部 AC 已覆盖。
- **精确 Chrome / 原生证据**：P8 候选 `cd23708` 的标准 Chrome 检查 24/24 通过，补充 `p8-entry`、`p8-boundaries`、`p8-ops`、`p8-about`、`p8-backup-input` 通过；同候选原生验证实际重启恢复、回滚、迁移和打包产物。资格矩阵为 **23/24 full，1 partial**，唯一 partial 为 `AC-SYS-006-01`（待同候选 Windows 原生生命周期闭环）。最终冻结候选 `1a8c67c` 为其后代；详见 [`../ten-domain-acceptance.md`](../ten-domain-acceptance.md)。
- **形式覆盖**：source `a45b590`：Vitest unit 240/240，4112/4322 行（95.14%）；integration 123/123，4113/4322 行（95.16%）；`npm run typecheck` 通过。该源包含 P8 最新生产实现和断言修正。
- **复现入口**：`node frontend/e2e/five/build.mjs <out>/build` 后运行 `node frontend/e2e/five/isolated.mjs <out>/build/build.json <out>/browser 43010 p8,p8-entry,p8-boundaries,p8-ops,p8-about,p8-backup-input`；原生恢复/安装启动证据见验收索引。
- **口径**：功能实现状态为 12 implemented；AC coverage 为 23 full/1 partial。不要把 24 个脚本断言通过写成 24 条 AC 全覆盖，也不要把 UI 下载等同于 Windows 原生安装验收。

## 5. 执行后的回写

1. 每个用例记录命令、环境、时间、结果（pass/fail/skip+原因）。
2. 结果写回本文件“当前证据”，并在 `../../../docs/product/TRACEABILITY.md` 更新覆盖状态。
3. 失败必须开缺陷/变更包；不得只改测试断言来“通过”。
