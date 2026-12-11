# 变更产品 spec · CHG-FILE-116

| 字段 | 取值 |
|---|---|
| 变更号 | `CHG-FILE-116` |
| 文件类型 | `product` |
| owner 角色 | 产品 |
| 输入文件 | `specs/changes/CHG-FILE-116/requirement.md`、产品角色树入口 `specs/contract/product/INDEX.md` |
| 更新时间 | `2026-12-11` |

## 一、总体方案

### 变更背景与目标

- 背景：会话文件的聚合与分页能力在后端已经存在，会话内却没有文件页，用户无法在一个入口看到该会话的产物、上传与工作区文件，域级测试与证据也仍然缺少（来源：`specs/changes/CHG-FILE-116/requirement.md` 的「落地前差距」与「当前剩余缺口」）。
- 目标：在会话右栏加入「文件」标签与文件页，页内按 artifact、upload、workspace 三类聚合列出该会话文件并保持九个字段完整，空态、加载失败可重试、非法 kind 与会话不存在四种分支都有明确出口，六条验收标准都能被脚本逐条判定。

### 用户可见行为与结果

- 当用户点击会话右栏的「文件」标签时，系统打开文件页并列出该会话的产物、上传与工作区文件，每行显示文件名、大小、类型与时间。
- 当会话没有任何文件时，系统显示空态文案，文件行数为 0，且页面不显示总数。
- 当文件列表加载失败时，系统显示错误态与「重试」入口，点击后重新发起请求；错误态期间文件行数为 0。
- 当用户请求的文件类型不是产物、上传、工作区三类之一时，系统拒绝请求并提示「kind 只支持 artifact|upload|workspace」，类型筛选只提供这三类或含「全部」。
- 当用户打开不存在的会话的文件页时，系统提示「会话不存在」，页面不显示空态。
- 与现状的差异：现状会话内没有文件页，三类文件没有统一入口；本次新增右栏「文件」标签与文件页，把产物、上传与工作区文件收进同一列表。

### 范围与非目标

- 本次范围：在会话右栏新增「文件」标签与文件页，按 artifact、upload、workspace 三类聚合列出该会话文件，并补齐空态、加载失败重试、非法 kind 与会话不存在四种分支的出口。
- 非目标：本次不做上传入口、交付物卡片列表与文件预览下载交互，不做这三项的原因是它们分别属于 `FP-F04-002`、`FP-F04-003`、`FP-F04-004`，本次只收敛「会话文件聚合与列表」一个功能点。

### 约束与依赖

- 约束：入口固定为会话右栏的「文件」标签，类型筛选只提供 artifact、upload、workspace 三类或含「全部」，来源为 `specs/changes/CHG-FILE-116/requirement.md` 的 `AC-FILE-001-01` 与 `AC-FILE-001-05`（2026-11-22 已裁决）。
- 约束：列表每项固定含 `id`、`kind`、`name`、`mime`、`size`、`createdAt`、`source`、`previewUrl`、`downloadUrl` 九个字段，接口与界面都不增减，来源为同一文件的 `AC-FILE-001-02`。
- 约束：workspace 类没有样例，无样例、不补造；该类文件按与 artifact、upload 相同的九字段规则展示，条数按会话实际内容返回，会话没有任何文件时整页显示空态。
- 依赖：后端的会话文件聚合接口已经存在，本次不改变它的契约（来源：同一文件的「落地前差距」写明后端聚合与分页存在）。
- 依赖：产品角色树 `specs/contract/product/F04-文件与交付物/INDEX.md` 的 `FP-F04-001` 已登记同一组 AC，本次 spec 与它逐条对齐。

### 待确认

- 无。

## 二、需求点与验收标准

### 需求点清单

