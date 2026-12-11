# 变更产品 spec · CHG-FILE-111

| 字段 | 取值 |
|---|---|
| 变更号 | `CHG-FILE-111` |
| 文件类型 | `product` |
| owner 角色 | 产品 |
| 输入文件 | `specs/changes/CHG-FILE-111/requirement.md`、产品角色树入口 `specs/contract/product/INDEX.md`、分类入口 `specs/contract/product/F04-文件与交付物/INDEX.md` |
| 更新时间 | `2026-12-11` |

## 一、总体方案

### 变更背景与目标

- 变更背景：后端已提供会话文件聚合与三类文件分页，前端没有文件页入口，用户在会话里看不到该会话的产物、上传与工作区文件，域级证据仍为 missing。
- 变更目标：会话右栏出现「文件」标签，打开后按 artifact、upload、workspace 三类列出文件，验收标准覆盖入口条数、字段完整、空态、失败重试与两类拒绝路径，六条都可判定。

### 用户可见行为与结果

- 当用户在会话右栏点击「文件」标签时，系统展开该会话的文件页抽屉，列出接口返回的全部文件，行数与返回条数一致。
- 系统在同一列表里聚合会话产物（artifact）、用户上传（upload）与会话工作区文件（workspace）三类，三类共列一张列表，不把三类之外的条目混入。
- 文件页每一行显示文件名、大小、类型与创建时间四项，大小按 B、KB、MB 换算并保留一位小数。
- 会话没有任何文件时，文件页显示空态文案，文件行数为 0，不显示按估算或缓存推算的总数。
- 当文件列表请求返回 500 时，文件页显示错误态并提供「重试」按钮，点击后重新发起同一请求。
- 当请求的类别值不是 artifact、upload、workspace 之一时，系统返回 400，提示「kind 只支持 artifact|upload|workspace」，文件页的筛选项只出现这三类或三类加「全部」。
- 当会话不存在时，系统返回 404，提示「会话不存在」，文件页显示同一文案，不渲染空态。
- 与现状的差异：变更前只有接口能力，用户没有入口查看会话文件；变更后可在会话右栏「文件」标签内查看、按类别筛选与失败重试，两类非法请求都有明确提示。

### 范围与非目标

- 本次范围：会话右栏「文件」标签入口、三类文件聚合列表、九个字段与大小时间呈现、空态、加载失败与重试，以及非法 kind 与会话不存在两条拒绝路径。
- 非目标：本次变更不包含上传入口、分类型预览渲染与下载文件名规约，这三类行为已登记在长期 spec 的 FP-F04-002、FP-F04-003、FP-F04-004，不在 REQ-F04-001 下验收。
- 非目标：本次变更不改动文件列表的排序与分页口径，验收只核对行数、逐行名称与接口返回一致，不引入第二套顺序。

### 约束与依赖

- 约束：六条验收标准沿用需求文档 AC-FILE-001-01 至 AC-FILE-001-06 的编号与取值，来源 `specs/changes/CHG-FILE-111/requirement.md`。
- 约束：文件页入口固定在会话右栏「文件」标签，来源需求文档 AC-FILE-001-01 的 2026-11-22 裁决。
- 约束：kind 只接受 artifact、upload、workspace 三值，拒绝文案固定为「kind 只支持 artifact|upload|workspace」；筛选项按需求文档允许「三类」或「三类加全部」两种形态，两者都满足 AC-FILE-001-05，不是开放项。
- 数据规则：artifact 指任务产物，upload 指用户上传附件，workspace 指会话工作区文件；三类同列一张列表，接口未返回的类别不补造条目；需求文档只给出 2 个 artifact 与 1 个 upload 的样例，workspace 类没有给定样例，按接口实际返回条目与空态核对。
- 依赖：三类聚合接口 `GET /api/sessions/{sessionId}/files` 已由既有后端提供，返回 `ok`、`total` 与 `files`，本次以其现有结构为验收前提。
- 依赖：AC-FILE-001-01 与 AC-FILE-001-02 的 3 个文件由测试造数提供，不依赖真实用户数据。

### 待确认

- 无。

## 二、需求点与验收标准

### 需求点清单

