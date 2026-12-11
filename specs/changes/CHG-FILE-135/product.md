# 变更产品 spec · CHG-FILE-135

| 字段 | 取值 |
|---|---|
| 变更号 | `CHG-FILE-135` |
| 文件类型 | `product` |
| owner 角色 | 产品 |
| 输入文件 | `specs/changes/CHG-FILE-135/requirement.md`、产品角色树入口 `specs/contract/product/INDEX.md`、分类 `specs/contract/product/F04-文件与交付物/INDEX.md` |
| 更新时间 | `2026-12-11` |

## 一、总体方案

### 变更背景与目标

- 现状：会话文件聚合接口与三类文件数据已经存在，前端没有文件页入口，域级验收证据仍缺失；需求文档 PRD-FILE-001 把六条验收标准改写为可判定。
- 目标：会话右栏提供「文件」标签入口，文件页按聚合结果列出文件并给出空态、失败重试与两类拒绝结果，六条验收标准全部可通过脚本与截图核对。

### 用户可见行为与结果

- 当用户在有文件的会话右栏点击「文件」标签时，系统进入文件页并按聚合结果逐行列出文件，行数与接口返回的文件条数一致。
- 当文件列表加载成功时，系统在每行显示文件名、类型、时间与按 B、KB、MB 保留一位小数的大小。
- 当会话没有任何文件时，系统显示空态说明，文件行数为 0 且不显示总数。
- 当文件列表请求失败时，系统显示错误态与「重试」按钮，点击后重新发起一次请求。
- 当请求携带非法 kind 时，系统返回 400 与提示「kind 只支持 artifact|upload|workspace」。
- 当文件页渲染类型筛选时，系统只提供 artifact、upload、workspace 三类或「全部」选项，不提供 docx。
- 当会话不存在时，系统返回 404 与提示「会话不存在」，前端显示同一文案且不渲染空态。
- 与现状的差异：会话右栏从没有「文件」标签到固定提供该入口，文件页的空态、错误与拒绝结果从不可见变为可核对。

### 范围与非目标

- 本次范围：会话右栏「文件」标签入口与文件页列表、类型筛选，覆盖 AC-FILE-001-01 至 AC-FILE-001-06 六条验收标准。
- 非目标：不做上传入口、交付物工作台、预览与下载的内容渲染、目录隔离与文件生成；这五块分别由功能点 FP-F04-002 至 FP-F04-006 覆盖，本次不新增这五块的行为与验收标准。

### 约束与依赖

- 约束：入口固定在会话右栏「文件」标签，来源：需求文档 AC-FILE-001-01，裁决时间 2026-11-22。
- 约束：文件项字段固定为 id、kind、name、mime、size、createdAt、source、previewUrl、downloadUrl 九项，来源：需求文档 AC-FILE-001-02。
- 依赖：会话文件聚合接口与 artifact、upload、workspace 三类过滤由现有后端提供，来源：产品角色树 FP-F04-001。
- 依赖：六条验收标准分别对应 `scripts/ac/AC-FILE-001-01.mjs` 至 `AC-FILE-001-06.mjs` 断言脚本与截图、网络日志，来源：需求文档。
- 本次变更目录无既有产品 spec 样例，无样例、不补造，结构以变更模板与本角色工程细则为准。

### 待确认

- 无。

## 二、需求点与验收标准

### 需求点清单

| 需求点编号 | 描述 | 优先级 | 验收标准 |
|---|---|---|---|
| `REQ-F04-001` | 用户在会话右栏「文件」标签进入文件页，按 artifact、upload、workspace 三类聚合结果查看文件，并得到空态、失败重试与两类拒绝结果 | P0 | `AC-FILE-001-01` 入口与条数、`AC-FILE-001-02` 字段完整、`AC-FILE-001-03` 空态、`AC-FILE-001-04` 失败重试、`AC-FILE-001-05` 非法 kind、`AC-FILE-001-06` 会话不存在 |

#### AC-FILE-001-01 主路径：会话文件页入口与条数一致

- 场景：给定会话 S 有 2 个 artifact 与 1 个 upload；当用户在会话右栏点击「文件」标签；那么文件页列出 3 行文件，入口固定在该标签下。
- Trigger：会话 S 预置 2 个 artifact 与 1 个 upload，用户点击会话右栏「文件」标签。
- Observe：接口 `GET /api/sessions/S/files` 的 `ok` 与 `total`，文件页渲染的行数，逐行 `name` 与接口 `files` 的一致性，入口所在标签。
- Criterion：比较符：等于；数值：3；单位：行；容差：0；阈值来源：需求文档 AC-FILE-001-01 的裁决结论；批准人：需求方。
- Script：`scripts/ac/AC-FILE-001-01.mjs` case `主路径`；证据为脚本 JSON 与走查截图。
- Owner：自动加人工。

#### AC-FILE-001-02 列表字段完整

