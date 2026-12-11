# 变更产品 spec · CHG-FILE-125

| 字段 | 取值 |
|---|---|
| 变更号 | `CHG-FILE-125` |
| 文件类型 | `product` |
| owner 角色 | 产品 |
| 输入文件 | `specs/changes/CHG-FILE-125/requirement.md`、产品角色树入口 `specs/contract/product/INDEX.md` |
| 更新时间 | `2026-12-11` |

## 一、总体方案

### 变更背景与目标

- 变更背景：`PRD-FILE-001` 列为 P0、实现状态 `partial`，后端聚合与分页已经存在，会话右栏没有文件页入口，用户在会话内看不到产物、上传与工作区文件；长期 spec 的六条 AC 已改写为可判定，域级证据仍缺。
- 变更目标：会话右栏出现「文件」标签入口，进入后按产物、上传、工作区三类列出该会话文件，列表条数与字段可核对，空态、失败重试、非法分类与会话不存在四种情况都有固定结果，六条 AC 全部有判定方式。

### 用户可见行为与结果

- 当用户在会话右栏点击「文件」标签时，抽屉内列出该会话的产物、上传与工作区三类文件，文件行数与该会话文件总数一致。
- 每行文件显示文件名、大小、类型与时间，大小按 B、KB、MB 三档格式化并保留 1 位小数。
- 当会话没有任何文件时，文件页显示空态文案，文件行数为 0，不显示会话文件总数。
- 当文件列表加载失败时，文件页显示错误态并提供「重试」入口；当用户点击「重试」时，文件页重新加载列表。
- 当用户在分类下拉中选择「全部」、产物、上传或工作区时，列表只显示所选分类的文件。
- 当用户打开不存在的会话文件页时，文件页显示「会话不存在」，不显示空态。
- 分类下拉不提供「全部」、产物、上传、工作区之外的选项。
- 与现状的差异：此前会话内没有查看文件的入口，变更后入口固定在会话右栏「文件」标签，三类文件在同一页呈现。

### 范围与非目标

- 本次范围：会话右栏「文件」标签入口、三类文件聚合列表、每行字段展示、分类下拉、空态、失败与重试、非法分类和会话不存在两类请求的结果。
- 非目标：本次不做上传入口与上传流程，因为它属于 `FP-F04-002` 的范围，本次只读取已经存在的上传记录。
- 非目标：本次不做预览与下载的分类型渲染，因为它属于 `FP-F04-004` 的范围。
- 非目标：本次不做工作台交付物列表与卡片，因为它属于 `FP-F04-003` 的范围。
- 非目标：本次不做文件生成，PDF、Office 与图片的生成属于 `FP-F04-006` 的范围。

### 约束与依赖

- 接口契约：`GET /api/sessions/S/files` 返回 `ok=true`、`total` 与 `files` 数组，每项含 `id`、`kind`、`name`、`mime`、`size`、`createdAt`、`source`、`previewUrl`、`downloadUrl` 九个字段；来源为 `specs/changes/CHG-FILE-125/requirement.md` 的 `AC-FILE-001-02`，本 spec 下文把这份文件简称需求文档。
- 分类取值：只允许 `artifact`、`upload`、`workspace` 三类，非法值返回 HTTP 400 与「kind 只支持 artifact|upload|workspace」；来源同上 `AC-FILE-001-05`。
- 分类下拉：选项集合固定为「全部」、产物、上传、工作区四类；需求文档 `AC-FILE-001-05` 允许含「全部」与不含「全部」两种形态，本次选定含「全部」的一种。
- 会话不存在：返回 HTTP 404 与「会话不存在」；来源同上 `AC-FILE-001-06`。
- 入口位置：固定在会话右栏「文件」标签，2026-11-22 已由需求方裁决；来源同上 `AC-FILE-001-01`。
- 工作区文件：`kind=workspace` 没有样例数据，无样例、不补造，列表行为按接口字段判定。
- 依赖：本变更依赖 `FP-F04-001` 已经存在的后端聚合接口，该功能点实现状态为 `partial`；依赖产品角色树入口 `specs/contract/product/INDEX.md` 与 F04 分类 INDEX 的功能点定义。

### 待确认

- 无

## 二、需求点与验收标准

### 需求点清单

