# 文件与交付物（`F04`）

| 字段 | 取值 |
|---|---|
| 对象 | `F04` |
| 文件类型 | `分类 INDEX` |
| owner 角色 | 设计 |
| 版本 | `v1.3` |
| 最近变更号 | `DIRECT-20261212` |
| 更新时间 | `2026-12-12` |

## 本层范围

本层覆盖 `PRD-FILE-001` 至 `PRD-FILE-006` 对应的 6 个功能点，编号与产品、前端、后端、测试四个角色树一致。`FP-F04-001` 的设计口径来自 `CHG-FILE-145` 至 `CHG-FILE-162` 共 18 份变更 `design.md`，这 18 份都只写会话右栏的文件页，是本域唯一有设计迭代的功能点；其余 5 个功能点没有设计变更，逐点写设计归属、已有材料与缺口。长期树只保留当前有效结论与尚未裁定的分歧，逐轮讨论、试错、被否决的取值与证据路径留在变更 spec。

另登记一个跨分类功能点 `FP-F04-007` 组件库与组件画廊。设计树的分类代码与产品、前端、后端、测试树共用，没有独立的通用分类，该点因此按现有编号规则接在 `FP-F04-006` 之后；它的内容约束所有界面的组件与画廊，不属文件域界面，产品树没有对应的产品功能点，只在设计树登记。

每个功能点先写设计目标，再按页面与入口、组件与状态、几何与视觉规则、令牌引用、可访问性结论、错误与权限表现六项写，末行给变更时的引用范围。令牌、断点、对比度阈值、目标尺寸下限与组件八态只写引用位置，不抄数值。

## 功能点清单

| 编号 | 名称 | 概要 |
|---|---|---|
| `FP-F04-001` | 会话文件聚合与列表 | 右栏第 4 标签的文件页：只读两行列表、类型筛选、加载、空、错误、会话不存在四类结果；18 份变更的设计迭代集中在此。 |
| `FP-F04-002` | 上传与附件 | 上传入口未设计，附件只以「上传」类别出现在文件页；上传失败属接口与后端验收。 |
| `FP-F04-003` | 交付物卡片与列表 | 卡片与列表归 P3 工作台和右栏「交付物」标签，文件页不承载；本域无设计材料。 |
| `FP-F04-004` | 预览与下载 | 文件页行只读、不提供入口；产品要求的分类型预览与下载未进入设计，跨角色冲突待裁。 |
| `FP-F04-005` | 工作区目录与输出隔离 | 纯后端与存储规则，界面只有「工作区文件」类别与越界读取的错误出口。 |
| `FP-F04-006` | 文件生成（PDF/Office/图片） | 无界面流程，生成结果以产物进入文件页与交付物列表；生成中与失败无设计。 |
| `FP-F04-007` | 组件库与组件画廊 | 组件先登记、页面只组合、画廊是唯一视觉来源；画廊路径 `frontend/gallery.html` 与更新时机。 |

## 功能点概要

以下各节的来源行号按对应变更 `design.md` 的行号计，跨文件引用另注路径。

### FP-F04-001 会话文件聚合与列表

设计目标：用户在会话右栏打开「文件」后一次看到该会话的产物、上传与工作区文件，行数与接口 `files` 长度一致，空、加载、错误与会话不存在各有独立可见面，文件行保持只读。来源：`specs/changes/CHG-FILE-162/design.md:23-31`、`CHG-FILE-145/design.md:36`、`CHG-FILE-160/design.md:22-25`。

- 页面与入口：文件页是会话右栏的「文件」标签页，不单独占路由，不新增弹窗与跳转入口。入口固定在右栏图标条第 4 项，排在概览、任务、交付物之后，可访问名称为「文件」。窄屏档右栏整体不渲染，该档没有入口，档位与折叠形态见 `FP-F01-008`，本域不新增窄屏替代入口。右栏壳为图标条加内容区，展开形态沿用 `FP-F01-009`，本域不改壳宽。来源：`CHG-FILE-162/design.md:34-36`、`CHG-FILE-161/design.md:30-32`、`CHG-FILE-157/design.md:35-45`、`specs/contract/design/F01-会话与消息/INDEX.md:78-88`。
- 组件与状态：页面由右栏的 `files` 变体承载，新建一个只读文件行，空态、错误态、加载态、骨架、按钮与类型下拉复用既有组件，组件选型按复用、扩展、新建的顺序判断。组件八态与状态转移按 `moxian-framework/docs/framework/domains/product-design.md` 第五节执行，逐态写触发条件、可见结果与断言，缺态写不适用与理由。文件行只保留默认态，悬停、聚焦、按下、禁用、空与错误均不适用，加载由骨架行替代；标签项有默认、悬停、聚焦、按下与选中态；页面四类状态同一时刻只渲染一个。来源：`CHG-FILE-162/design.md:56-131`、`CHG-FILE-161/design.md:39-123`、`CHG-FILE-160/design.md:41-164`。
- 几何与视觉规则：内容区单列，不出现横向滚动；行按两行排布，首行文件名单行省略并把完整名放进 `title`，次行是元信息；行间用 1px 分隔线，末行不带分隔线；行与状态块使用最小高度，文本放大时随内容增高。列表行高、字号档、骨架行数与状态块高度在 18 份里有多套取值，长期树不取单一值，见「待裁定」T-01 与 T-10。来源：`CHG-FILE-162/design.md:247-309`、`CHG-FILE-161/design.md:231-317`、`CHG-FILE-155/design.md:34-41`。
- 令牌引用：界面只引用 `frontend/src/styles/tokens.css` 的现有令牌，本域只用三类并只列名不抄值。
  颜色类用 `--paper`、`--surface`、`--surface-2`、`--surface-3`、`--line`、`--line-soft`、`--ink`、`--ink-2`、`--muted`、`--faint`、`--accent`、`--accent-soft`、`--accent-line`、`--danger`、`--danger-soft`；
  字体与字号类用 `--sans`、`--mono`、`--font-10`、`--font-10-5`、`--font-11`、`--font-12`、`--font-13`；
  尺寸与间距类用 `--sp-4`、`--sp-8`、`--sp-12`、`--sp-16`、`--sp-24`、`--size-16`、`--size-20`、`--size-24`、`--size-30`、`--size-32`、`--size-40`、`--size-48`、`--size-56`、`--size-96`、`--size-120`、`--r-4`、`--r-6`、`--r-8`、`--r-10`、`--rail`、`--rail-strip`、`--rail-task-panel`、`--focus`、`--shadow-float`、`--shadow-pop`。
  不新增、不改值、不改作用域、不废弃，因此不产出 `token-change.md`；未登记为令牌的几何值留在变更几何表，不在页面里新造令牌。来源：`frontend/src/styles/tokens.css`、`CHG-FILE-162/design.md:184-224`、`CHG-FILE-161/design.md:157-201`。