- 场景：给定会话 S 的 3 个文件已加载；当用户读取文件列表；那么每行显示文件名、格式化后的大小、类型与时间。
- Trigger：读取会话 S 的文件列表并逐行检查渲染结果。
- Observe：接口每项的字段集合；DOM 每行文本中的文件名、大小、类型与时间；大小按 B、KB、MB 保留一位小数，容差 0.1。
- Criterion：比较符：大于等于；数值：9；单位：字段；容差：0；阈值来源：需求文档 AC-FILE-001-02；批准人：需求方。
- Script：`scripts/ac/AC-FILE-001-02.mjs` case `主路径`；证据为脚本 JSON 与截图。
- Owner：自动加人工。

#### AC-FILE-001-03 空态

- 场景：给定会话 S0 没有任何文件；当用户打开文件页；那么显示空态说明，文件行数为 0 且不显示总数。
- Trigger：打开会话 S0 的文件页。
- Observe：接口 `total` 与 `files`，DOM 空态节点，文件行数，总数展示是否存在。
- Criterion：比较符：等于；数值：0；单位：行；容差：0；阈值来源：需求文档 AC-FILE-001-03；批准人：需求方。
- Script：`scripts/ac/AC-FILE-001-03.mjs` case `主路径`；证据为脚本 JSON 与截图。
- Owner：自动加人工。

#### AC-FILE-001-04 加载失败可重试

- 场景：给定会话 S 的文件列表接口返回 500；当用户打开文件页并点击「重试」；那么先出现错误态，点击后该接口重新请求一次。
- Trigger：把 `/api/sessions/S/files` 置为 500，用户打开文件页后点击「重试」。
- Observe：错误态期间的文件行数，点击前后该接口的请求次数，重试后的列表或错误态。
- Criterion：比较符：等于；数值：2；单位：次请求；容差：0；阈值来源：需求文档 AC-FILE-001-04；批准人：需求方。
- Script：`scripts/ac/AC-FILE-001-04.mjs` case `负路径-接口 500`；证据为脚本 JSON 与网络日志。
- Owner：自动。

#### AC-FILE-001-05 负路径：非法 kind 被拒

- 场景：给定会话 S 存在；当请求 `GET /api/sessions/S/files?kind=docx`；那么接口返回 400 与文案「kind 只支持 artifact|upload|workspace」。
- Trigger：对会话 S 请求 `GET /api/sessions/S/files?kind=docx`，并读取文件页类型筛选的选项集合。
- Observe：HTTP 状态码与 `error.message`，文件页筛选下拉的选项集合，是否出现 docx。
- Criterion：比较符：等于；数值：400；单位：HTTP 状态码；容差：0；阈值来源：需求文档 AC-FILE-001-05；批准人：需求方。
- Script：`scripts/ac/AC-FILE-001-05.mjs` case `负路径-非法 kind`；证据为脚本 JSON。
- Owner：自动。

#### AC-FILE-001-06 负路径：会话不存在

- 场景：给定会话 id `nope` 不存在；当请求 `GET /api/sessions/nope/files`；那么接口返回 404 与文案「会话不存在」，前端显示同一文案且不渲染空态。
- Trigger：对不存在的会话 `nope` 请求 `GET /api/sessions/nope/files`。
- Observe：HTTP 状态码与 `error.message`，前端提示文案，空态节点是否渲染。
- Criterion：比较符：等于；数值：404；单位：HTTP 状态码；容差：0；阈值来源：需求文档 AC-FILE-001-06；批准人：需求方。
- Script：`scripts/ac/AC-FILE-001-06.mjs` case `负路径-会话不存在`；证据为脚本 JSON 与截图。
- Owner：自动加人工。

### 交接与依赖

- 交接：产品 spec 定稿后交设计写 `design.md`，设计定稿后交架构写 `tech.md` 与 `frontend.md`、`backend.md`，最后交测试写 `test.md`。
- 依赖与顺序：设计等本 spec 定稿后开工，前端、后端与测试以 `REQ-F04-001` 的六条验收标准为输入，不改写编号。

## 三、回写长期 spec 方案

### 回写目标章节

- 回写 `specs/contract/product/F04-文件与交付物/INDEX.md` 的「功能点正文」中 `FP-F04-001`：更新优先级、实现状态、当前剩余缺口与六条验收标准的内容。
- 回写 `specs/contract/product/F04-文件与交付物/INDEX.md` 与 `specs/contract/product/INDEX.md` 的「变更历史」，各追加一行。

### 新增与变更的需求点

- 新增需求点 `REQ-F04-001`，映射到功能点 `FP-F04-001 会话文件聚合与列表`；本次不新增功能点，不触发顶层 `specs/contract/INDEX.md` 注册。
- 变更需求点：无；六条验收标准沿用需求文档编号，回写时保持编号与标题一致。

### 回写验收

- 核对 `FP-F04-001` 的六条 AC 与本次 spec 的六条一一对应，编号连续且标题一致。
- 核对版本号次版本位加一、最近变更号写 `CHG-FILE-135`、更新时间取回写当天、变更历史追加一行。
- 证据位置：`specs/changes/CHG-FILE-135/product.md` 与回写后的 `specs/contract/product/F04-文件与交付物/INDEX.md`。
