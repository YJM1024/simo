# 变更产品 spec · CHG-FILE-124

| 字段 | 取值 |
|---|---|
| 变更号 | `CHG-FILE-124` |
| 文件类型 | `product` |
| owner 角色 | 产品 |
| 输入文件 | `specs/changes/CHG-FILE-124/requirement.md`、产品角色树入口 `specs/contract/product/INDEX.md`、分类 INDEX `specs/contract/product/F04-文件与交付物/INDEX.md` |
| 更新时间 | `2026-12-11` |

## 一、总体方案

### 变更背景与目标

- 会话文件聚合接口已存在，前端没有文件页入口，用户无法在会话内查看该会话的产物、上传与工作区文件。
- 本次变更为会话右栏增加「文件」标签与文件页，页内按三类聚合展示文件，列表字段完整。
- 完成后用户在会话内可以查看文件、看到空态与失败重试出口，非法 `kind` 与会话不存在都得到明确拒绝提示。

### 用户可见行为与结果

- 当用户点击会话右栏的「文件」标签时，系统打开该会话的文件页并列出文件。
- 文件页每行显示文件名、大小、类型与时间四项信息。
- 当会话没有任何文件时，系统显示空态说明，文件行数为 0。
- 当列表加载失败时，系统显示错误说明与「重试」按钮。
- 当用户点击「重试」时，系统重新加载文件列表。
- 当请求的文件类型不在 artifact、upload、workspace 之内时，系统返回 400 并说明可用的三类。
- 当会话不存在时，系统显示「会话不存在」且不显示空态。

### 范围与非目标

- 本次范围为会话右栏的「文件」标签与文件页，覆盖文件列表、字段展示、空态、加载失败重试、非法 `kind` 与会话不存在两类拒绝。
- 本次不做文件上传入口、预览与下载交互、工作区目录隔离改造，这三项分别由 FP-F04-002、FP-F04-004、FP-F04-005 承担，本次不改其行为。

### 约束与依赖

- 入口固定在会话右栏「文件」标签，位置来源为需求文档 AC-FILE-001-01 验收标准，2026-11-22 已裁决，前端不新增其它入口。
- 列表字段、错误文案与状态码沿用需求文档与 `docs/m11-contract.md` 的接口契约，界面不自行改写措辞。
- 依赖后端 `GET /api/sessions/{id}/files` 聚合接口已提供，本次不新增或修改接口。
- workspace 类文件无样例；无样例、不补造，测试数据用会话内既有文件与临时占位文件。

### 待确认

- 无

## 二、需求点与验收标准

### 需求点清单

| 需求点编号 | 描述 | 优先级 | 验收标准 |
|---|---|---|---|
| `REQ-F04-001` | 用户在会话右栏点击「文件」标签后，文件页列出该会话的产物、上传与工作区文件，字段完整，空态、加载失败、非法 kind 与会话不存在各有明确出口。 | P0 | `AC-FILE-001-01` 入口与条数一致；`AC-FILE-001-02` 列表九字段完整；`AC-FILE-001-03` 空态；`AC-FILE-001-04` 失败可重试；`AC-FILE-001-05` 非法 kind 返回 400；`AC-FILE-001-06` 会话不存在返回 404。 |

#### AC-FILE-001-01 主路径：会话文件页入口与条数一致

场景：给定会话 S 已有 2 个 artifact 与 1 个 upload 共 3 个文件；当用户在会话右栏点击「文件」标签进入文件页时；那么文件页列出 3 行文件，逐行文件名与接口返回一致。

- Trigger：前置：会话 S 有 2 个 artifact、1 个 upload；动作：在会话右栏点击「文件」标签进入文件页。
- Observe：观察入口位置、抽屉内文件行数与接口 `GET /api/sessions/S/files` 的 `ok`、`total`、`files`；入口固定在会话右栏「文件」标签，该裁决时间为 2026-11-22。
- Criterion：比较符：=；数值：3；单位：行；容差：0；阈值来源：需求文档 AC-FILE-001-01 验收标准；批准人：需求方。
- Script：`scripts/ac/AC-FILE-001-01.mjs` case `主路径`；证据：脚本 JSON 与走查截图。
- Owner：自动+人工。

#### AC-FILE-001-02 列表字段完整

场景：给定会话 S 有 2 个 artifact 与 1 个 upload 共 3 个文件；当用户打开会话 S 的文件页读取列表时；那么每行显示文件名、大小、类型与时间，接口每项含九个字段。

- Trigger：前置：会话 S 有 2 个 artifact、1 个 upload；动作：打开会话 S 的文件页读取列表。
- Observe：观察接口每项的 `id`、`kind`、`name`、`mime`、`size`、`createdAt`、`source`、`previewUrl`、`downloadUrl` 九个字段，以及每行文本中的文件名、格式化大小与时间；大小按 B、KB、MB 换算并保留 1 位小数，显示值与真实字节换算值相差不超过 0.1。
- Criterion：比较符：=；数值：9；单位：个字段；容差：0；阈值来源：需求文档 AC-FILE-001-02 验收标准；批准人：需求方。
- Script：`scripts/ac/AC-FILE-001-02.mjs` case `主路径`；证据：脚本 JSON 与截图。
- Owner：自动+人工。

#### AC-FILE-001-03 空态

场景：给定会话 S0 没有任何文件；当用户打开会话 S0 的文件页时；那么页面显示空态说明，文件行数为 0，不显示假总数。