- 可访问性结论：七项检查、对比度阈值、目标尺寸下限与文本放大要求按 `moxian-framework/docs/framework/domains/product-design.md` 第六节执行，框架默认交互目标与密集栏例外按第五节。标签页用 `tablist`、`tab`、`tabpanel` 角色与漫游制表，键位写进变更 spec；抽屉档用 Esc 关闭并把焦点还给触发标签；文件行不进入 Tab 序列；错误块用 `role="alert"`，加载与空态用 `role="status"`。每轮结论在变更 spec 里标「待验证」并给证据落点，长期树只保留结构与阈值引用。来源：`CHG-FILE-162/design.md:311-337`、`CHG-FILE-161/design.md:219-229`、`product-design.md:177-215`。
- 错误与权限表现：可恢复错误覆盖 500、网络失败与超时，给「重试」；会话不存在（404）给一个返回入口，不渲染空态、不提供重试；400 是界面不可达的防御态，下拉不提供第四类值。401 与 403 在产品与接口契约里没有权限语义，本域不设权限模型，出现时按防御性分支处理，文案不与「会话不存在」合并，避免泄露会话是否存在。返回入口的四种写法与权限分支的四种处理见「待裁定」T-02 与 T-03。来源：`CHG-FILE-162/design.md:157-182`、`CHG-FILE-148/design.md:106-116`、`CHG-FILE-157/design.md:163-169`、`specs/contract/backend/F04-文件与交付物/INDEX.md:41`。
- 变更时应引用：本节「页面与入口」「组件与状态」「错误与权限表现」三条，加「本域稳定事实」F-01、F-05 至 F-09、F-13 至 F-17。

### FP-F04-002 上传与附件

设计目标：上传附件落在会话文件页，以「上传」类别与产物、工作区文件同列展示；上传入口与上传过程没有设计结论。来源：`specs/contract/product/F04-文件与交付物/INDEX.md:48-66`。

- 页面与入口：文件页没有上传按钮、表单或弹窗，18 份变更都没有设计上传入口；多数轮次在非目标里点名上传，`CHG-FILE-162`、`CHG-FILE-161` 明确不引入上传入口，`CHG-FILE-146`、`CHG-FILE-153` 只写文件页只读。上传材料只以 `kind=upload` 的行出现，筛选第三项为「上传」。来源：`CHG-FILE-162/design.md:16-17`、`CHG-FILE-161/design.md:15`、`CHG-FILE-155/design.md:174`、`specs/contract/frontend/F04-文件与交付物/INDEX.md:106-114`。
- 组件与状态：不适用：没有上传组件与上传态，文件行组件承载 upload 行，状态与产物、工作区两类相同。来源：`specs/contract/frontend/F04-文件与交付物/INDEX.md:108-111`。
- 几何与视觉规则：同 `FP-F04-001` 的行规则，没有独立几何。来源：`CHG-FILE-161/design.md:235-317`。
- 令牌引用：同 `FP-F04-001` 的三类令牌，不新增。来源：`frontend/src/styles/tokens.css`。
- 可访问性结论：行只读，不构成交互目标；上传入口未设计，键盘与读屏结论暂缺。来源：`CHG-FILE-160/design.md:100-101`、`product-design.md` 第六节。
- 错误与权限表现：超过大小上限、空文件、非法类型与批量回滚都是接口与后端验收内容，界面侧只承接列表展示；上传失败提示未设计。来源：`specs/contract/product/F04-文件与交付物/INDEX.md:59-64`、`specs/contract/backend/F04-文件与交付物/INDEX.md:46-60`。
- 变更时应引用：本节「页面与入口」与「错误与权限表现」，加「本域稳定事实」F-10、F-11、F-17。

### FP-F04-003 交付物卡片与列表

设计目标：交付物卡片与列表有明确归属，文件页不重复承载同一对象。来源：`specs/contract/frontend/F04-文件与交付物/INDEX.md:22`。

