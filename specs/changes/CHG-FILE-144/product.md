# 变更产品 spec · CHG-FILE-144

| 字段 | 取值 |
|---|---|
| 变更号 | `CHG-FILE-144` |
| 文件类型 | `product` |
| owner 角色 | 产品 |
| 输入文件 | `specs/changes/CHG-FILE-144/requirement.md`、`specs/contract/product/INDEX.md`、`specs/contract/product/F04-文件与交付物/INDEX.md` |
| 更新时间 | `2026-12-11` |

## 一、总体方案

### 变更背景与目标

- 现状：后端已提供会话文件聚合与分页，会话右栏没有文件页入口，用户无法在会话内查看产物、上传与工作区文件；`FP-F04-001` 的实现状态为 `partial`，域级测试与证据缺失。
- 目标：会话右栏出现「文件」标签，进入后按 artifact、upload、workspace 三类列出该会话文件，3 个文件时渲染 3 行且九字段完整；空态、失败重试、非法 `kind` 与会话不存在四种情形各有明确结果。

### 用户可见行为与结果

- 当用户在会话右栏点击「文件」标签时，系统打开文件页并列出该会话的产物、上传与工作区文件，页面文件行数等于接口返回的 `files.length`。
- 文件页每行显示文件名、大小、类型与时间，大小按 B/KB/MB 格式化并保留 1 位小数，容差 0.1。
- 当会话没有任何文件时，文件页显示空态，文件行数为 0，页面不显示非零总数。
- 当文件列表请求失败时，文件页显示带失败原因的错误态和「重试」入口，点击后重新请求同一接口。
- 当请求的文件类型不在 artifact、upload、workspace 之内时，接口返回 400 并提示「kind 只支持 artifact|upload|workspace」，文件页筛选下拉不提供其它类型。
- 当会话不存在时，接口返回 404 并提示「会话不存在」，文件页显示同一文案且不出现空态。
- 与现状的差异：现状只有后端聚合与分页能力，会话右栏没有文件页入口；变更后入口固定在右栏「文件」标签，用户可在会话内查看该会话文件，六种结果全部可由脚本复核。

### 范围与非目标

- 本次范围：只做会话右栏「文件」标签入口与文件页，按 artifact、upload、workspace 三类聚合该会话文件，展示九字段与格式化大小，处理空态、失败重试、非法 `kind` 与会话不存在四种结果；对应 AC-FILE-001-01 至 AC-FILE-001-06。
- 非目标：不做上传与附件，不做交付物卡片列表，不做预览与下载分类型渲染，不做目录隔离，不做文件生成；原因是这五项分别属于 FP-F04-002 至 FP-F04-006，超出 FP-F04-001 的会话文件聚合与列表范围，纳入本变更会扩大验收范围。

### 约束与依赖

- 约束：接口每项沿用现有契约的九个字段 id、kind、name、mime、size、createdAt、source、previewUrl、downloadUrl，来源 `specs/changes/CHG-FILE-144/requirement.md` 的 AC-FILE-001-02。
- 约束：非法 `kind` 返回 400、文案「kind 只支持 artifact|upload|workspace」；会话不存在返回 404、文案「会话不存在」，来源 `specs/changes/CHG-FILE-144/requirement.md` 的 AC-FILE-001-05 与 AC-FILE-001-06。
- 约束：文件页筛选下拉取「全部」加 artifact、upload、workspace 共 4 个选项，取自 requirement.md AC-FILE-001-05 允许的两种形态，由产品选定为本次验收口径。
- 依赖：产品角色树 `specs/contract/product/F04-文件与交付物/INDEX.md` 的 FP-F04-001 已登记同一组 AC，本 spec 以它为基线定稿；需求文档 `specs/changes/CHG-FILE-144/requirement.md` 是本轮唯一需求来源。
- 无样例、不补造：需求文档未给出 workspace 类文件样例，本次不补造样例数据，workspace 类文件的验收按接口契约构造夹具执行。

### 待确认

- 无。

## 二、需求点与验收标准

### 需求点清单

