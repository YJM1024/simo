# 变更产品 spec · CHG-FILE-129

| 字段 | 取值 |
|---|---|
| 变更号 | `CHG-FILE-129` |
| 文件类型 | `product` |
| owner 角色 | 产品 |
| 输入文件 | `specs/changes/CHG-FILE-129/requirement.md`、产品角色树入口 `specs/contract/product/INDEX.md` |
| 更新时间 | `2026-12-11` |

## 一、总体方案

### 变更背景与目标

- 会话文件聚合接口已存在，但前端没有文件页入口，用户无法在会话内查看产物、上传与工作区文件；六条 AC 已改写为可判定，前端入口与域级证据仍缺失。
- 本次目标是让用户从会话右栏进入文件页，页内按三类聚合展示会话文件，文件行数与接口 `total` 一致、每项返回九个字段、空态文件行数为 0、加载失败后点击「重试」使请求计数变为 2、非法 kind 返回 400、会话不存在返回 404。

### 用户可见行为与结果

- 当用户在会话右栏点击「文件」标签时，系统打开该会话的文件页，列出产物、上传与工作区三类文件，列出条数等于接口返回的文件总数。
- 文件页每一行显示文件名、大小、类型与时间，大小按 B、KB、MB 换算并保留 1 位小数。
- 当一个会话没有任何文件时，系统显示空态文案，文件行数为 0，不显示文件总数。
- 当文件列表加载失败时，系统显示错误态并给出「重试」，点击后重新请求文件列表接口。
- 当请求的 kind 不是 artifact、upload、workspace 之一时，系统返回 400 并提示「kind 只支持 artifact|upload|workspace」，筛选下拉不提供该类选项。
- 当请求的会话不存在时，系统返回 404 并提示「会话不存在」，文件页显示同一文案，不渲染空态。
- 与现状的差异：此前会话内没有文件页入口；本次新增入口与列表，用户在同一会话内即可看到三类文件的名称、大小、类型与时间。

### 范围与非目标

- 本次范围：在会话右栏提供「文件」标签入口与文件页，按 artifact、upload、workspace 三类聚合展示会话文件，覆盖列表字段、空态、加载失败重试、非法 kind 与会话不存在两条拒绝路径。
- 非目标（不做）：不做上传与附件改造、交付物卡片与列表、预览与下载、工作区目录与输出隔离、PDF/Office/图片文件生成，原因是这些行为分属 FP-F04-002 至 FP-F04-006，已有各自的目标行为与验收标准，本次只补会话文件页的聚合展示与入口。

### 约束与依赖

- 依赖既有会话文件聚合接口 `GET /api/sessions/{id}/files` 的字段、文案与状态码口径，来源：需求文档 AC-FILE-001-01、AC-FILE-001-02、AC-FILE-001-05、AC-FILE-001-06。
- 依赖会话右栏能够放置「文件」标签，来源：需求文档 AC-FILE-001-01。
- 约束：文件页只列该会话的产物、上传与工作区文件，kind 只接受 artifact、upload、workspace 三个取值，来源：需求文档 AC-FILE-001-05。
- 约束：本功能点当前实现状态为 partial，前端文件页入口与域级证据缺失，来源：`specs/contract/product/F04-文件与交付物/INDEX.md` 的 FP-F04-001。
- 约束：接口字段、错误文案与状态码以需求文档为准，设计与实现不自行更改。
- 本次「工作区（workspace）」类文件没有样例数据，无样例、不补造；这类文件的验收以接口字段与列表行为为准。

### 待确认

- 无

## 二、需求点与验收标准

### 需求点清单

| 需求点编号 | 描述 | 优先级 | 验收标准 |
|---|---|---|---|
| `REQ-F04-001` | 用户在会话右栏点击「文件」标签进入文件页，页内按产物、上传与工作区三类列出文件名、大小、类型与时间，空态与加载失败有出口，非法 kind 与会话不存在分别被拒绝并提示。 | P0 | AC-FILE-001-01、AC-FILE-001-02、AC-FILE-001-03、AC-FILE-001-04、AC-FILE-001-05、AC-FILE-001-06 |