- 页面与入口：卡片与列表归 P3 工作台与右栏「交付物」标签，右栏纵向结构见 `FP-F01-008`；右栏交付物投影最多 8 条并提示截断，这是右栏壳的既有结论，文件页不复制这套截断规则，只列三类文件。来源：`specs/contract/design/F01-会话与消息/INDEX.md:78-88`、`CHG-FILE-145/design.md:38`。
- 组件与状态：不适用：卡片组件、字段与可点状态由工作台设计定，本域没有组件材料，批准人：用户。来源：`specs/contract/frontend/F04-文件与交付物/INDEX.md:20-22`。
- 几何与视觉规则：不适用：归 P3 工作台，本域不写几何，批准人：用户。来源：同上。
- 令牌引用：不适用：本域没有对应界面元素，批准人：用户。来源：`frontend/src/styles/tokens.css`、`CHG-FILE-162/design.md:378-383`。
- 可访问性结论：不适用：没有本域组件；卡片预览与下载的可访问性待工作台设计补。来源：`specs/contract/frontend/F04-文件与交付物/INDEX.md:20`。
- 错误与权限表现：空态与非法参数是产品验收与工作台界面的事，本域不设出口。来源：`specs/contract/product/F04-文件与交付物/INDEX.md:79-82`。
- 变更时应引用：本节与 `FP-F01-008`、`FP-F01-009`，不引用本域几何与令牌。

### FP-F04-004 预览与下载

设计目标：写清文件页的预览与下载边界，避免文件行被误认为可打开入口。来源：`specs/contract/frontend/F04-文件与交付物/INDEX.md:116-125`。

- 页面与入口：文件页不提供预览、下载与跳转入口，文件行不可点、不可聚焦。产品 `FP-F04-004` 要求按类型预览、下载得到附件，PDF 走新标签页，与设计侧现状冲突，未进入设计，见「待裁定」T-14。若后续补设计，预览层落在文件页的抽屉内，PDF 走新标签页，这两个位置由产品验收固定，设计不得改到其它容器。来源：`CHG-FILE-162/design.md:28`、`CHG-FILE-155/design.md:174`、`specs/contract/product/F04-文件与交付物/INDEX.md:86-105`。
- 组件与状态：不适用：没有预览层、下载触发器与类型分流组件，批准人：用户。来源：`specs/contract/frontend/F04-文件与交付物/INDEX.md:116-125`。
- 几何与视觉规则：不适用：无预览层，批准人：用户。来源：同上。
- 令牌引用：不适用：无新增界面，批准人：用户。来源：`CHG-FILE-162/design.md:374`。
- 可访问性结论：不适用：无本域组件；若后续补预览，键盘、焦点与对比度按 `product-design.md` 第六节重做。来源：`product-design.md` 第六节。
- 错误与权限表现：产物缺失返回 404「产物不存在」、路径非法返回 404「产物路径非法」、source 越权按未传处理，都是接口行为；界面的白屏兜底与错误文案未设计。来源：`specs/contract/product/F04-文件与交付物/INDEX.md:99-103`。
- 变更时应引用：本节与「待裁定」T-14；补预览时先按 F-20、F-21 重写本节。

### FP-F04-005 工作区目录与输出隔离

设计目标：目录隔离对用户可见的影响只有「工作区文件」类别与越界读取的错误出口。来源：`specs/contract/backend/F04-文件与交付物/INDEX.md:73-86`。

- 页面与入口：没有独立入口，`kind=workspace` 的行与产物、上传同列展示。来源：`CHG-FILE-162/design.md:15-17`、`specs/contract/backend/F04-文件与交付物/INDEX.md:73-86`。
- 组件与状态：不适用：纯后端与存储规则，前端没有组件，批准人：用户。来源：`specs/contract/frontend/F04-文件与交付物/INDEX.md:24`。
- 几何与视觉规则：不适用：无界面几何，批准人：用户。来源：同上。
- 令牌引用：不适用：不产生新界面，批准人：用户。来源：`frontend/src/styles/tokens.css`。
- 可访问性结论：不适用：无交互元素，按 `product-design.md` 第六节整块不适用写理由。来源：`product-design.md` 第六节。
- 错误与权限表现：越界读取返回 404 与固定文案，界面按 404 出口处理，不另设页面；内部产物默认不可见，文件页不出现 internal 标识，越界与不可见产物统一走错误出口。来源：`specs/contract/product/F04-文件与交付物/INDEX.md:107-124`、`CHG-FILE-149/design.md:113`。
- 变更时应引用：本节与「本域稳定事实」F-07、F-17。

### FP-F04-006 文件生成（PDF/Office/图片）

设计目标：文件生成没有界面流程，结果以产物身份进入文件页与交付物列表。来源：`specs/contract/product/F04-文件与交付物/INDEX.md:126-140`。