| 需求点编号 | 描述 | 优先级 | 验收标准 |
|---|---|---|---|
| `REQ-F04-001` | 用户在会话右栏进入文件页，看到该会话的产物、上传与工作区文件，九字段完整；空态、失败重试、非法 kind 与会话不存在都有明确结果。 | P0 | AC-FILE-001-01 主路径：会话文件页入口与条数一致；AC-FILE-001-02 列表字段完整；AC-FILE-001-03 空态；AC-FILE-001-04 加载失败可重试；AC-FILE-001-05 负路径：非法 kind 被拒；AC-FILE-001-06 负路径：会话不存在 |

#### AC-FILE-001-01 主路径：会话文件页入口与条数一致

场景：给定会话 S 有 2 个 artifact 与 1 个 upload；当用户在会话右栏点击「文件」标签；那么文件页列出 3 行文件，DOM 文件行数等于接口 `files.length`。

- Trigger：前置为会话 S 含 2 个 artifact、1 个 upload；动作为在会话右栏点击「文件」标签进入文件页。
- Observe：入口固定于会话右栏「文件」标签，该位置于 2026-11-22 已裁决；文件页列出 3 行文件，逐行 `name` 与接口一致，接口返回 `ok=true`、`total=3`。
- Criterion：比较符：等于；数值：3；单位：行；容差：0；阈值来源：产品决策；批准人：需求方。
- Script：`scripts/ac/AC-FILE-001-01.mjs` case `主路径`；证据为脚本 JSON 与走查截图。
- Owner：自动+人工。

#### AC-FILE-001-02 列表字段完整

场景：给定会话 S 的 3 个文件已聚合返回；当用户查看文件页每一行；那么接口每项含九个字段，每行显示文件名、大小、类型与时间。

- Trigger：前置为该会话有 2 个 artifact 与 1 个 upload；动作为读取文件列表接口与文件页每行文本。
- Observe：接口每项含 id、kind、name、mime、size、createdAt、source、previewUrl、downloadUrl；DOM 每行文本含格式化后的大小与时间，大小单位为 B/KB/MB 并保留 1 位小数；缺字段或大小格式不符即判不通过。
- Criterion：比较符：大于等于；数值：9；单位：个字段；容差：0；阈值来源：产品决策；批准人：需求方。
- Script：`scripts/ac/AC-FILE-001-02.mjs` case `主路径`；证据为脚本 JSON 与截图。
- Owner：自动+人工。

#### AC-FILE-001-03 空态

场景：给定会话 S0 没有任何文件；当用户打开文件页；那么页面显示空态文案，文件行数为 0，且不显示假总数。

- Trigger：前置为会话 S0 无任何文件；动作为打开文件页。
- Observe：接口返回 `total=0` 与空 `files` 数组；DOM 空态节点存在，文件行数为 0，页面不显示非零总数。
- Criterion：比较符：等于；数值：0；单位：行；容差：0；阈值来源：产品决策；批准人：需求方。
- Script：`scripts/ac/AC-FILE-001-03.mjs` case `主路径`；证据为脚本 JSON 与截图。
- Owner：自动+人工。

#### AC-FILE-001-04 加载失败可重试

场景：给定会话文件列表接口被置为 500；当用户打开文件页并点击「重试」；那么先出现错误态且文件行数为 0，点击后该接口请求计数由 1 变为 2。

- Trigger：前置为把 `/api/sessions/S/files` 置为 500；动作为打开文件页并点击「重试」。
- Observe：错误态期间文件行数为 0；点击重试后同一接口被再次请求，请求计数由 1 变 2；错误态文案含失败原因与重试入口。
- Criterion：比较符：等于；数值：2；单位：次；容差：0；阈值来源：产品决策；批准人：需求方。
- Script：`scripts/ac/AC-FILE-001-04.mjs` case `负路径-接口 500`；证据为脚本 JSON 与网络日志。
- Owner：自动。

#### AC-FILE-001-05 负路径：非法 kind 被拒

场景：给定会话 S 存在；当请求携带 `kind=docx`；那么接口返回 400，文案为「kind 只支持 artifact|upload|workspace」，文件页筛选下拉不含 docx。