#### AC-FILE-001-01 会话文件页入口与条数一致
场景：给定会话 S 有 2 个 artifact 与 1 个 upload；当用户在会话右栏点击「文件」标签；那么文件页列出 3 行文件，逐行名称与接口返回一致。

- Trigger：会话 S 存在 2 个 artifact 与 1 个 upload，用户从会话右栏「文件」标签进入文件页，文件页请求 `GET /api/sessions/S/files`。
- Observe：接口返回 `ok=true`、`total=3`、`files.length=3`；页面文件行数为 3，逐行 `name` 与接口一致；入口固定在会话右栏的「文件」标签。该验收标准于 2026-11-22 裁决。
- Criterion：比较符：=；数值：3；单位：行；容差：0；阈值来源：需求文档 AC-FILE-001-01；批准人：需求方
- Script：断言脚本 `scripts/ac/AC-FILE-001-01.mjs` case `主路径`；证据为脚本 JSON 与走查截图。
- Owner：自动 + 人工。

#### AC-FILE-001-02 列表字段完整
场景：给定会话 S 有 3 个文件；当用户打开文件页读取列表；那么每行显示文件名、大小、类型与时间，接口每项含九个字段。

- Trigger：会话 S 的 3 个文件已存在，用户打开文件页并读取列表，接口为 `GET /api/sessions/S/files`。
- Observe：接口每项含 `id`、`kind`、`name`、`mime`、`size`、`createdAt`、`source`、`previewUrl`、`downloadUrl` 九个字段；每行文本含格式化后的大小，单位取 B、KB、MB，保留 1 位小数，与真实值相差不超过 0.1；每行含时间；缺任一字段即判失败。
- Criterion：比较符：=；数值：9；单位：个字段；容差：0；阈值来源：需求文档 AC-FILE-001-02；批准人：需求方
- Script：断言脚本 `scripts/ac/AC-FILE-001-02.mjs` case `主路径`；证据为脚本 JSON 与截图。
- Owner：自动 + 人工。

#### AC-FILE-001-03 空态
场景：给定会话 S0 没有任何文件；当用户打开 S0 的文件页；那么显示空态文案，文件行数为 0。

- Trigger：会话 S0 的产物、上传与工作区文件数量均为 0，用户打开 S0 的文件页。
- Observe：接口返回 `total=0` 与 `files=[]`；页面空态节点存在；文件行数为 0；页面不显示文件总数。
- Criterion：比较符：=；数值：0；单位：行；容差：0；阈值来源：需求文档 AC-FILE-001-03；批准人：需求方
- Script：断言脚本 `scripts/ac/AC-FILE-001-03.mjs` case `主路径`；证据为脚本 JSON 与截图。
- Owner：自动 + 人工。

#### AC-FILE-001-04 加载失败可重试
场景：给定 `/api/sessions/S/files` 返回 500；当用户打开文件页并点击「重试」；那么先显示错误态，点击后该接口请求计数从 1 变为 2。

- Trigger：把 `/api/sessions/S/files` 置为 500，用户打开文件页并点击「重试」。
- Observe：错误态期间文件行数为 0；点击「重试」后该接口请求计数由 1 变为 2。
- Criterion：比较符：=；数值：2；单位：次请求；容差：0；阈值来源：需求文档 AC-FILE-001-04；批准人：需求方
- Script：断言脚本 `scripts/ac/AC-FILE-001-04.mjs` case `负路径-接口 500`；证据为脚本 JSON 与网络日志。
- Owner：自动。

#### AC-FILE-001-05 负路径：非法 kind 被拒
场景：给定会话 S 存在；当请求 `GET /api/sessions/S/files?kind=docx`；那么返回 400 与文案「kind 只支持 artifact|upload|workspace」，筛选下拉不出现 docx 选项。