- 页面与入口：没有生成入口与生成中界面；生成成功后产物以 `kind=artifact` 行出现，用户交付物另在交付物列表。同名重复生成时文件名按 `-2`、`-3` 追加，文件页按接口 `name` 原样显示，不自行去重或改名。来源：`CHG-FILE-162/design.md:15-17`、`CHG-FILE-159/design.md:32`、`specs/contract/backend/F04-文件与交付物/INDEX.md:26`、`specs/contract/product/F04-文件与交付物/INDEX.md:137-138`。
- 组件与状态：不适用：没有生成进度、模板选择或结果卡片组件，批准人：用户。来源：`specs/contract/product/F04-文件与交付物/INDEX.md:126-140`。
- 几何与视觉规则：不适用：无界面，批准人：用户。
- 令牌引用：不适用：无新增界面，批准人：用户。
- 可访问性结论：不适用：无交互元素。
- 错误与权限表现：生成失败由任务状态与产物登记承担，任务失败时产物 0 条，文件页只在列表刷新后体现；生成失败提示未设计。来源：`specs/contract/product/F04-文件与交付物/INDEX.md:135`。
- 变更时应引用：本节与「本域稳定事实」F-04、F-07。

### FP-F04-007 组件库与组件画廊

设计目标：界面的视觉只有一个来源，组件先登记后使用，页面只做组合；原型、实现与画廊三处不出现第二套组件写法。来源：`DESIGN.md:110-139`、`frontend/src/components/manifest.json`、`frontend/src/components/index.ts`、`frontend/gallery.html`。

- 组件登记：组件以 `frontend/src/components/manifest.json` 的组件名为键登记，条目至少含名称、变体、状态与 owner 四个字段，并在 `frontend/gallery.html` 有对应一节，清单里大小写重复的条目合并为一节；未登记或未出现在画廊里的组件不算可用，页面不得引用。新增组件、新增变体、改动公开 API、改动视觉规则四类触发，以及变更 spec 的组件登记四项（组件名、组件编号、变体、截图路径），按 `moxian-framework/docs/framework/rules/STANDARD-DESIGN-FLOW.md` 第二步判定与书写，不在此重复。既有页面已经引用的未登记导出，随清单修正补登记，不要求先回退页面。来源：`frontend/src/components/manifest.json`、`frontend/gallery.html`、`DESIGN.md:139`。
- 页面组合：页面只组合画廊里出现的组件，不定义组件、不复制组件实现、不写页面级 CSS 与内联样式，不用 className 覆盖组件外观。页面需要新形态时先回第二步补组件或变体，登记并进画廊后再用。来源：`moxian-framework/docs/framework/rules/STANDARD-DESIGN-FLOW.md` 第三步、`DESIGN.md:139`。
- 唯一视觉来源：组件的外观、变体与状态以 `frontend/gallery.html` 为准，设计 spec、原型与页面实现引用它，不另建第二份组件清单或视觉说明。画廊每节展示真实渲染的样张与变体状态，清单里大小写重复的条目合并为一节，状态足够的组件在样张下加一条八态样张条，不设八态文字表；八态与变体的细则口径仍按 `STANDARD-DESIGN-FLOW.md` 第二步执行。本节点只写登记、组合、来源与更新时机四条约束，不抄细则。来源：`moxian-framework/docs/framework/rules/STANDARD-DESIGN-FLOW.md:41-63`、`frontend/gallery.html`。
- 画廊路径与更新时机：画廊文件是 `frontend/gallery.html`，和产品站分开的单页网页：左栏固定导航、右栏独立滚动、点左跳右、滚动高亮；每节展示真实渲染的组件与变体状态，八态用横向样张条呈现，不设八态文字表；样式用两份样式表内嵌在文件里（源文件为 `frontend/prototype/tokens.css` 与 `frontend/prototype/components.css`），单文件、离线可开、拷到任意位置打开都有样式，不引外部 CSS、JS 与网络资源。组件新增、变体或状态规则变化、清单字段修正、令牌或组件样式变化四类命中任意一类时，画廊、清单与组件代码在同一批更新；新增组件先登记后使用。原原型画廊 `frontend/prototype/gallery.html` 保留不动，新画廊在 `frontend/gallery.html`。旧版 `frontend/src/gallery.tsx` 的 `/#gallery` 路由保留但不再更新，视觉以画廊为准，下线另行安排。来源：`frontend/gallery.html`、`frontend/prototype/tokens.css`、`frontend/prototype/components.css`、`frontend/src/gallery.tsx`。
- 变更时应引用：本节四条与 `STANDARD-DESIGN-FLOW.md` 第二步、第三步；具体组件表、变体与八态不在此重复。

## 本域稳定事实

以下 22 条是 18 份变更里反复出现或被多轮沿用的内容，属于本域长期有效的事实，可直接被后续变更 spec 引用。取值仍有分歧的条目已指向「待裁定」。

