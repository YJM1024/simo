# 变更产品 spec · CHG-FILE-149

| 字段 | 取值 |
|---|---|
| 变更号 | `CHG-FILE-149` |
| 文件类型 | `product` |
| owner 角色 | 产品 |
| 输入文件 | `specs/changes/CHG-FILE-149/requirement.md`、产品角色树入口 `specs/contract/product/INDEX.md`、分类 `specs/contract/product/F04-文件与交付物/INDEX.md` |
| 更新时间 | `2026-12-11` |

## 一、总体方案

### 变更背景与目标

- 后端已提供会话文件的聚合与分页能力，会话右栏没有「文件」标签，用户无法在会话内查看该会话的产物、上传与工作区文件，六条 AC 缺少域级证据。
- 会话右栏出现「文件」标签，文件页列出三类文件并显示九个字段，空态、失败重试、非法 kind 与会话不存在都有明确结果，六条 AC 各有可复核证据。

### 用户可见行为与结果

- 当用户点击会话右栏的「文件」标签时，系统打开文件页并列出该会话的产物、上传与工作区三类文件。
- 文件页列表显示时，每行给出文件名、大小、类型与时间，大小按字节、千字节、兆字节三档换算并保留一位小数。
- 当会话没有任何文件时，系统显示空态文案，文件行数为零且不显示总数。
- 当文件列表请求失败时，系统显示错误态且不显示文件行，用户点击「重试」后系统重新发起一次请求。
- 当筛选条件取到三类以外的值时，系统拒绝该请求并提示只支持三类取值，界面不提供该类取值。
- 当会话不存在时，系统提示会话不存在，界面显示同一文案且不显示空态。
- 与现状的差异：现状会话右栏没有「文件」标签，用户只能在会话之外找文件；变更后从右栏进入文件页就能看到该会话的三类文件与完整字段。

### 范围与非目标

- 本次范围：补齐会话右栏的「文件」标签与文件页，聚合展示 artifact、upload、workspace 三类文件并显示九个字段，落地空态、加载失败重试、非法 kind 与会话不存在四类结果，并补齐六条 AC 的域级验收证据。
- 非目标：本次不做上传与附件、交付物卡片与列表、预览与下载、工作区目录隔离、文件生成五项，也不做文件页内点开文件的预览内容；原因：这五项由 FP-F04-002 至 FP-F04-006 承载，本变更只收口 PRD-FILE-001。

### 约束与依赖

- 约束：需求文档 `specs/changes/CHG-FILE-149/requirement.md` 的 PRD-FILE-001 与六条 AC 是唯一需求来源，本次不改写 AC 口径，不新增 AC。
- 约束：需求文档允许 kind 筛选下拉为「三类取值」或「三类加全部」两种形态，本次选定为「全部、artifact、upload、workspace」共 4 项。
- 依赖：会话文件的聚合与分页后端能力已存在，本变更不新增接口，接口路径、九个字段与三条错误文案以需求文档 AC 为准。
- 依赖：六条 AC 的断言脚本 `scripts/ac/AC-FILE-001-01.mjs` 至 `scripts/ac/AC-FILE-001-06.mjs`，以及走查截图与网络日志，作为验收证据。
- workspace 类文件没有样例数据，本次无样例、不补造，验收按与 artifact、upload 相同的接口与字段集核对。

### 待确认

- 无，本次变更没有需要确认人回答的未定事项。

## 二、需求点与验收标准

### 需求点清单

| 需求点编号 | 描述 | 优先级 | 验收标准 |
|---|---|---|---|
| `REQ-F04-001` | 用户在会话右栏进入文件页，页内列出该会话的产物、上传与工作区文件并显示九个字段；空态、加载失败可重试、非法 kind 与会话不存在都被明确拒绝。 | P0 | `AC-FILE-001-01` 入口与条数一致；`AC-FILE-001-02` 列表字段完整；`AC-FILE-001-03` 空态；`AC-FILE-001-04` 加载失败可重试；`AC-FILE-001-05` 非法 kind 被拒；`AC-FILE-001-06` 会话不存在被拒 |

#### AC-FILE-001-01 主路径：会话文件页入口与条数一致

场景：给定会话 S 有 2 个 artifact 与 1 个 upload；当用户在会话右栏点击「文件」标签进入文件页；那么抽屉内出现 3 行文件，入口固定在会话右栏「文件」标签，接口返回 ok=true 与 total=3，逐行名称与接口 files 一致。

- Trigger：会话 S 有 2 个 artifact 与 1 个 upload，用户点击会话右栏的「文件」标签。
- Observe：抽屉内 3 行文件；接口返回 ok=true、total=3；界面文件行数等于 files 长度；逐行 name 与接口一致；入口固定在会话右栏「文件」标签，2026-11-22 已裁决。
- Criterion：比较符：等于；数值：3；单位：行；容差：0 行；阈值来源：需求文档 `specs/changes/CHG-FILE-149/requirement.md` 的 AC-FILE-001-01；批准人：需求方
- Script：执行 `scripts/ac/AC-FILE-001-01.mjs` 的 case「主路径」，证据为脚本 JSON 与走查截图。
- Owner：自动+人工

#### AC-FILE-001-02 列表字段完整

场景：给定会话 S 有 3 个文件且用户已打开文件页；当用户读取文件列表；那么每行显示文件名、大小、类型与时间，接口每一项含九个字段。