- Trigger：会话 S 存在，用户或脚本请求 `GET /api/sessions/S/files?kind=docx`，并查看文件页筛选下拉。
- Observe：HTTP 状态码为 400，`error.message` 精确等于「kind 只支持 artifact|upload|workspace」；下拉选项集合只有 artifact、upload、workspace 三类或含「全部」，不包含 `docx`。
- Criterion：比较符：=；数值：400；单位：HTTP 状态码；容差：0；阈值来源：需求文档 AC-FILE-001-05；批准人：需求方
- Script：断言脚本 `scripts/ac/AC-FILE-001-05.mjs` case `负路径-非法 kind`；证据为脚本 JSON。
- Owner：自动。

#### AC-FILE-001-06 负路径：会话不存在
场景：给定会话 id `nope` 不存在；当请求 `GET /api/sessions/nope/files`；那么返回 404 与文案「会话不存在」，前端显示同一文案且不渲染空态。

- Trigger：会话 id `nope` 不存在，用户或脚本请求 `GET /api/sessions/nope/files` 并打开前端对应文件页。
- Observe：HTTP 状态码为 404，`error.message` 等于「会话不存在」；前端显示同一文案，不渲染空态。
- Criterion：比较符：=；数值：404；单位：HTTP 状态码；容差：0；阈值来源：需求文档 AC-FILE-001-06；批准人：需求方
- Script：断言脚本 `scripts/ac/AC-FILE-001-06.mjs` case `负路径-会话不存在`；证据为脚本 JSON 与截图。
- Owner：自动 + 人工。

### 交接与依赖

- 交给设计：REQ-F04-001 与 AC-FILE-001-01 至 AC-FILE-001-06 的验收口径，设计据此写 `design.md`，覆盖文件页入口、列表、空态、加载失败与两类拒绝提示的可见方案。
- 交给架构：设计 spec 定稿后，架构据本 spec 与 `design.md` 写 `tech.md` 与涉及侧 spec，落接口与实现方案。
- 交给测试：测试据 AC 编号在 `test.md` 写用例矩阵，断言脚本与证据形式按需求文档给定口径。
- 依赖与顺序：设计等本 spec 定稿后开工，架构等设计 spec 定稿后开工，测试等架构 spec 定稿后开工；本 spec 的输入为需求文档与产品树 FP-F04-001，需求文档变更时同步复核本 spec。

## 三、回写长期 spec 方案

### 回写目标章节

- `specs/contract/product/F04-文件与交付物/INDEX.md` 的「功能点正文 · FP-F04-001 会话文件聚合与列表」：目标行为与六条 AC 与本次 spec 对齐，并按阶段三验收结论更新「实现状态」与「当前剩余缺口」两行。
- `specs/contract/product/F04-文件与交付物/INDEX.md` 与 `specs/contract/product/INDEX.md` 的首部字段：版本号次版本位加一，最近变更号写 `CHG-FILE-129`，更新时间写回写当天。
- 两份 INDEX 的「变更历史」：各追加一行，三列依次为变更号、日期与变更摘要。

### 新增与变更的需求点

- 新增需求点 `REQ-F04-001`「会话文件聚合与列表」，映射到功能点 `FP-F04-001`；本次不新增功能点编号，不在顶层 `specs/contract/INDEX.md` 注册。
- 变更需求点的内容：FP-F04-001 的目标行为与 AC 保持六条，编号 `AC-FILE-001-01` 至 `AC-FILE-001-06` 不变；回写补入本次的入口、列表字段、空态、加载失败重试与两类拒绝路径的结论，不新增或删除验收标准。

### 回写验收

- FP-F04-001 的目标行为与 `REQ-F04-001` 的描述一致，AC 仍为六条且编号连续，逐条与本次 spec 明细中的 Criterion 六项一致。
- 两份 INDEX 的版本均为 v1.1，最近变更号均为 `CHG-FILE-129`，更新时间均为回写当天，变更历史各新增一行且摘要与本次变更一致。
- 顶层 `specs/contract/INDEX.md` 无新增功能点编号，不需要登记。
- 回写证据位置为 `specs/contract/product/F04-文件与交付物/INDEX.md` 与 `specs/contract/product/INDEX.md`，由验收角色复核。