- F-01 页面归属：文件页是会话右栏「文件」标签页，不单独占路由，不新增弹窗与跳转入口；容器在右栏内容区，与概览、任务、交付物共用同一壳。来源：`CHG-FILE-162/design.md:34-36`、`CHG-FILE-161/design.md:30-32`、`CHG-FILE-157/design.md:35-37`。
- F-02 入口：右栏图标条第 4 项，排在概览、任务、交付物之后，可访问名称「文件」，图标对辅助技术隐藏；没有顶栏按钮、菜单项、快捷键与 URL 直达入口。来源：`CHG-FILE-147/design.md:35`、`CHG-FILE-162/design.md:36`、`CHG-FILE-152/design.md:36`。
- F-03 窄屏：按 `FP-F01-008` 的裁决，窄屏档右栏整体不渲染，文件页没有入口，也不新增窄屏替代入口；折叠形态与档位口径同 `FP-F01-008`。来源：`CHG-FILE-149/design.md:43`、`CHG-FILE-152/design.md:42`、`CHG-FILE-160/design.md:33`。
- F-04 请求时序：进入文件页发一次列表请求，筛选为「全部」时不带 kind；切换筛选时带对应 kind 重新请求，并丢弃旧请求的回包。来源：`CHG-FILE-162/design.md:41-44`、`CHG-FILE-158/design.md:34-35`、`CHG-FILE-156/design.md:35-36`。
- F-05 四态互斥：加载、就绪、空、错误四类页面状态同一时刻只渲染一个，空态与错误态不同屏，各自替换列表区。来源：`CHG-FILE-145/design.md:118-125`、`CHG-FILE-158/design.md:153`、`CHG-FILE-162/design.md:114-115`。
- F-06 空态两型：首次为空（筛选为「全部」且零行）与筛选为空（选中三类之一且零行），两型各给一个主行动，空态下行数为 0，不显示假总数。来源：`CHG-FILE-147/design.md:145-146`、`CHG-FILE-151/design.md:108-109`、`CHG-FILE-162/design.md:161-165`。
- F-07 错误两型：可恢复错误覆盖 500、网络失败与超时，给「重试」；404 会话不存在给返回入口，不渲染空态、不提供重试；400 是界面不可达的防御态。来源：`CHG-FILE-147/design.md:39`、`CHG-FILE-151/design.md:114-115`、`CHG-FILE-162/design.md:173-178`。
- F-08 筛选取值：界面只提供「全部」与 artifact、upload、workspace 三类，不提供第四类值；切换只在合法值之间进行，非法 kind 由接口拒绝并返回 400。来源：`CHG-FILE-162/design.md:41-44`、`CHG-FILE-155/design.md:66`、`CHG-FILE-157/design.md:178-181`。
- F-09 行只读：文件行不可点、不可聚焦、无悬停与按下反馈，不提供预览、下载、上传、分页与跳转入口；行不进 Tab 序列。来源：`CHG-FILE-151/design.md:43`、`CHG-FILE-161/design.md:77-79`、`CHG-FILE-162/design.md:109-112`。
- F-10 行结构：两行式，首行文件名并用单行省略，完整名放 `title`，次行是元信息；类型按 kind 映射为「产物」「上传」「工作区」，未知值原样显示。来源：`CHG-FILE-162/design.md:42`、`CHG-FILE-157/design.md:214-215`、`CHG-FILE-161/design.md:76`。
- F-11 格式化：大小按 B、KB、MB 换算并保留小数位，缺失或非法值显示占位符；时间用本地时区的绝对时间，不用相对时间与秒。来源：`CHG-FILE-157/design.md:206-213`、`CHG-FILE-160/design.md:296`、`CHG-FILE-162/design.md:413`。
- F-12 加载：列表区用固定行数的骨架占住最终行高，骨架静态、不做扫光与脉冲，筛选保持可见，数据到达时不产生布局跳动；行数分歧见「待裁定」T-10。来源：`CHG-FILE-155/design.md:181`、`CHG-FILE-161/design.md:153`、`CHG-FILE-162/design.md:169`。
- F-13 竞态：切会话、切筛选与重试时旧回包丢弃，只接受最新一次请求的响应；切会话时筛选重置为「全部」，列表回顶。来源：`CHG-FILE-148/design.md:41`、`CHG-FILE-151/design.md:41`、`CHG-FILE-162/design.md:52`。
- F-14 离开页面：切标签、收起右栏或切换会话时不弹提示，在途回包丢弃，页面不可见期间不渲染；再次进入是否重新请求尚未统一，见「待裁定」T-11。来源：`CHG-FILE-162/design.md:52`、`CHG-FILE-160/design.md:36`、`CHG-FILE-148/design.md:40`。
- F-15 抽屉：右栏折叠档按 Esc 或关闭按钮关闭，焦点回到触发标签；宽档按 Esc 不改变文件页。来源：`CHG-FILE-157/design.md:55`、`CHG-FILE-158/design.md:39`、`CHG-FILE-161/design.md:140`。
- F-16 权限：产品与接口契约只登记 400、404、500，没有 401 与 403 的权限语义，本域不设权限模型；出现 401 或 403 时按防御性分支处理，文案不与「会话不存在」合并。来源：`CHG-FILE-162/design.md:180-182`、`CHG-FILE-145/design.md:124`、`CHG-FILE-157/design.md:169`、`specs/contract/backend/F04-文件与交付物/INDEX.md:41`。
- F-17 接口文案：400 的固定文案为「kind 只支持 artifact|upload|workspace」，404 的固定文案为「会话不存在」，两条由接口返回，界面 404 显示同文案；除这条固定文案外，界面不展示错误码与接口原文，需要排障时写入控制台。来源：`CHG-FILE-162/requirement.md:13-18`、`CHG-FILE-157/design.md:203`、`CHG-FILE-159/design.md:184`。
- F-18 组件构成：扩展右栏的 `files` 变体承载文件页，新建一个只读文件行组件，空态、错误态、加载态、骨架、按钮与类型下拉复用既有组件；组件编号与命名多轮不一致，见「待裁定」T-13。来源：`CHG-FILE-160/design.md:43-53`、`CHG-FILE-161/design.md:41-63`、`CHG-FILE-162/design.md:62-71`。
- F-19 令牌：界面只引用 `frontend/src/styles/tokens.css` 的现有令牌，本域使用颜色、字体与字号、尺寸与间距三类；不新增、不改值、不改作用域、不废弃，不产出 `token-change.md`。来源：`CHG-FILE-160/design.md:183`、`CHG-FILE-161/design.md:158-160`、`CHG-FILE-162/design.md:188-190`。
- F-20 可访问性：七项检查、对比度阈值、目标尺寸下限与文本放大要求按 `moxian-framework/docs/framework/domains/product-design.md` 第六节执行，默认交互目标与密集栏例外按第五节；标签页按 `tablist`、`tab`、`tabpanel` 与漫游制表实现，文件行不进 Tab 序列，错误块用 `role="alert"`，加载与空态用 `role="status"`。来源：`CHG-FILE-162/design.md:311-337`、`CHG-FILE-161/design.md:219-229`、`product-design.md:177-215`。
- F-21 断点：四档断点按 `product-design.md` 第七节执行，本域不在四档之外新增临时档位；右栏壳在折叠与展开两档的形态引用 `FP-F01-008`，文件页只确定内容区内部布局；具体边界与抽屉宽度有多套写法，见「待裁定」T-09。来源：`CHG-FILE-149/design.md:39-46`、`CHG-FILE-162/design.md:385-394`、`specs/contract/design/F01-会话与消息/INDEX.md:78-82`。
- F-22 文案：界面只写中文，固定文案逐字使用，错误写原因与改法，按钮与标签为更长文案预留扩展空间，规则按 `product-design.md` 第七节；逐轮裁定人留在变更 spec。来源：`CHG-FILE-162/design.md:339-366`、`CHG-FILE-160/design.md:383`、`product-design.md:263`。

