# 变更产品 spec · CHG-FILE-120

| 字段 | 取值 |
|---|---|
| 变更号 | `CHG-FILE-120` |
| 文件类型 | `product` |
| owner 角色 | 产品 |
| 输入文件 | `specs/changes/CHG-FILE-120/requirement.md`、产品角色树入口 `specs/contract/product/INDEX.md` |
| 更新时间 | `2026-12-11` |

## 一、总体方案

### 变更背景与目标

- 变更背景：后端已具备会话文件聚合与分页能力，前端没有会话文件页入口，用户无法在会话内查看该会话的产物、上传与工作区文件，域级测试证据也仍然缺失。
- 变更目标：会话右栏出现「文件」标签，点开后按三类聚合列出文件并显示完整字段，空态、加载失败重试、非法 kind 与会话不存在四类结果都能按六条验收标准判定。

### 用户可见行为与结果

- 当用户在会话右栏点击「文件」标签时，系统打开文件页并列出该会话的产物、上传与工作区文件，列表行数与实际文件数一致。
- 系统在文件页每一行显示文件名、文件大小、文件类型与创建时间。
- 当会话没有任何文件时，系统显示空态说明文案，页面不显示文件总数。
- 当文件列表加载失败时，系统显示错误说明和「重试」按钮，用户点击后系统重新请求文件列表。
- 当筛选条件不属于产物、上传、工作区三类时，系统拒绝请求并提示只支持这三类。
- 当用户打开不存在的会话的文件页时，系统提示「会话不存在」，页面不显示空态。

### 范围与非目标

- 本次范围：做会话右栏「文件」标签与文件页，覆盖三类文件聚合、接口九字段完整、页面每行显示名称、大小、类型与时间、空态、加载失败重试，以及非法 kind 与会话不存在两类拒绝提示。
- 非目标：本次不做上传与附件（FP-F04-002）、交付物列表（FP-F04-003）、预览与下载（FP-F04-004）、工作区目录隔离（FP-F04-005）与文件生成（FP-F04-006）五个功能点，原因是一个变更只覆盖会话文件聚合与列表。

### 约束与依赖

- 三类文件指产物（artifact）、上传（upload）与工作区文件（workspace），聚合接口只接受这三个 kind 值，其它值返回 400（来源：需求文档 `AC-FILE-001-05`）。
- 文件列表每项固定九个字段：`id/kind/name/mime/size/createdAt/source/previewUrl/downloadUrl`（来源：需求文档 `AC-FILE-001-02`）。
- 文件页依赖 `GET /api/sessions/{sessionId}/files` 的聚合与分页能力，该能力已存在于后端（来源：需求文档 `PRD-FILE-001` 的落地前差距）。
- workspace 类在本需求中没有样例数据，「无样例、不补造」；本次不编造 workspace 行数，验收按规则与空态覆盖。

### 待确认

无。

## 二、需求点与验收标准

### 需求点清单

| 需求点编号 | 描述 | 优先级 | 验收标准 |
|---|---|---|---|
| `REQ-F04-001` | 用户在会话右栏「文件」标签打开文件页，页内按三类聚合列出本会话文件，字段完整，空态、加载失败、非法 kind 与会话不存在都有明确结果。 | P0 | `AC-FILE-001-01` 至 `AC-FILE-001-06` |

#### AC-FILE-001-01 会话文件页入口与条数一致

场景：给定会话 S 有 2 个 artifact 与 1 个 upload；当用户在会话右栏点击「文件」标签；那么抽屉内列出 3 行文件，接口 total 为 3，行数与列表长度相等。
Trigger：会话 S 含 2 个 artifact 与 1 个 upload，用户从会话右栏「文件」标签进入文件页。
Observe：接口 `GET /api/sessions/S/files` 返回 `ok=true`、`total=3`、`files` 长度 3；抽屉内文件行数等于 `files.length`，逐行 `name` 与接口一致；入口固定在会话右栏「文件」标签（2026-11-22 已裁决）。
Criterion：比较符：=；数值：3；单位：条；容差：0；阈值来源：产品决策，需求文档 `specs/changes/CHG-FILE-120/requirement.md` 的 `AC-FILE-001-01`；批准人：需求方。
Script：`scripts/ac/AC-FILE-001-01.mjs` case `主路径`；证据为脚本 JSON 与走查截图。
Owner：自动+人工。

#### AC-FILE-001-02 列表字段完整

场景：给定会话 S 的 3 个文件已加载；当用户查看文件列表；那么每行显示文件名、大小、类型与时间，接口每项含九个字段。
Trigger：加载会话 S 的文件列表（2 个 artifact 与 1 个 upload）。
Observe：接口每项包含 `id/kind/name/mime/size/createdAt/source/previewUrl/downloadUrl`；每行文本含格式化后的大小（B、KB、MB，保留 1 位小数，容差 0.1）与时间；缺任一字段即不通过。
Criterion：比较符：=；数值：9；单位：个字段；容差：0；阈值来源：产品决策，需求文档 `specs/changes/CHG-FILE-120/requirement.md` 的 `AC-FILE-001-02`；批准人：需求方。
Script：`scripts/ac/AC-FILE-001-02.mjs` case `主路径`；证据为脚本 JSON 与截图。
Owner：自动+人工。

#### AC-FILE-001-03 空态