- Trigger：前置：会话 S0 无任何文件；动作：打开会话 S0 的文件页。
- Observe：观察接口 `total` 与 `files`，以及 DOM 空态节点与文件行数；接口 `total` 为 0、`files` 为空数组。
- Criterion：比较符：=；数值：0；单位：行；容差：0；阈值来源：需求文档 AC-FILE-001-03 验收标准；批准人：需求方。
- Script：`scripts/ac/AC-FILE-001-03.mjs` case `主路径`；证据：脚本 JSON 与截图。
- Owner：自动+人工。

#### AC-FILE-001-04 加载失败可重试

场景：给定接口 `GET /api/sessions/S/files` 返回 500；当用户打开文件页并点击「重试」时；那么先出现错误态，点击后重新发起请求。

- Trigger：前置：把 `GET /api/sessions/S/files` 置为 500；动作：打开文件页并点击「重试」。
- Observe：观察错误态期间的文件行数与接口请求计数；点击前请求计数为 1，点击后为 2，错误态期间文件行数为 0。
- Criterion：比较符：=；数值：2；单位：次请求；容差：0；阈值来源：需求文档 AC-FILE-001-04 验收标准；批准人：需求方。
- Script：`scripts/ac/AC-FILE-001-04.mjs` case `负路径-接口 500`；证据：脚本 JSON 与网络日志。
- Owner：自动。

#### AC-FILE-001-05 负路径：非法 kind 被拒

场景：给定文件类型筛选只支持 artifact、upload、workspace 三类；当请求 `GET /api/sessions/S/files?kind=docx` 时；那么接口返回 400 并说明可用类型。

- Trigger：前置：无；动作：请求 `GET /api/sessions/S/files?kind=docx`，并查看前端文件类型下拉。
- Observe：观察 HTTP 状态码、`error.message` 原文与前端下拉选项集合；文案固定为「kind 只支持 artifact|upload|workspace」，下拉只出现三类或含「全部」。
- Criterion：比较符：=；数值：400；单位：HTTP 状态码；容差：0；阈值来源：需求文档 AC-FILE-001-05 验收标准；批准人：需求方。
- Script：`scripts/ac/AC-FILE-001-05.mjs` case `负路径-非法 kind`；证据：脚本 JSON。
- Owner：自动。

#### AC-FILE-001-06 负路径：会话不存在

场景：给定会话 id `nope` 不存在；当请求 `GET /api/sessions/nope/files` 时；那么接口返回 404，前端显示「会话不存在」且不渲染空态。

- Trigger：前置：会话 id `nope` 不存在；动作：请求 `GET /api/sessions/nope/files` 并打开该会话文件页。
- Observe：观察 HTTP 状态码、`error.message` 与前端提示节点；空态节点不出现。
- Criterion：比较符：=；数值：404；单位：HTTP 状态码；容差：0；阈值来源：需求文档 AC-FILE-001-06 验收标准；批准人：需求方。
- Script：`scripts/ac/AC-FILE-001-06.mjs` case `负路径-会话不存在`；证据：脚本 JSON 与截图。
- Owner：自动+人工。

### 交接与依赖

- 交给设计：`REQ-F04-001` 与 AC-FILE-001-01 至 AC-FILE-001-06 作为 `specs/changes/CHG-FILE-124/design.md` 的输入，设计据此写页面与状态方案。
- 交给架构：设计 spec 定稿后由架构写 `tech.md` 与涉及侧 spec，接口字段与错误文案以本 spec 的约束与依赖为准。
- 顺序依赖：产品 spec 定稿后设计开工，设计定稿后架构开工，架构定稿后测试写用例；本角色不写 `design.md`、`tech.md`、`frontend.md`、`backend.md`、`test.md`。

## 三、回写长期 spec 方案

### 回写目标章节

- 回写 `specs/contract/product/F04-文件与交付物/INDEX.md` 的 `FP-F04-001` 正文，合并本次的目标行为与六条 AC。
- 回写 `specs/contract/product/F04-文件与交付物/INDEX.md` 的首部字段与「变更历史」，版本由 `v1.0` 升为 `v1.1`。
- 回写 `specs/contract/product/INDEX.md` 的首部字段与「变更历史」，分类清单的 F04 行保持 6 个功能点不变。

### 新增与变更的需求点

- 新增需求点 `REQ-F04-001`，映射功能点 `FP-F04-001 会话文件聚合与列表`，其六条验收标准编号为 AC-FILE-001-01 至 AC-FILE-001-06。
- 本次不变更其它需求点，不新增功能点编号；`FP-F04-001` 已在 F04 分类 INDEX 注册，无需在顶层 `specs/contract/INDEX.md` 新增注册。
- 回写时按验收结论更新 `FP-F04-001` 的实现状态与当前剩余缺口，目标行为与 AC 以本次 spec 为准。

### 回写验收

- 核对 `FP-F04-001` 的目标行为与六条 AC 与本次 spec 的 `REQ-F04-001` 一致，AC 编号连续为 AC-FILE-001-01 至 AC-FILE-001-06。
- 核对 F04 分类 INDEX 版本为 `v1.1`、最近变更号为 `CHG-FILE-124`、更新时间 `2026-12-11`，变更历史追加一行且三列为变更号、日期与变更摘要。
- 核对产品入口 INDEX 的版本、最近变更号、更新时间与变更历史已同步，分类清单 F04 功能点数保持 6。
- 回写证据位置：回写后的 `specs/contract/product/F04-文件与交付物/INDEX.md` 与 `specs/contract/product/INDEX.md`。