## 不进长期树的差异

以下内容只在对应变更 spec 里有效，属于本次设计变更才有的差异，不并入本文件。

- 每轮的逐字文案表与裁定人。各轮文案不一致，空态、错误与返回入口的写法见「待裁定」T-02、T-03、T-12，长期树只保留「中文、固定文案逐字、错误写原因与改法」三条规则。来源：`CHG-FILE-162/design.md:339-366`、`CHG-FILE-157/design.md:170-201`。
- 逐像素几何表与对比度计算表，含选择器、属性、数值、单位、断点、采样点与容差。这些表随每轮取值变化，长期树只保留几何结构与阈值引用。来源：`CHG-FILE-162/design.md:247-309`、`CHG-FILE-161/design.md:231-317`。
- 组件截图路径、证据目录、自证脚本与日志。来源：`CHG-FILE-162/design.md:75-83`、`CHG-FILE-161/design.md:375-406`。
- 每轮的「待验证的设计决策」、确认人与验证结果落点。来源：`CHG-FILE-162/design.md:437-446`、`CHG-FILE-160/design.md:320-334`。
- 只在单轮出现、后续未沿用的取值，例如 147 的 30 行高与 4 行骨架、158 的 64 行高、152 的 8 秒超时与呼吸骨架、150 的多选勾选与客户端过滤。这些取值只用于说明分歧来源，见「待裁定」T-01、T-04、T-08、T-10。
- 权限兜底态的申请与复制诊断交互，以及 400 防御态的界面文案。产品未定义这两类界面，长期树只记「不设权限模型、按防御性分支处理」。来源：`CHG-FILE-152/design.md:142`、`CHG-FILE-158/design.md:163`、`CHG-FILE-162/design.md:177`。
- 文本放大、RTL、深色主题、打印与导出、触控手势、数据可视化的「不适用」结论与重新评估条件，长期树只保留可访问性的引用位置。来源：`CHG-FILE-162/design.md:396-402`、`CHG-FILE-155/design.md:334`。
- `token-change.md` 的 N/A 判定、批准人与令牌镜像表。来源：`CHG-FILE-161/design.md:158-160`、`CHG-FILE-162/design.md:188-190`。

## 待裁定

以下取值在 18 份变更里存在两种及以上写法，长期树不自行选定，留给用户或后续变更裁定。裁定后把结论并入对应功能点小节与稳定事实，并删掉对应行。