| 需求点编号 | 描述 | 优先级 | 验收标准 |
|---|---|---|---|
| REQ-F04-001 | 会话右栏「文件」标签内按产物、上传、工作区三类列出会话文件；列出行数、字段、空态、失败重试与两类非法请求的结果。 | P0 | AC-FILE-001-01、AC-FILE-001-02、AC-FILE-001-03、AC-FILE-001-04、AC-FILE-001-05、AC-FILE-001-06 |

#### AC-FILE-001-01 主路径：会话文件页入口与条数一致

场景：给定会话 S 有 2 个 artifact 与 1 个 upload；当用户在会话右栏点击「文件」标签；那么抽屉内列出 3 行文件。

- Trigger：前置为会话 S 有 2 个 artifact 与 1 个 upload；动作为在会话右栏点击「文件」标签。
- Observe：入口固定在会话右栏「文件」标签，此项于 2026-11-22 由需求方裁决；`GET /api/sessions/S/files` 返回 `ok=true`、`total=3`；DOM 文件行数等于接口返回的 `files.length`；逐行 `name` 与接口一致。
- Criterion：比较符：=；数值：3；单位：行；容差：0；阈值来源：需求文档 AC-FILE-001-01；批准人：需求方
- Script：命令为 `node scripts/ac/AC-FILE-001-01.mjs` 的 case `主路径`；证据为脚本 JSON 与走查截图，落 `.tmp/CHG-FILE-125/evidence/AC-FILE-001-01/`。
- Owner：自动+人工

#### AC-FILE-001-02 列表字段完整

场景：给定会话 S 的 3 个文件已在文件页列出；当文件页完成一次加载；那么每行显示文件名、大小、类型与时间，接口每项含九个字段。

- Trigger：前置为会话 S 的 3 个文件已在文件页列出；动作为读取接口返回与列表每一行。
- Observe：接口每项含 `id`、`kind`、`name`、`mime`、`size`、`createdAt`、`source`、`previewUrl`、`downloadUrl` 九个字段；DOM 每行文本含格式化后的大小与时间；大小按 B、KB、MB 三档保留 1 位小数，容差 0.1；缺任一字段即 fail。
- Criterion：比较符：=；数值：9；单位：个字段；容差：0；阈值来源：需求文档 AC-FILE-001-02；批准人：需求方
- Script：命令为 `node scripts/ac/AC-FILE-001-02.mjs` 的 case `主路径`；证据为脚本 JSON 与截图，落 `.tmp/CHG-FILE-125/evidence/AC-FILE-001-02/`。
- Owner：自动+人工

#### AC-FILE-001-03 空态

场景：给定会话 S0 没有任何文件；当用户打开该会话的文件页；那么文件页显示空态文案，文件行数为 0。

- Trigger：前置为会话 S0 没有任何 artifact、upload 与 workspace 文件；动作为打开该会话的文件页。
- Observe：页面显示空态文案；`GET /api/sessions/S0/files` 返回 `total=0`、`files=[]`；DOM 空态节点存在，文件行数为 0，不显示会话文件总数。
- Criterion：比较符：=；数值：0；单位：行；容差：0；阈值来源：需求文档 AC-FILE-001-03；批准人：需求方
- Script：命令为 `node scripts/ac/AC-FILE-001-03.mjs` 的 case `主路径`；证据为脚本 JSON 与截图，落 `.tmp/CHG-FILE-125/evidence/AC-FILE-001-03/`。
- Owner：自动+人工

#### AC-FILE-001-04 加载失败可重试

场景：给定文件列表请求返回 500 且文件页已显示错误态、文件行数为 0；当用户点击「重试」；那么该接口请求计数由 1 变为 2。

- Trigger：前置为文件列表请求返回 500，文件页已显示错误态且文件行数为 0；动作为点击「重试」。
- Observe：错误态提供「重试」入口；点击后该接口请求计数由 1 变为 2，错误态期间文件行数为 0。
- Criterion：比较符：=；数值：2；单位：次；容差：0；阈值来源：需求文档 AC-FILE-001-04；批准人：需求方
- Script：命令为 `node scripts/ac/AC-FILE-001-04.mjs` 的 case `负路径-接口 500`；证据为脚本 JSON 与网络日志，落 `.tmp/CHG-FILE-125/evidence/AC-FILE-001-04/`。
- Owner：自动

#### AC-FILE-001-05 负路径：非法 kind 被拒

场景：给定会话 S 存在且文件页分类下拉已渲染；当系统收到一次 `kind=docx` 的文件列表请求；那么系统返回 HTTP 400 且下拉不含 docx 选项。

