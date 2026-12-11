# 变更产品 spec · CHG-FILE-128

| 字段 | 取值 |
|---|---|
| 变更号 | `CHG-FILE-128` |
| 文件类型 | `product` |
| owner 角色 | 产品 |
| 输入文件 | `specs/changes/CHG-FILE-128/requirement.md`、产品角色树入口 `specs/contract/product/INDEX.md` |
| 更新时间 | `2026-12-11` |

## 一、总体方案

### 变更背景与目标

- 变更背景：会话文件聚合接口与分页已在后端存在，会话内没有「文件」页入口，用户无法查看该会话的产物、上传与工作区文件，域级测试与证据也仍缺失。
- 变更目标：会话右栏「文件」标签内提供文件页，列出该会话三类文件且每行字段齐全，空态、加载失败、非法 kind 与会话不存在都有可观察结果，六条验收标准均可判定。

### 用户可见行为与结果

- 当会话存在产物、上传或工作区文件时，用户点击会话右栏「文件」标签，系统在抽屉内按行列出该会话的文件，行数与该会话文件数一致。
- 系统在文件页每行显示文件名、大小、类型与时间，大小按 B、KB、MB 单位与一位小数格式化。
- 当会话没有任何文件时，系统在文件页显示空态文案，文件行数为 0，页面不显示总数。
- 当文件列表加载失败时，系统显示错误态与「重试」入口，用户点击后系统重新发起一次请求。
- 当筛选的类型不是 artifact、upload、workspace 之一时，系统提示「kind 只支持 artifact|upload|workspace」。
- 系统在类型筛选下拉中只提供 artifact、upload、workspace 三类选项。
- 当会话 id 不存在时，系统显示「会话不存在」且不渲染空态。
- 与现状的差异：现状只有后端聚合接口，用户没有入口进入文件页，也看不到上述空态、失败与两类拒绝结果。

### 范围与非目标

- 本次范围：会话右栏「文件」标签入口与文件页展示，覆盖三类文件聚合列表、字段展示、空态、加载失败重试、非法 kind 与会话不存在，对应 AC-FILE-001-01 至 AC-FILE-001-06。
- 非目标：本次不做文件预览与下载交互、不做上传入口、不改文件落盘与目录隔离规则，三者分别归 FP-F04-004、FP-F04-002 与 FP-F04-005，原因是本次需求只覆盖会话文件聚合与列表，并入这些能力会扩大范围并让证据口径跨功能点。

### 约束与依赖

- 约束：文件页入口固定在会话右栏「文件」标签，来源 `specs/changes/CHG-FILE-128/requirement.md`（下文简写 requirement.md）的 AC-FILE-001-01。
- 约束：非法 kind 的拒绝文案为「kind 只支持 artifact|upload|workspace」，来源 requirement.md 的 AC-FILE-001-05。
- 约束：会话不存在的拒绝文案为「会话不存在」，来源 requirement.md 的 AC-FILE-001-06。
- 依赖：后端会话文件聚合接口 `GET /api/sessions/{id}/files` 已存在，返回每项含 id、kind、name、mime、size、createdAt、source、previewUrl、downloadUrl 九个字段，来源 requirement.md 的 AC-FILE-001-02 与「落地前差距」。
- 依赖：六条验收标准的断言脚本 `scripts/ac/AC-FILE-001-01.mjs` 至 `AC-FILE-001-06.mjs` 由测试角色登记与执行，证据落在脚本 JSON、截图与网络日志。
- 无样例、不补造。

### 待确认

- 无。

## 二、需求点与验收标准

### 需求点清单

| 需求点编号 | 描述 | 优先级 | 验收标准 |
|---|---|---|---|
| `REQ-F04-001` | 用户从会话右栏「文件」标签进入文件页，按行看到该会话的产物、上传与工作区文件，每行显示文件名、大小、类型与时间；无文件时显示空态，加载失败可重试，非法 kind 与会话不存在都被明确拒绝。 | P0 | AC-FILE-001-01 入口与条数；AC-FILE-001-02 字段展示；AC-FILE-001-03 空态；AC-FILE-001-04 失败可重试；AC-FILE-001-05 非法 kind；AC-FILE-001-06 会话不存在 |

#### AC-FILE-001-01 主路径：会话文件页入口与条数一致
场景：给定会话 S 有 2 个 artifact 与 1 个 upload；当用户点击会话右栏「文件」标签进入文件页；那么抽屉内列出 3 行文件，每行文件名与该会话文件一致。

Trigger：会话 S 有 2 个 artifact 与 1 个 upload；用户在会话右栏点击「文件」标签进入文件页，并对照 `GET /api/sessions/S/files` 的返回。

Observe：文件页抽屉内的文件行数与逐行文件名；接口返回的 `ok` 与 `total`；2026-11-22 已裁决入口固定为会话右栏「文件」标签。

Criterion：比较符：等于；数值：3；单位：行；容差：0；阈值来源：产品决策；批准人：需求方。

Script：执行 `scripts/ac/AC-FILE-001-01.mjs` 的 case「主路径」；证据：脚本 JSON 与走查截图。

Owner：自动+人工。

#### AC-FILE-001-02 列表字段完整
场景：给定会话 S 的 3 个文件已在文件页列出；当用户查看列表每行；那么每行显示文件名、大小、类型与时间，列表接口每项含九个字段。

Trigger：会话 S 有 3 个文件并已在文件页列出；检查 `GET /api/sessions/S/files` 的每项字段与页面每行文本。

Observe：接口每项的 id、kind、name、mime、size、createdAt、source、previewUrl、downloadUrl 九个字段；页面每行的大小文本与时间文本，大小按 B、KB、MB 与一位小数格式化，容差 0.1；缺任一字段即失败。