- Trigger：会话 S 有 3 个文件，用户打开文件页。
- Observe：接口每项含 id、kind、name、mime、size、createdAt、source、previewUrl、downloadUrl 九个字段；每行文本含按字节、千字节、兆字节换算并保留一位小数的大小与时间；缺任一字段即失败。
- Criterion：比较符：等于；数值：9；单位：个字段；容差：0 个字段；阈值来源：需求文档 `specs/changes/CHG-FILE-149/requirement.md` 的 AC-FILE-001-02；批准人：需求方
- Script：执行 `scripts/ac/AC-FILE-001-02.mjs` 的 case「主路径」，证据为脚本 JSON 与截图。
- Owner：自动+人工

#### AC-FILE-001-03 空态

场景：给定会话 S0 没有任何文件；当用户打开文件页；那么界面显示空态文案，文件行数为 0，接口返回 total=0 与空数组，不显示假总数。

- Trigger：会话 S0 没有任何文件，用户打开文件页。
- Observe：接口 total=0、files=[]；空态节点存在；文件行数为 0；界面不显示非零总数。
- Criterion：比较符：等于；数值：0；单位：行；容差：0 行；阈值来源：需求文档 `specs/changes/CHG-FILE-149/requirement.md` 的 AC-FILE-001-03；批准人：需求方
- Script：执行 `scripts/ac/AC-FILE-001-03.mjs` 的 case「主路径」，证据为脚本 JSON 与截图。
- Owner：自动+人工

#### AC-FILE-001-04 加载失败可重试

场景：给定文件列表请求被置为 500；当用户打开文件页并点击「重试」；那么先出现错误态，错误态期间文件行数为 0，点击后该请求计数由 1 变为 2。

- Trigger：文件列表请求返回 500，用户打开文件页并点击「重试」。
- Observe：错误态出现；错误态期间文件行数为 0；网络日志显示该接口请求计数由 1 变为 2。
- Criterion：比较符：等于；数值：2；单位：次；容差：0 次；阈值来源：需求文档 `specs/changes/CHG-FILE-149/requirement.md` 的 AC-FILE-001-04；批准人：需求方
- Script：执行 `scripts/ac/AC-FILE-001-04.mjs` 的 case「负路径-接口 500」，证据为脚本 JSON 与网络日志。
- Owner：自动

#### AC-FILE-001-05 负路径：非法 kind 被拒

场景：给定筛选参数取三类以外的值；当请求方发起 kind=docx 的文件列表请求；那么请求返回 400 与固定文案，界面下拉不提供 docx。

- Trigger：无前置数据，请求文件列表时携带 kind=docx。
- Observe：返回 400；error.message 精确为「kind 只支持 artifact|upload|workspace」；界面 kind 下拉选项为「全部、artifact、upload、workspace」4 项，不出现 docx。
- Criterion：比较符：等于；数值：400；单位：HTTP 状态码；容差：0；阈值来源：需求文档 `specs/changes/CHG-FILE-149/requirement.md` 的 AC-FILE-001-05；批准人：需求方
- Script：执行 `scripts/ac/AC-FILE-001-05.mjs` 的 case「负路径-非法 kind」，证据为脚本 JSON。
- Owner：自动

#### AC-FILE-001-06 负路径：会话不存在

场景：给定会话 id 为 nope 且不存在；当请求方发起该会话的文件列表请求；那么返回 404 与会话不存在文案，界面显示同文案且不渲染空态。

- Trigger：会话 id nope 不存在，请求该会话的文件列表。
- Observe：返回 404；error.message 精确为「会话不存在」；界面显示同一文案；界面不渲染空态节点。
- Criterion：比较符：等于；数值：404；单位：HTTP 状态码；容差：0；阈值来源：需求文档 `specs/changes/CHG-FILE-149/requirement.md` 的 AC-FILE-001-06；批准人：需求方
- Script：执行 `scripts/ac/AC-FILE-001-06.mjs` 的 case「负路径-会话不存在」，证据为脚本 JSON 与截图。
- Owner：自动+人工

### 交接与依赖

- 交接设计：按 REQ-F04-001 与六条 AC 写 `design.md`，定义文件页入口、抽屉与列表的交互与状态呈现，验收口径不变。
- 交接架构：按六条 AC 中的接口路径、九个字段与三条错误文案写 `tech.md` 与涉及侧 spec，本 spec 不另定义接口契约。
- 交接测试：按六条 AC 的场景与断言写 `test.md` 用例矩阵，用例编号连续并映射六个断言脚本。
- 依赖与顺序：本 spec 定稿后设计开工，设计与架构定稿后测试开工。

## 三、回写长期 spec 方案

### 回写目标章节

- 回写 `specs/contract/product/F04-文件与交付物/INDEX.md` 的「功能点正文 · FP-F04-001 会话文件聚合与列表」一节，按阶段一验收结论更新实现状态、当前剩余缺口与 AC。
- 回写入口 `specs/contract/product/INDEX.md` 与分类 INDEX 的首部版本、最近变更号、更新时间，并在两份文件的「变更历史」各追加一行。

### 新增与变更的需求点

- 新增需求点 `REQ-F04-001`，映射到既有功能点 `FP-F04-001`；本次不新增功能点，顶层 `specs/contract/INDEX.md` 不新增注册。
- 变更需求点无，六条 AC 沿用 `AC-FILE-001-01` 至 `AC-FILE-001-06`，编号与需求文档一致。

### 回写验收

- 核对 `REQ-F04-001` 与 `FP-F04-001` 编号对应、六条 AC 编号连续且与需求文档一致、场景条数为 6。
- 核对两份 INDEX 的版本次版本位加一、最近变更号为 `CHG-FILE-149`、更新时间取回写当天、变更历史各有一行。
- 证据位置为 `specs/changes/CHG-FILE-149/product.md` 与 `.tmp/CHG-FILE-149/product-selfcheck.log`。