- Trigger：前置为会话 S 存在且文件页分类下拉已渲染；动作为发起一次 `GET /api/sessions/S/files?kind=docx` 请求。
- Observe：接口返回 HTTP 400，`error.message` 精确等于「kind 只支持 artifact|upload|workspace」；前端分类下拉的选项集合为「全部」、产物、上传、工作区四类，不含 docx。
- Criterion：比较符：=；数值：400；单位：HTTP 状态码；容差：0；阈值来源：需求文档 AC-FILE-001-05；批准人：需求方
- Script：命令为 `node scripts/ac/AC-FILE-001-05.mjs` 的 case `负路径-非法 kind`；证据为脚本 JSON，落 `.tmp/CHG-FILE-125/evidence/AC-FILE-001-05/`。
- Owner：自动

#### AC-FILE-001-06 负路径：会话不存在

场景：给定会话 id `nope` 不存在；当用户打开该会话的文件页；那么接口返回 HTTP 404 且页面显示「会话不存在」、不渲染空态。

- Trigger：前置为会话 id `nope` 不存在；动作为打开该会话的文件页。
- Observe：`GET /api/sessions/nope/files` 返回 HTTP 404，`error.message` 等于「会话不存在」；页面显示同一文案，不渲染空态。
- Criterion：比较符：=；数值：404；单位：HTTP 状态码；容差：0；阈值来源：需求文档 AC-FILE-001-06；批准人：需求方
- Script：命令为 `node scripts/ac/AC-FILE-001-06.mjs` 的 case `负路径-会话不存在`；证据为脚本 JSON 与截图，落 `.tmp/CHG-FILE-125/evidence/AC-FILE-001-06/`。
- Owner：自动+人工

### 交接与依赖

- 交给设计：产品定稿后由设计写 `design.md`，确定文件页入口的界面位置、抽屉布局，以及空态、错误态、加载态的呈现。
- 交给架构：技术视角据六条 AC 确定接口契约与前端实现方案，字段清单与错误文案沿用本 spec 与需求文档。
- 交给测试：测试在 `test.md` 用例矩阵登记 `AC-FILE-001-01` 至 `AC-FILE-001-06` 的用例与证据路径。
- 依赖与顺序：产品 spec 定稿后交设计，设计 spec 定稿后写 `tech.md` 与前后端 spec，最后写 `test.md`。

## 三、回写长期 spec 方案

### 回写目标章节

- `specs/contract/product/F04-文件与交付物/INDEX.md` 的「功能点清单」表：`FP-F04-001` 行的摘要改为本次定稿的会话右栏「文件」标签入口与三类聚合描述。
- 同一文件的「功能点正文」：`FP-F04-001 会话文件聚合与列表` 的目标行为补入会话右栏「文件」标签入口；六条 AC 与本次 product.md 对齐后保留编号；实现状态与当前剩余缺口按验收结论更新。
- 同一文件首部：版本 `v1.0` 改为 `v1.1`，最近变更号写 `CHG-FILE-125`，更新时间写回写当天；变更历史追加一行，三列为变更号、日期与变更摘要。
- `specs/contract/product/INDEX.md`：F04 行保持 6 个功能点；版本 `v1.0` 改为 `v1.1`，最近变更号写 `CHG-FILE-125`，更新时间写回写当天；变更历史追加 `CHG-FILE-125` 一行。

### 新增与变更的需求点

- 新增需求点 `REQ-F04-001`，映射功能点 `FP-F04-001`，挂 `AC-FILE-001-01` 至 `AC-FILE-001-06` 六条验收标准。
- 本次不新增功能点，沿用 `FP-F04-001`，不需要在顶层 `specs/contract/INDEX.md` 注册新编号。
- 本次没有变更既有需求点，六条 AC 编号沿用需求文档。

### 回写验收

- 核对 `specs/contract/product/F04-文件与交付物/INDEX.md` 中 `FP-F04-001` 正文的六条 AC 编号与本次 product.md 一致。
- 核对 F04 分类 INDEX 首部的版本 `v1.1`、最近变更号 `CHG-FILE-125`、更新时间与变更历史末行一致。
- 核对 `specs/contract/product/INDEX.md` 变更历史含 `CHG-FILE-125`，F04 行的功能点数仍为 6。
- 证据位置：回写后的 `specs/contract/product/F04-文件与交付物/INDEX.md` 与 `specs/contract/product/INDEX.md`。