| 需求点编号 | 描述 | 优先级 | 验收标准 |
|---|---|---|---|
| `REQ-F04-001` | 用户在会话右栏「文件」标签内查看该会话的 artifact、upload、workspace 三类文件及字段，空态、加载失败重试与两类非法请求都有明确结果。 | P0 | `AC-FILE-001-01` 主路径：入口与条数一致<br>`AC-FILE-001-02` 列表字段完整<br>`AC-FILE-001-03` 空态<br>`AC-FILE-001-04` 加载失败可重试<br>`AC-FILE-001-05` 负路径：非法 kind 被拒<br>`AC-FILE-001-06` 负路径：会话不存在 |

#### AC-FILE-001-01 主路径：会话文件页入口与条数一致

场景：给定会话 S 有 2 个 artifact 与 1 个 upload；当用户在会话右栏点击「文件」标签打开文件页；那么抽屉内列出 3 行文件，接口返回 ok=true、total=3，文件行数等于 files 数组长度，逐行 name 与接口一致。

- Trigger：给定会话 S 的 2 个 artifact 与 1 个 upload 已入库；当在会话右栏点击「文件」标签。
- Observe：抽屉内文件行数与每行文件名；`GET /api/sessions/S/files` 返回的 `ok`、`total`、`files` 长度与逐项 `name`。
- Criterion：比较符 `=`，数值 `3`，单位「条（接口）与行（页面）」，容差 `0`，阈值来源 `specs/changes/CHG-FILE-111/requirement.md` 的 AC-FILE-001-01 与 2026-11-22 需求方裁决，批准人 `需求方`。
- Script：运行 `node scripts/ac/AC-FILE-001-01.mjs` 的 case `主路径`，证据为脚本输出的 JSON 与走查截图，落地路径由测试在 `test.md` 用例矩阵登记。
- Owner：自动与人工。

#### AC-FILE-001-02 列表字段完整

场景：给定会话 S 有 2 个 artifact 与 1 个 upload；当读取该会话的文件列表；那么接口每条含 id、kind、name、mime、size、createdAt、source、previewUrl、downloadUrl 九个字段，页面每行显示文件名、大小、类型与时间，大小保留一位小数。

- Trigger：给定同一批 3 个文件；当打开文件页并读取列表。
- Observe：接口每项的字段集合；页面每行文本中的文件名、大小与时间。
- Criterion：比较符 `=`，数值 `9` 与 `1`，单位「个字段」与「位小数」，容差 `0` 与 `0.1`，阈值来源 `specs/changes/CHG-FILE-111/requirement.md` 的 AC-FILE-001-02，批准人 `需求方`。
- Script：运行 `node scripts/ac/AC-FILE-001-02.mjs` 的 case `主路径`，证据为脚本输出的 JSON 与截图。
- Owner：自动与人工。

#### AC-FILE-001-03 空态

场景：给定会话 S0 的 artifact、upload、workspace 三类均为 0 条；当打开该会话的文件页；那么显示空态文案，文件行数为 0，不显示假总数，接口返回 total=0 且 files=[]。

- Trigger：给定会话 S0 没有任何文件；当打开文件页。
- Observe：接口 `total` 与 `files`；页面空态节点与文件行数。
- Criterion：比较符 `=`，数值 `0`，单位「条与行」，容差 `0`，阈值来源 `specs/changes/CHG-FILE-111/requirement.md` 的 AC-FILE-001-03，批准人 `需求方`。
- Script：运行 `node scripts/ac/AC-FILE-001-03.mjs` 的 case `主路径`，证据为脚本输出的 JSON 与截图。
- Owner：自动与人工。

#### AC-FILE-001-04 加载失败可重试

场景：给定 `/api/sessions/S/files` 被置为返回 500；当打开文件页并点击「重试」；那么先出现错误态且文件行数为 0，点击后该接口请求计数由 1 变 2。

- Trigger：给定该接口被置为 500；当打开文件页并点击「重试」。
- Observe：错误态节点、文件行数与接口请求计数。
- Criterion：比较符 `=`，数值 `2`，单位「次请求」，容差 `0`，阈值来源 `specs/changes/CHG-FILE-111/requirement.md` 的 AC-FILE-001-04，批准人 `需求方`。
- Script：运行 `node scripts/ac/AC-FILE-001-04.mjs` 的 case `负路径-接口 500`，证据为脚本输出的 JSON 与网络日志。
- Owner：自动。

#### AC-FILE-001-05 负路径：非法 kind 被拒

场景：给定会话 S 存在；当请求 `GET /api/sessions/S/files?kind=docx`；那么返回 400，error.message 精确等于「kind 只支持 artifact|upload|workspace」，页面筛选项不出现 docx。