| 需求点编号 | 描述 | 优先级 | 验收标准 |
|---|---|---|---|
| `REQ-F04-001` | 用户从会话右栏「文件」标签进入文件页，看到该会话的产物、上传与工作区文件列表，每行字段完整；空态、加载失败可重试、非法 kind 与会话不存在四种情形都有明确出口。 | P0 | `AC-FILE-001-01` 入口与条数一致、`AC-FILE-001-02` 字段完整、`AC-FILE-001-03` 空态、`AC-FILE-001-04` 加载失败可重试、`AC-FILE-001-05` 非法 kind 被拒、`AC-FILE-001-06` 会话不存在 |

#### AC-FILE-001-01 主路径：会话文件页入口与条数一致
场景：给定会话 S 已有 2 个 artifact 与 1 个 upload，共 3 个文件；当用户在会话右栏点击「文件」标签进入文件页；那么抽屉内列出 3 行文件，逐行文件名与列表接口返回的 `name` 一致。

- Trigger：会话 S 有 2 个 artifact 与 1 个 upload；在会话右栏点击「文件」标签进入文件页。
- Observe：抽屉内文件行数、列表接口的 `ok` 与 `total`、`files.length`，以及逐行 `name` 文本。
- Criterion：比较符：等于；数值：3；单位：行；容差：0；阈值来源：需求文档 `AC-FILE-001-01`；批准人：需求方。
- Script：`scripts/ac/AC-FILE-001-01.mjs` case `主路径`；证据：脚本 JSON 与走查截图。
- Owner：自动+人工。

#### AC-FILE-001-02 列表字段完整
场景：给定会话 S 的 3 个文件已列在文件页；当用户读取列表每行；那么接口每项含 id、kind、name、mime、size、createdAt、source、previewUrl、downloadUrl 九个字段，每行显示文件名、大小、类型与时间。

- Trigger：会话 S 有 2 个 artifact 与 1 个 upload；打开文件页后读取列表。
- Observe：接口每项的字段集合与字段数；每行文本里的文件名、大小（B/KB/MB，1 位小数，容差 0.1）与时间。
- Criterion：比较符：等于；数值：9；单位：个字段；容差：0；阈值来源：需求文档 `AC-FILE-001-02`；批准人：需求方。
- Script：`scripts/ac/AC-FILE-001-02.mjs` case `主路径`；证据：脚本 JSON 与截图。
- Owner：自动+人工。

#### AC-FILE-001-03 空态
场景：给定会话 S0 没有任何文件；当用户打开 S0 的文件页；那么页面显示空态文案，文件行数为 0，且不显示总数。

- Trigger：会话 S0 没有任何文件；打开 S0 的文件页。
- Observe：空态节点是否存在、文件行数、页面是否显示总数、列表接口的 `total` 与 `files`。
- Criterion：比较符：等于；数值：0；单位：行；容差：0；阈值来源：需求文档 `AC-FILE-001-03`；批准人：需求方。
- Script：`scripts/ac/AC-FILE-001-03.mjs` case `主路径`；证据：脚本 JSON 与截图。
- Owner：自动+人工。

#### AC-FILE-001-04 加载失败可重试
场景：给定 `/api/sessions/S/files` 被置为返回 500；当用户打开文件页并点击「重试」；那么先显示错误态且文件行数为 0，点击后重新请求，该接口的请求计数由 1 变为 2。

- Trigger：把 `/api/sessions/S/files` 置为 500；打开文件页并点击「重试」。
- Observe：错误态节点、错误态期间的文件行数、该接口的请求计数。
- Criterion：比较符：等于；数值：2；单位：次请求；容差：0；阈值来源：需求文档 `AC-FILE-001-04`；批准人：需求方。
- Script：`scripts/ac/AC-FILE-001-04.mjs` case `负路径-接口 500`；证据：脚本 JSON 与网络日志。
- Owner：自动。

#### AC-FILE-001-05 负路径：非法 kind 被拒
场景：给定文件页的类型筛选已渲染；当用户请求 `kind=docx` 的文件列表；那么请求返回 400 并提示「kind 只支持 artifact|upload|workspace」，筛选不提供 docx 选项。