场景：给定会话 S0 没有任何文件；当用户打开文件页；那么显示空态文案，文件行数为 0，不显示文件总数。
Trigger：会话 S0 无任何文件，用户打开会话 S0 的文件页。
Observe：接口返回 `total=0`、`files=[]`；页面空态节点存在，文件行数为 0，不出现文件总数。
Criterion：比较符：=；数值：0；单位：条；容差：0；阈值来源：产品决策，需求文档 `specs/changes/CHG-FILE-120/requirement.md` 的 `AC-FILE-001-03`；批准人：需求方。
Script：`scripts/ac/AC-FILE-001-03.mjs` case `主路径`；证据为脚本 JSON 与截图。
Owner：自动+人工。

#### AC-FILE-001-04 加载失败可重试

场景：给定会话文件接口返回 500；当用户打开文件页并点击「重试」；那么先显示错误态，点击后接口请求计数从 1 变为 2。
Trigger：把 `/api/sessions/S/files` 置为 500，用户打开文件页，随后点击「重试」。
Observe：错误态期间文件行数为 0；点击后该接口重新请求，请求计数由 1 变为 2。
Criterion：比较符：=；数值：2；单位：次请求；容差：0；阈值来源：产品决策，需求文档 `specs/changes/CHG-FILE-120/requirement.md` 的 `AC-FILE-001-04`；批准人：需求方。
Script：`scripts/ac/AC-FILE-001-04.mjs` case `负路径-接口 500`；证据为脚本 JSON 与网络日志。
Owner：自动。

#### AC-FILE-001-05 非法 kind 被拒

场景：给定筛选参数取 `docx`；当用户请求会话文件列表；那么接口返回 400 并提示只支持三类，前端筛选下拉不出现 `docx` 选项。
Trigger：请求 `GET /api/sessions/S/files?kind=docx`，并查看前端筛选下拉的选项集合。
Observe：响应 `error.message` 精确为「kind 只支持 artifact|upload|workspace」；前端筛选下拉不提供 `docx` 选项；若另外提供「全部」项不作为失败条件。
Criterion：比较符：=；数值：400；单位：HTTP 状态码；容差：0；阈值来源：产品决策，需求文档 `specs/changes/CHG-FILE-120/requirement.md` 的 `AC-FILE-001-05`；批准人：需求方。
Script：`scripts/ac/AC-FILE-001-05.mjs` case `负路径-非法 kind`；证据为脚本 JSON。
Owner：自动。

#### AC-FILE-001-06 会话不存在

场景：给定会话 id 为 `nope` 且不存在；当用户请求该会话的文件列表；那么接口返回 404，页面显示「会话不存在」且不渲染空态。
Trigger：请求 `GET /api/sessions/nope/files`，用户打开会话 `nope` 的文件页。
Observe：HTTP 404，`error.message` 为「会话不存在」；前端显示同一文案，不渲染空态节点。
Criterion：比较符：=；数值：404；单位：HTTP 状态码；容差：0；阈值来源：产品决策，需求文档 `specs/changes/CHG-FILE-120/requirement.md` 的 `AC-FILE-001-06`；批准人：需求方。
Script：`scripts/ac/AC-FILE-001-06.mjs` case `负路径-会话不存在`；证据为脚本 JSON 与截图。
Owner：自动+人工。

### 交接与依赖

- 设计：按本 spec 的 `REQ-F04-001` 与六条 AC 写 `design.md`，给出会话右栏「文件」标签入口、文件行布局，以及空态、加载失败、非法 kind 与会话不存在的界面方案。
- 架构：设计定稿后写 `tech.md`、`frontend.md` 与 `backend.md`，确认文件页组件的数据获取方式，以及接口 400/404 的返回结构与文案与六条 AC 一致。
- 测试：架构定稿后写 `test.md` 用例矩阵，按六条 AC 编号覆盖 `scripts/ac/AC-FILE-001-01.mjs` 至 `scripts/ac/AC-FILE-001-06.mjs` 的场景，并补 workspace 类无样例时的规则与空态用例。
- 依赖与顺序：产品 spec 定稿后设计开工，设计定稿后架构开工，架构定稿后测试开工。

## 三、回写长期 spec 方案

### 回写目标章节

- 回写 `specs/contract/product/F04-文件与交付物/INDEX.md` 中 `FP-F04-001` 的「实现状态」与「当前剩余缺口」，并核对「目标行为」与六条 AC 的验收口径。
- 回写产品角色树入口 `specs/contract/product/INDEX.md` 的版本、最近变更号、更新时间与变更历史。
- 需要新增或合并的条目：无新增功能点，合并到现有 `FP-F04-001`；不新增分类。

### 新增与变更的需求点

- 新增需求点：`REQ-F04-001`，映射到功能点 `FP-F04-001` 会话文件聚合与列表。
- 变更需求点：无；沿用需求文档 `AC-FILE-001-01` 至 `AC-FILE-001-06`，编号与内容不变。
- `FP-F04-001` 已在分类 INDEX 登记，本次不新增功能点编号，不需要在顶层 `specs/contract/INDEX.md` 注册。

### 回写验收

- 核对 `FP-F04-001` 的验收标准与本 spec 的六个 AC 编号一一对应，不重不漏。
- 核对分类 INDEX 与入口 INDEX 的版本、最近变更号、更新时间与变更历史四类字段按阶段三规则更新。
- 核对入口 INDEX 的分类清单仍为 10 个分类，F04 状态仍为 6 个功能点，数量不变。
- 验收证据位置：`specs/changes/CHG-FILE-120/product.md` 与 `.tmp/CHG-FILE-120/product-selfcheck.log`。