- Trigger：给定会话 S 存在；当以 `kind=docx` 请求该会话文件列表。
- Observe：HTTP 状态码与 `error.message`；页面筛选项集合。
- Criterion：比较符 `=`，数值 `400` 与 `3` 或 `4`，单位「HTTP 状态码」与「个选项」，容差 `0`，阈值来源 `specs/changes/CHG-FILE-111/requirement.md` 的 AC-FILE-001-05，批准人 `需求方`。
- Script：运行 `node scripts/ac/AC-FILE-001-05.mjs` 的 case `负路径-非法 kind`，证据为脚本输出的 JSON。
- Owner：自动。

#### AC-FILE-001-06 负路径：会话不存在

场景：给定会话 id nope 不存在；当请求 `GET /api/sessions/nope/files`；那么返回 404，error.message 等于「会话不存在」，页面显示同一文案且不渲染空态。

- Trigger：给定会话 id `nope` 不存在；当请求该会话的文件列表。
- Observe：HTTP 状态码与 `error.message`；页面提示文案与空态节点。
- Criterion：比较符 `=`，数值 `404`，单位「HTTP 状态码」，容差 `0`，阈值来源 `specs/changes/CHG-FILE-111/requirement.md` 的 AC-FILE-001-06，批准人 `需求方`。
- Script：运行 `node scripts/ac/AC-FILE-001-06.mjs` 的 case `负路径-会话不存在`，证据为脚本输出的 JSON 与截图。
- Owner：自动与人工。

### 交接与依赖

- 交给设计：按 `REQ-F04-001` 与六条 AC 的可见结果写 `design.md` 的入口、列表、空态、错误态与筛选项方案，引用 AC 编号，不复制验收标准正文。
- 交给架构：按既有 `GET /api/sessions/{sessionId}/files` 结构与两条拒绝文案在 `tech.md`、`backend.md` 落实现状说明，不改写本文件定义的取值。
- 交给测试：六条 AC 各配一个场景，测试按场景写 `scripts/ac/AC-FILE-001-01.mjs` 至 `AC-FILE-001-06.mjs`，并在 `test.md` 用例矩阵登记。
- 顺序：设计等本文件定稿后开工，架构等 `design.md` 定稿后写 `tech.md`，测试等 `tech.md` 与涉及侧 spec 定稿后写 `test.md`。

## 三、回写长期 spec 方案

### 回写目标章节

- 回写 `specs/contract/product/F04-文件与交付物/INDEX.md` 的「功能点清单」中 `FP-F04-001` 行：名称与摘要按 `REQ-F04-001` 收拢，功能点数量仍为 6。
- 回写同一文件「功能点正文」的 `FP-F04-001` 小节：实现状态、当前剩余缺口、目标行为与六条 AC，AC 编号与文案与需求文档一致。
- 回写同一文件首部：版本由 v1.0 改为 v1.1，最近变更号改为 `CHG-FILE-111`，更新时间改为 `2026-12-11`，「变更历史」追加一行。
- 回写 `specs/contract/product/INDEX.md` 首部与「变更历史」：版本由 v1.0 改为 v1.1，最近变更号与时间同上，「变更历史」追加一行；「分类清单」F04 行仍为 6 个功能点。

### 新增与变更的需求点

- 新增需求点 `REQ-F04-001`，映射到功能点 `FP-F04-001`；本次不新增功能点编号，`specs/contract/INDEX.md` 无需注册新条目。
- 变更功能点 `FP-F04-001` 的当前剩余缺口：前端无文件页入口一条在本次验收通过后删除，其余缺口按证据结果保留或删除，实现状态按证据结果更新。
- 六条 AC 与长期 spec 现有文案一致，本轮不改写；`AC-FILE-001-01` 至 `AC-FILE-001-06` 编号保留。

### 回写验收

- 核对 `FP-F04-001` 的 AC 编号、条数与文案与 `specs/changes/CHG-FILE-111/requirement.md` 完全一致，六条无缺。
- 核对分类 INDEX 与角色 INDEX 的版本、最近变更号、更新时间同值，变更历史各有一行 `CHG-FILE-111`。
- 核对回写后长期 spec 不保留本次已覆盖的过期缺口描述，角色 INDEX 分类清单 F04 功能点数与分类 INDEX 一致。
- 证据位置：阶段三回写后的 `specs/contract/product/F04-文件与交付物/INDEX.md` 与 `specs/contract/product/INDEX.md` 的文件首部及变更历史。