| 编号 | 待定项 | 现有写法与出处 | 关联长期条目 |
|---|---|---|---|
| T-01 | 列表行高 | 30px：`CHG-FILE-147`、`CHG-FILE-152`；44px：`CHG-FILE-154`、`CHG-FILE-160`；48px：`CHG-FILE-149`、`CHG-FILE-151`、`CHG-FILE-156`；51px：`CHG-FILE-148`；52px：`CHG-FILE-159`；56px：`CHG-FILE-145`、`CHG-FILE-150`、`CHG-FILE-155`、`CHG-FILE-157`、`CHG-FILE-161`、`CHG-FILE-162`；58px：`CHG-FILE-146`；64px：`CHG-FILE-158`；`CHG-FILE-153` 分档取 48、56、64。 | FP-F04-001 几何、F-10 |
| T-02 | 404 的返回出口 | 四种写法：「返回概览」见 `CHG-FILE-147`、`CHG-FILE-149`、`CHG-FILE-151`、`CHG-FILE-152`、`CHG-FILE-157`、`CHG-FILE-162`；「返回会话列表」见 `CHG-FILE-145`、`CHG-FILE-148`、`CHG-FILE-150`、`CHG-FILE-153`、`CHG-FILE-154`、`CHG-FILE-158`、`CHG-FILE-159`、`CHG-FILE-161`；「返回主会话」见 `CHG-FILE-156`、`CHG-FILE-160`；「返回」见 `CHG-FILE-146`。四种写法的说明文案也不统一。 | FP-F04-001 错误、F-07、F-17 |
| T-03 | 401 与 403 的权限态 | 四种处理：不设权限分支，产品与接口只登记 400、404、500（`CHG-FILE-145`、`CHG-FILE-147`、`CHG-FILE-150`、`CHG-FILE-151`、`CHG-FILE-153`、`CHG-FILE-156`、`CHG-FILE-157`、`CHG-FILE-159`、`CHG-FILE-160`）；独立权限态只写联系说明与返回（`CHG-FILE-146`、`CHG-FILE-148`、`CHG-FILE-154`）；独立权限态带申请或复制诊断入口（`CHG-FILE-152`、`CHG-FILE-158`、`CHG-FILE-161`）；并入可恢复错误给重试（`CHG-FILE-162`）。 | FP-F04-001 错误、F-16 |
| T-04 | 请求超时 | 8 秒：`CHG-FILE-152`；10 秒：`CHG-FILE-145`、`CHG-FILE-146`、`CHG-FILE-148`、`CHG-FILE-150`、`CHG-FILE-151`、`CHG-FILE-153`、`CHG-FILE-156`、`CHG-FILE-158`、`CHG-FILE-159`、`CHG-FILE-160`；15 秒：`CHG-FILE-147`，`CHG-FILE-162` 写 15000ms；`CHG-FILE-155`、`CHG-FILE-157` 不设自定义超时。 | FP-F04-001 加载与错误、F-07 |
| T-05 | 文件总数是否显示 | 显示：`CHG-FILE-146`、`CHG-FILE-147`、`CHG-FILE-149`、`CHG-FILE-150`、`CHG-FILE-153`、`CHG-FILE-154`、`CHG-FILE-155`、`CHG-FILE-157`、`CHG-FILE-160`、`CHG-FILE-161`；不显示：`CHG-FILE-145`、`CHG-FILE-148`、`CHG-FILE-152`、`CHG-FILE-158`、`CHG-FILE-159`、`CHG-FILE-162`，其中 162 明确全页没有总数节点。 | FP-F04-001 空态与列表、F-06 |
| T-06 | 时间格式 | `YYYY-MM-DD HH:mm`：`CHG-FILE-157`、`CHG-FILE-161`、`CHG-FILE-162`；`MM-DD HH:mm`，跨年补年：`CHG-FILE-159`、`CHG-FILE-160`、`specs/contract/frontend/F04-文件与交付物/INDEX.md:66`。 | F-11 |
| T-07 | 元信息顺序与大小格式 | 顺序有四种：大小、类型、时间（`CHG-FILE-151`、`CHG-FILE-160`、`CHG-FILE-162`）；类型、大小、时间（`CHG-FILE-159`、`CHG-FILE-161`）；mime、大小、时间（`CHG-FILE-155`）；类型徽标加大小加时间（`CHG-FILE-157`）。大小格式：B 档保留一位小数见 `CHG-FILE-146`、`CHG-FILE-155`、`CHG-FILE-157`、`CHG-FILE-161`，B 档取整数、KB 与 MB 保留一位小数见 `CHG-FILE-162`。 | F-10、F-11 |
| T-08 | 筛选控件、过滤方式与排序 | 控件三种：原生下拉（`CHG-FILE-149`、`CHG-FILE-155`、`CHG-FILE-156`、`CHG-FILE-158`、`CHG-FILE-160`、`CHG-FILE-161`、`CHG-FILE-162`）；分段筛选片（`CHG-FILE-147`、`CHG-FILE-152`、`CHG-FILE-159`）；多选勾选（`CHG-FILE-150`）。过滤方式两种：切换筛选重新请求（多数轮次）；在已加载数组上客户端过滤、不重新请求（`CHG-FILE-150`、`CHG-FILE-154`）。排序三种：按接口顺序不重排（多数轮次，接口侧为 createdAt 升序、id 次键，见 `specs/contract/backend/F04-文件与交付物/INDEX.md:39`）；创建时间倒序（`CHG-FILE-150`）；面板脚写「按创建时间排序」（`specs/contract/frontend/F04-文件与交付物/INDEX.md:67`）。 | F-04、F-08 |
| T-09 | 断点边界与抽屉宽度 | 边界三种：760 至 1023 折叠、1024 及以上展开（`CHG-FILE-147`、`CHG-FILE-149`、`CHG-FILE-150`、`CHG-FILE-156`、`CHG-FILE-159`）；768 至 1179 折叠、1180 及以上展开（`CHG-FILE-157`、`CHG-FILE-158`）；375 档不渲染（多数轮次，另见 `FP-F01-008`）。抽屉宽度五种：280（`CHG-FILE-157`）；`min(280px, 100vw - 32px)`（`CHG-FILE-147`）；`min(280px, 100vw - 48px)`（`CHG-FILE-149`）；320（`CHG-FILE-153`、`CHG-FILE-158`）；375 至 767 档占满视口（`CHG-FILE-153`）。 | FP-F04-001 页面、F-03、F-21 |
| T-10 | 骨架行数与动画 | 行数三种：3 行（`CHG-FILE-145`、`CHG-FILE-146`、`CHG-FILE-148`、`CHG-FILE-150`、`CHG-FILE-151`、`CHG-FILE-152`、`CHG-FILE-155`、`CHG-FILE-156`、`CHG-FILE-157`、`CHG-FILE-158`、`CHG-FILE-160`、`CHG-FILE-161`、`CHG-FILE-162`）；2 行（`CHG-FILE-154`，`CHG-FILE-153` 切换筛选时 2 行）；4 行（`CHG-FILE-147`）。动画两种：静态无动画（多数轮次）；1.2 秒透明度呼吸（`CHG-FILE-152`）。 | FP-F04-001 几何与加载、F-12 |
| T-11 | 再次进入文件页是否重新请求 | 重新请求：`CHG-FILE-145`、`CHG-FILE-146`、`CHG-FILE-155`、`CHG-FILE-156`、`CHG-FILE-157`、`CHG-FILE-160`、`CHG-FILE-162`；保留已加载数据与筛选、不重复请求：`CHG-FILE-147`、`CHG-FILE-148`、`CHG-FILE-151`、`CHG-FILE-152`、`CHG-FILE-154`、`CHG-FILE-159`。 | FP-F04-001 页面与中断、F-14 |
| T-12 | 空态与可恢复错误的文案 | 首次空态标题出现「暂无文件」「该会话还没有文件」「这个会话还没有文件」「本会话还没有文件」四种写法，分别见 `CHG-FILE-145`、`CHG-FILE-147`、`CHG-FILE-150`、`CHG-FILE-152`、`CHG-FILE-162`；主行动出现「刷新」「刷新列表」「去对话」「返回对话」等写法，见 `CHG-FILE-145`、`CHG-FILE-151`、`CHG-FILE-155`、`CHG-FILE-160`。可恢复错误标题出现「文件加载失败」「文件列表加载失败」「加载失败，请重试」，见 `CHG-FILE-155`、`CHG-FILE-158`、`CHG-FILE-162`。 | FP-F04-001 空态与错误、F-22 |
| T-13 | 组件命名与编号 | 文件行组件名有 `FileRow`（`CHG-FILE-154`、`CHG-FILE-156`、`CHG-FILE-161`、`CHG-FILE-162`）、`FileItem`（`CHG-FILE-150`）、`COMP-file-row`（`CHG-FILE-160`、`CHG-FILE-161`）、`COMP-F04-004`（`CHG-FILE-148`、`CHG-FILE-151`、`CHG-FILE-156`）、`FilesTab`（`CHG-FILE-149`、`CHG-FILE-159`）；右栏变体名有 `file`（`CHG-FILE-161`）与 `files`（`CHG-FILE-160`、`CHG-FILE-162`）；`CHG-FILE-162` 注明组件清单没有数字编号。 | F-18 |
| T-14 | 文件页是否提供预览与下载入口 | 不提供：18 份变更都没有设计预览与下载入口，`CHG-FILE-162`、`CHG-FILE-155` 等把预览下载列为非目标，`specs/contract/frontend/F04-文件与交付物/INDEX.md:116-125` 同结论；产品要求提供：`specs/contract/product/F04-文件与交付物/INDEX.md:86-105` 的 `FP-F04-004` 与 `AC-FILE-004-01` 至 `AC-FILE-004-03`，其中 PDF 走新标签页为 2026-11-22 裁决。 | FP-F04-004 全部 |
| T-15 | 交互目标档位与密集栏例外 | 标签按钮与筛选取 32px 档：`CHG-FILE-160`、`CHG-FILE-161`、`CHG-FILE-162`；主操作与触控取 44px 档：`CHG-FILE-154`、`CHG-FILE-155`、`CHG-FILE-158`、`CHG-FILE-160`；框架默认交互目标见 `moxian-framework/docs/framework/domains/product-design.md:147`，高于上述两档；例外是否获批、按哪一档判定，各轮写法不一。 | FP-F04-001 可访问性、F-20 |