Criterion：比较符：等于；数值：9；单位：字段；容差：0；阈值来源：产品决策；批准人：需求方。

Script：执行 `scripts/ac/AC-FILE-001-02.mjs` 的 case「主路径」；证据：脚本 JSON 与截图。

Owner：自动+人工。

#### AC-FILE-001-03 空态
场景：给定会话 S0 没有任何文件；当用户打开该会话的文件页；那么显示空态文案，文件行数为 0，页面不显示总数。

Trigger：会话 S0 无任何文件；用户打开该会话文件页，并读取 `GET /api/sessions/S0/files` 的返回。

Observe：页面空态节点与文案；文件行数；接口返回的 `total` 与 `files`；页面是否显示总数。

Criterion：比较符：等于；数值：0；单位：行；容差：0；阈值来源：产品决策；批准人：需求方。

Script：执行 `scripts/ac/AC-FILE-001-03.mjs` 的 case「主路径」；证据：脚本 JSON 与截图。

Owner：自动+人工。

#### AC-FILE-001-04 加载失败可重试
场景：给定该会话的文件列表请求被置为 500；当用户打开文件页并点击「重试」；那么先出现错误态，点击后该接口的请求计数由 1 变 2。

Trigger：把 `GET /api/sessions/S/files` 的响应置为 500；用户打开文件页并点击「重试」。

Observe：错误态期间的文件行数；点击「重试」前后该接口的请求计数；网络日志记录。

Criterion：比较符：等于；数值：2；单位：次；容差：0；阈值来源：产品决策；批准人：需求方。

Script：执行 `scripts/ac/AC-FILE-001-04.mjs` 的 case「负路径-接口 500」；证据：脚本 JSON 与网络日志。

Owner：自动。

#### AC-FILE-001-05 负路径：非法 kind 被拒
场景：给定会话 S 存在；当发起带 kind=docx 的该会话文件列表请求；那么接口返回 400 并提示「kind 只支持 artifact|upload|workspace」。

Trigger：会话 S 存在；发起 `GET /api/sessions/S/files?kind=docx` 请求。

Observe：HTTP 状态码与 `error.message` 原文；前端类型筛选下拉的选项集合。

Criterion：比较符：等于；数值：400；单位：HTTP 状态码；容差：0；阈值来源：产品决策；批准人：需求方。

Script：执行 `scripts/ac/AC-FILE-001-05.mjs` 的 case「负路径-非法 kind」；证据：脚本 JSON。

Owner：自动。

#### AC-FILE-001-06 负路径：会话不存在
场景：给定会话 id `nope` 不存在；当发起该会话的文件列表请求；那么接口返回 404 并提示「会话不存在」，页面显示同一文案且不渲染空态。

Trigger：会话 id `nope` 不存在；发起 `GET /api/sessions/nope/files` 请求并打开该会话文件页。

Observe：HTTP 状态码与 `error.message`；页面提示文案；页面是否渲染空态节点。

Criterion：比较符：等于；数值：404；单位：HTTP 状态码；容差：0；阈值来源：产品决策；批准人：需求方。

Script：执行 `scripts/ac/AC-FILE-001-06.mjs` 的 case「负路径-会话不存在」；证据：脚本 JSON 与截图。

Owner：自动+人工。

### 交接与依赖

- 交给设计：文件页入口、列表行、空态与错误态的界面方案与组件状态，输入为需求点 `REQ-F04-001` 与 AC-FILE-001-01 至 AC-FILE-001-06，输出 `specs/changes/CHG-FILE-128/design.md`。
- 交给架构与前端：会话右栏「文件」标签的页面接入与字段展示口径，输入为本次需求点与验收标准，输出 `specs/changes/CHG-FILE-128/frontend.md`。
- 交给测试：六条验收标准的用例矩阵与断言脚本 `scripts/ac/AC-FILE-001-01.mjs` 至 `scripts/ac/AC-FILE-001-06.mjs`，证据形式为脚本 JSON、截图与网络日志。
- 依赖顺序：本 spec 定稿后设计开工，设计定稿后架构写 `tech.md` 与本侧 spec，最后测试写 `test.md`。

## 三、回写长期 spec 方案

### 回写目标章节

- 回写 `specs/contract/product/F04-文件与交付物/INDEX.md` 的「功能点正文 · FP-F04-001」：按本次结论更新目标行为、当前剩余缺口与六条验收标准。
- 回写同一文件的「变更历史」：追加变更号、日期与变更摘要。
- 根 `specs/contract/product/INDEX.md` 的分类清单本次无变化，保持原样。

### 新增与变更的需求点

- 新增需求点 `REQ-F04-001`，对应既有功能点 `FP-F04-001`，六条验收标准 AC-FILE-001-01 至 AC-FILE-001-06 全部挂在该需求点下。
- 功能点 `FP-F04-001` 本次变更：目标行为补充前端文件页与四类状态，AC 采用本次六条口径；实现状态与当前剩余缺口按阶段三时的实现与验收证据更新，不预判状态值。
- 本次不新增功能点编号与分类，无需在顶层 `specs/contract/INDEX.md` 注册。

### 回写验收

- 核对 F04 分类 INDEX 的 FP-F04-001 目标行为与六条 AC 与本次 product.md 一致，`REQ-F04-001` 可在需求点清单检索到。
- 核对首部版本由 v1.0 升为 v1.1、最近变更号为 CHG-FILE-128、更新时间为回写当天，变更历史新增一行且三列齐全。
- 回写证据位置：`.tmp/CHG-FILE-128/product-selfcheck.log` 与回写后的 `specs/contract/product/F04-文件与交付物/INDEX.md`。