- Trigger：无前置数据；请求 `GET /api/sessions/S/files?kind=docx` 并读取类型筛选的选项集合。
- Observe：响应状态码、`error.message` 文本、类型筛选的选项集合。
- Criterion：比较符：等于；数值：400；单位：HTTP 状态码；容差：0；阈值来源：需求文档 `AC-FILE-001-05`；批准人：需求方。
- Script：`scripts/ac/AC-FILE-001-05.mjs` case `负路径-非法 kind`；证据：脚本 JSON。
- Owner：自动。

#### AC-FILE-001-06 负路径：会话不存在
场景：给定会话 id `nope` 不存在；当用户请求 `nope` 的文件列表；那么返回 404 并提示「会话不存在」，页面不渲染空态。

- Trigger：会话 id `nope` 不存在；请求 `GET /api/sessions/nope/files` 并打开该会话的文件页。
- Observe：响应状态码、`error.message` 文本、页面提示文案、空态节点是否存在。
- Criterion：比较符：等于；数值：404；单位：HTTP 状态码；容差：0；阈值来源：需求文档 `AC-FILE-001-06`；批准人：需求方。
- Script：`scripts/ac/AC-FILE-001-06.mjs` case `负路径-会话不存在`；证据：脚本 JSON 与截图。
- Owner：自动+人工。

### 交接与依赖

- 设计：接收 `REQ-F04-001` 与六条 AC，在 `specs/changes/CHG-FILE-116/design.md` 中确定「文件」标签的入口位置、文件页列表行与空态、错误态、筛选下拉的界面方案，不改变本 spec 的验收口径。
- 架构：接收同一组结论，在 `specs/changes/CHG-FILE-116/tech.md` 及涉及侧的 `frontend.md`、`backend.md` 中落实九字段的接口契约与四类响应的处理方式，供前端与测试引用。
- 测试：按六条 AC 在 `specs/changes/CHG-FILE-116/test.md` 中写用例矩阵，保持 `scripts/ac/AC-FILE-001-01.mjs` 至 `AC-FILE-001-06.mjs` 的 case 名称与六条标准一一对应。
- 依赖与顺序：产品定稿后设计开工，设计定稿后架构写 `tech.md`，架构定稿后测试写 `test.md`；本角色的输入是 `specs/changes/CHG-FILE-116/requirement.md` 与产品角色树 `FP-F04-001` 的现有登记。

## 三、回写长期 spec 方案

### 回写目标章节

- `specs/contract/product/INDEX.md`：版本由 `v1.0` 改为 `v1.1`，最近变更号改为 `CHG-FILE-116`，更新时间改为 `2026-12-11`，变更历史追加一行。
- `specs/contract/product/F04-文件与交付物/INDEX.md`：首部同样改为 `v1.1`、`CHG-FILE-116`、`2026-12-11`；「功能点正文 · FP-F04-001 会话文件聚合与列表」的目标行为与六条 AC 按本次结论对齐；变更历史追加一行，三列为 `CHG-FILE-116`、`2026-12-11` 与变更摘要。
- 需要新增或合并的条目：本次没有新增功能点，`FP-F04-002` 至 `FP-F04-006` 的正文与 AC 保持原样。

### 新增与变更的需求点

- 新增需求点 `REQ-F04-001`，映射功能点 `FP-F04-001`；本次不新增功能点编号，不在顶层 `specs/contract/INDEX.md` 注册新编号。
- 变更需求点：无；`FP-F04-002` 至 `FP-F04-006` 未被本次变更覆盖，回写时不动。

### 回写验收

- 核对两份产品 INDEX 的首部字段为 `v1.1`、`CHG-FILE-116`、`2026-12-11`，且变更历史末行为本次变更号与日期。
- 核对 `FP-F04-001` 的六条 AC 编号、标题与 Criterion 数值与本次 `product.md` 第二部分逐条一致。
- 证据位置：`specs/contract/product/INDEX.md`、`specs/contract/product/F04-文件与交付物/INDEX.md` 与 `specs/changes/CHG-FILE-116/product.md` 的对照结果由阶段三回写人在回执中给出。