## 变更历史

| 变更号 | 日期 | 变更摘要 |
|---|---|---|
| `CHG-MIG-001` | `2026-12-10` | 建立 F04 分类 INDEX：6 个功能点均登记为 N/A（无现有设计材料）。 |
| `CHG-FILE-162` | `2026-12-11` | 由 `CHG-FILE-145` 至 `CHG-FILE-162` 共 18 份设计 spec 回写：`FP-F04-001` 写入六项设计口径与设计目标，其余 5 个功能点写明设计归属与缺口；新增 22 条本域稳定事实、8 条不进长期树的差异、15 条待裁定；版本升到 `v1.1`。 |
| `DIRECT-20261212` | `2026-12-12` | 按用户要求直接写入长期树，不建变更包：登记跨分类功能点 `FP-F04-007` 组件库与组件画廊，新增四条长期约束并把八态与变体细则指向标准设计流程第二步；F04 功能点数由 6 改为 7，版本升到 `v1.2`。 |
| `DIRECT-20261212` | `2026-12-12` | 按用户要求把画廊落到 `frontend/gallery.html`：和产品站分开的单页网页，左栏固定导航、右栏独立滚动、点左跳右、滚动高亮，32 节覆盖 manifest 的 33 个组件（`StatusBar` 与 `Statusbar` 合并为一节），其中 10 个组件附八态条，不设八态文字表；删去旧版 35 张八态表与「清单待修」整节，单文件体积从约 233 KB 降到 99,814 字节（内嵌两份样式表后）；`FP-F04-007` 的「唯一视觉来源」与「画廊路径与更新时机」两条同步改为 `frontend/gallery.html` 与最终形态；版本仍为 `v1.3`。 |