- Trigger：前置为无；动作为请求 `GET /api/sessions/S/files?kind=docx` 并读取文件页筛选下拉选项。
- Observe：HTTP 状态为 400，`error.message` 精确等于「kind 只支持 artifact|upload|workspace」；筛选下拉只提供「全部」与三类文件共 4 个选项，不出现 docx。
- Criterion：比较符：等于；数值：400；单位：HTTP 状态码；容差：0；阈值来源：产品决策；批准人：需求方。
- Script：`scripts/ac/AC-FILE-001-05.mjs` case `负路径-非法 kind`；证据为脚本 JSON。
- Owner：自动。

#### AC-FILE-001-06 负路径：会话不存在

场景：给定会话 id `nope` 不存在；当请求该会话的文件列表；那么接口返回 404，文案为「会话不存在」，页面显示同一文案且不渲染空态。

- Trigger：前置为会话 id `nope` 不存在；动作为请求该会话的文件列表接口并打开文件页。
- Observe：HTTP 状态为 404，`error.message` 精确等于「会话不存在」；文件页显示同一文案，页面不出现空态节点。
- Criterion：比较符：等于；数值：404；单位：HTTP 状态码；容差：0；阈值来源：产品决策；批准人：需求方。
- Script：`scripts/ac/AC-FILE-001-06.mjs` case `负路径-会话不存在`；证据为脚本 JSON 与截图。
- Owner：自动+人工。

### 交接与依赖

- 交给设计：按本 spec 第二节的 `REQ-F04-001` 与 6 条 AC 写 `design.md`，覆盖「文件」标签入口、列表字段、空态、错误与重试、筛选下拉；交互与视觉由设计定稿，产品不预设交互方案。
- 交给架构与前后端：设计定稿后按 AC 中的状态码与文案写 `tech.md`、`frontend.md`、`backend.md`，接口路径与组件结构由架构决定。
- 交给测试：按 AC 编号与场景写 `test.md` 用例矩阵，脚本路径沿用 requirement.md 指定的 `scripts/ac/AC-FILE-001-01.mjs` 至 `-06.mjs`；本 spec 不写用例编号与命令。
- 依赖与顺序：需求文档到本 spec、设计、架构与前后端、测试依次交接；本步回执后由项目经理按阶段一步骤顺序派下一步。

## 三、回写长期 spec 方案

### 回写目标章节

- 回写 `specs/contract/product/F04-文件与交付物/INDEX.md` 的「功能点正文 → FP-F04-001 会话文件聚合与列表」：目标行为与 6 条 AC 沿用本次结论，补登记需求点编号 `REQ-F04-001`。
- 回写该分类 INDEX 的首部字段与「变更历史」：版本由 v1.0 改为 v1.1，最近变更号写 `CHG-FILE-144`，更新时间写 `2026-12-11`，变更历史追加一行。
- 回写角色树入口 `specs/contract/product/INDEX.md` 的首部字段与「变更历史」：版本由 v1.0 改为 v1.1，最近变更号与更新时间同步，变更历史追加同一变更号一行。
- 分类清单的功能点计数保持 6 个，不新增功能点编号。

### 新增与变更的需求点

- 新增需求点 `REQ-F04-001`，映射到现有功能点 `FP-F04-001 会话文件聚合与列表`；不新增功能点编号，不占用其它分类代码。
- 变更需求点 `REQ-F04-001`：6 条验收标准沿用 `AC-FILE-001-01` 至 `AC-FILE-001-06`，不修改 AC 编号与内容；FP-F04-001 的「当前剩余缺口」在阶段三按验收结论更新，验收通过时改为「无」。
- 未覆盖的 FP-F04-002 至 FP-F04-006 正文保持原样。

### 回写验收

- 核对 6 条 AC 编号与内容同本 spec 一致，`REQ-F04-001` 与 `FP-F04-001` 的映射可查。
- 核对 F04 分类 INDEX 与角色树入口 INDEX 的版本号 v1.1、最近变更号 `CHG-FILE-144`、更新时间 `2026-12-11`，两张变更历史各新增一行。
- 核对 FP-F04-002 至 FP-F04-006 未改动，功能点计数仍为 6。
- 证据位置：回写后的 `specs/contract/product/F04-文件与交付物/INDEX.md` 与 `specs/contract/product/INDEX.md`；回写自检日志按阶段三派单指定路径留存。
