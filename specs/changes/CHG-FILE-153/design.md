# 变更设计 spec · CHG-FILE-153

| 字段 | 取值 |
|---|---|
| 变更号 | `CHG-FILE-153` |
| 文件类型 | `design` |
| owner 角色 | 设计 |
| 输入文件 | `specs/changes/CHG-FILE-153/product.md`、设计角色树入口 `specs/contract/design/INDEX.md`、`specs/contract/design/F04-文件与交付物/INDEX.md` |
| 更新时间 | `2026-12-11` |

product.md sha256：`09b96dc94a6104d7dc5da11b432026d56d774c219f840325c341e5bee95be6c9`

## 一、总体方案

### 设计依据

- 产品结论：`specs/changes/CHG-FILE-153/product.md` 的「一、总体方案」与「二、需求点与验收标准」定义 REQ-F04-001 与 AC-FILE-001-01 至 AC-FILE-001-06；本设计逐条承接这六条验收标准，不增删、不改写验收标准。
- 长期设计：`specs/contract/design/F04-文件与交付物/INDEX.md` 第 20 行把 FP-F04-001「会话文件聚合与列表」登记为 `N/A：无现有设计材料，批准人：用户`；设计角色树没有该功能点的页面、组件与令牌结论，本次从零建立，阶段三回写。
- 设计体系：`DESIGN.md` v2 的 §2 色板、§3 字体、§4 布局、§5 组件与状态、§6 动效；令牌取值以 `frontend/src/styles/tokens.css` 为唯一定义处，本次只引用、不新增、不改值。
- 组件体系：`frontend/src/components/manifest.json` 已登记 Tabs、Button、Empty、LoadingState、ErrorState 等组件；本次按复用、扩展、新建三种选型处理，新增组件与变体在「组件与状态」登记。
- 产品隐含的唯一界面控件：AC-FILE-001-05 的 Observe 写「界面的 kind 下拉只提供 artifact、upload、workspace 三类，或在此基础上另加『全部』，不出现 docx」，本设计据此提供类型筛选器，筛选项固定为「全部」「产物」「上传」「工作区」，不引入其它筛选维度。
- 待确认项：产品 spec 的「待确认」为无；本设计的未决事项集中在「三、回写长期 spec 方案」的「待验证的设计决策」，不留在本 spec 里成为开放问题。

### 设计目标与原则

- 目标：用户点击会话右栏「文件」标签后，在抽屉内看到该会话的产物、上传与工作区文件，第一眼读出文件名，并能读出大小、类型与时间。
- 目标：空、加载失败、非法 kind 与会话不存在四种结果都有固定文案与下一步，用户不用猜。
- 目标：文件行数与接口 `files` 数组一致，计数与接口 `total` 一致，界面不伪造数字。
- 原则：文件面板挂在会话右栏标签内，不新增页面路由与文件专用入口；复用现有标签、按钮、空态与状态组件，新建文件面板与文件行两个业务组件。
- 原则：强调色只用于选中、焦点与进行中，正文用墨色；状态同时用文字与形状表达，不单靠颜色。
- 原则：四档断点取 375、768、1180、1600，档间只做流式收缩，不新增临时断点；字号四档不变，变化只发生在行高与列布局。
- 原则：错误文案写原因、下一步与恢复入口，不向用户显示错误码；不可恢复错误给返回入口。

### 页面与流程

- 页面：会话页右栏的文件面板，挂在会话右栏标签行的「文件」标签下，不单独占路由；页面名与路由由架构在 `frontend.md` 定，本设计只定用途、入口与界面方案。
- 入口：会话右栏标签行的「文件」标签，`role="tab"`，可访问名称「文件」。1180 及以上右栏常驻；768 至 1179 为 320px 覆盖式抽屉，由现有右栏展开控件打开；375 至 767 为占满视口的抽屉。三档都只经「文件」标签进入，不新增文件专用入口。
- 主流程：用户点「文件」标签，面板进入加载；请求成功后，`total` 大于 0 时显示计数「共 N 个文件」、类型筛选与文件行，`total` 等于 0 时显示空态；用户切到其它标签、按 Esc 或切换会话即退出面板。
- 退出：切换到右栏其它标签时面板隐藏，焦点回到「文件」标签；768 至 1179 与 375 档按 Esc、点遮罩或点关闭按钮收起抽屉，焦点回到打开右栏的控件；1180 及以上按 Esc 不改变界面。
- 中断：加载中切换会话、切换标签或收起抽屉时，取消进行中的请求并丢弃迟到响应，已渲染行清空，不显示上一个会话或上一个筛选的数据。
- 分支 1：请求成功且 `total` 大于 0，按 `files` 数组顺序渲染行，不排序、不分组、不合并。
- 分支 2：请求成功且 `total` 等于 0，显示空态，隐藏计数与文件行；「全部」筛选下显示首次为空文案，其它筛选下显示筛选为空文案。
- 分支 3：请求失败，显示错误态；可恢复错误给「重试」，重试只重发当前筛选条件的请求一次，重试再失败时更换文案。
- 分支 4：返回 404，显示「会话不存在」与「返回会话列表」，不显示空态与计数；返回 400 时显示「文件类型无效」与「返回会话」，不显示错误码。
- 分支 5：切换类型筛选，重新请求并保留筛选器可操作；请求期间只替换列表区，不整页刷新，不移动焦点。
- 状态保留：切到其它右栏标签再切回，保留上次的类型筛选并重新请求；切换会话时筛选重置为「全部」。

### 组件与状态

#### 组件选型与登记

| 组件 | 编号 | 选型 | 变体 | 层级 | 截图路径 |
|---|---|---|---|---|---|
| 右栏标签 Tabs | —（清单无编号字段） | 复用 | 沿用 `sm`，作为「文件」标签 | 基础组件层 | `frontend/review/CHG-FILE-153/tabs-file.png`（待验证） |
| 文件面板 FilePanel | —（清单无编号字段） | 新建 | 无 | 业务组件层，与 RightPanel 同级 | `frontend/review/CHG-FILE-153/file-panel.png`（待验证） |
| 文件行 FileRow | —（清单无编号字段） | 新建 | 无 | 业务组件层，由 FilePanel 内部渲染 | `frontend/review/CHG-FILE-153/file-row.png`（待验证） |
| 类型筛选按钮 Button | —（清单无编号字段） | 扩展 | 新增 `filter` 变体 | 基础组件层 | `frontend/review/CHG-FILE-153/button-filter.png`（待验证） |
| 空态 Empty | —（清单无编号字段） | 复用 | 沿用 `inline` | 基础组件层 | `frontend/review/CHG-FILE-153/empty-file.png`（待验证） |
| 加载骨架 LoadingState | —（清单无编号字段） | 复用 | 沿用 `default`，按行数传入 | 基础组件层 | `frontend/review/CHG-FILE-153/loading-file.png`（待验证） |
| 错误态 ErrorState | —（清单无编号字段） | 扩展 | 新增 `retryable` 与 `terminal` 两个变体 | 基础组件层 | `frontend/review/CHG-FILE-153/error-file.png`（待验证） |
| 操作按钮 Button | —（清单无编号字段） | 复用 | 沿用 `primary` 与 `secondary` | 基础组件层 | `frontend/review/CHG-FILE-153/button-action.png`（待验证） |

- 登记四项按 `frontend/src/components/manifest.json` 的字段写：名称、变体、层级、截图路径。该清单没有编号字段，本次按名称登记，不新编组件编号，也不改清单文件，清单由前端 owner 维护。
- 新建 FilePanel 与 FileRow 放在业务组件层：文件面板需要组合右栏标签、请求状态与列表；文件行需要四字段布局与断点差异，现有 List 的 `task`、`deliverable` 变体不承载文件语义。
- 类型筛选扩展 Button 的 `filter` 变体，原因是筛选项是带 `aria-pressed` 的按钮，复用 Button 的键盘、焦点与禁用行为；不新建 Segmented，避免同一语义出现两套控件。
- 空态复用 Empty 的 `inline`，错误态扩展 ErrorState 的 `retryable` 与 `terminal`，原因是右栏其它面板已使用这两个组件，跨面板保持一致。
- 截图路径在本次设计阶段未产出，标记为待验证；由前端在实现后按 375、768、1180、1600 四档截图补入 `frontend/review/CHG-FILE-153/`。

#### 状态矩阵

八态按组件逐项写，触发条件、可见结果与断言各自成列。视觉规则的选择器、数值与断点见「令牌与可访问性」的「组件几何与视觉规则」。

**文件标签（Tabs `sm`，复用）**

| 状态 | 触发条件 | 可见结果 | 断言 |
|---|---|---|---|
| 默认 | 右栏其它标签选中，文件标签未选中 | 文字 11px `--muted`，无下划线，可点区域高 30px（1180 及以上）或 44px（768 及以下） | `aria-selected="false"`，计算样式 `color: rgb(104, 107, 115)` |
| 悬停 | 指针悬停在文件标签上 | 文字转 `--ink-2`，底色 `--surface-2`，过渡 120ms | `background-color: rgb(244, 243, 239)` |
| 聚焦 | Tab 或 Shift+Tab 移入文件标签 | 2px `--accent` 外轮廓，偏移 2px，对比 7.14:1 | `outline: 2px solid rgb(61, 61, 224); outline-offset: 2px` |
| 按下 | 指针按下未释放 | 底色 `--surface-3`，文字 `--ink-2` | `background-color: rgb(239, 237, 232)` |
| 禁用 | 不适用：右栏标签在请求失败与切换会话期间仍可切换，设计不设禁用态 | 无 | 标签不带 `aria-disabled` |
| 加载 | 不适用：加载由面板骨架与状态区承担，标签不显示进度 | 无 | 标签不带 `aria-busy` |
| 空 | 不适用：面板状态不影响标签存在 | 无 | 标签始终渲染 |
| 错误 | 不适用：请求错误的文案显示在面板内，标签不换文案 | 无 | 标签文本保持「文件」 |
| 选中 | 面板打开并保持选中 | 文字 `--ink`、字重 500、2px `--accent` 下划线 | `aria-selected="true"`，`border-block-end: 2px solid rgb(61, 61, 224)` |

**文件面板（FilePanel，新建）**

| 状态 | 触发条件 | 可见结果 | 断言 |
|---|---|---|---|
| 默认 | 请求成功且 `total` 大于 0 | 计数、筛选、文件行按顺序排列，内容区可纵向滚动 | 行数等于 `files.length`，计数文本为「共 N 个文件」 |
| 悬停 | 不适用：面板容器不响应指针，行与控件各自处理悬停 | 无 | 容器无 `:hover` 样式 |
| 聚焦 | 不适用：面板容器不进入 Tab 序列，焦点停在「文件」标签，面板以 `role="tabpanel"` 与标签关联 | 无 | 容器无 `tabindex="0"`，标签有 `aria-controls` |
| 按下 | 不适用：容器无按下态 | 无 | 无按下样式 |
| 禁用 | 不适用：面板不整体禁用，筛选与操作按各自状态处理 | 无 | 容器无 `aria-disabled` |
| 加载 | 打开面板、切换筛选或点「重试」后的请求期间 | 计数隐藏；首屏 3 行骨架，筛选切换 2 行骨架；状态区文本「正在加载文件」；面板 `aria-busy="true"` | 骨架行数为 3 或 2，`[data-file-count]` 不渲染 |
| 空 | 请求成功且 `total` 等于 0 | 空态标题、说明与一个主行动；无文件行与计数 | `[data-file-row]` 数量 0，`[data-file-count]` 不渲染 |
| 错误 | 请求失败或超时 | 错误态标题、说明与操作；无文件行与计数 | `[data-file-row]` 数量 0，`[data-file-error]` 存在 |

**类型筛选（Button `filter` 变体，扩展）**

| 状态 | 触发条件 | 可见结果 | 断言 |
|---|---|---|---|
| 默认 | 面板就绪或空态，选中「全部」 | 四个选项横向排列，选中项文字 `--accent` 带 2px 下划线，未选中项文字 `--muted`；项高 30px（1180 及以上）或 44px（768 及以下） | 四个按钮都有 `aria-pressed`，仅一个为 true |
| 悬停 | 指针悬停在未选中项上 | 文字转 `--ink-2`，底色 `--surface-2` | `background-color: rgb(244, 243, 239)` |
| 聚焦 | Tab 移入某一项 | 2px `--accent` 外轮廓，偏移 2px | `outline` 计算值等于 2px 实线 `rgb(61, 61, 224)` |
| 按下 | 指针按下未释放 | 底色 `--surface-3`，文字 `--ink-2` | `background-color: rgb(239, 237, 232)` |
| 禁用 | 不适用：筛选在加载中仍可切换，切换会取消旧请求 | 无 | 不设 `disabled` 与 `aria-disabled` |
| 加载 | 不适用：筛选器不显示加载，加载由列表区骨架与面板 `aria-busy` 表达 | 无 | 筛选器不带 `aria-busy` |
| 空 | 不适用：筛选项固定为四项，不因数据为空增删 | 无 | 选项数恒为 4 |
| 错误 | 不适用：请求错误不改变筛选项 | 无 | 选项数恒为 4 |

**文件行（FileRow，新建，只读）**

| 状态 | 触发条件 | 可见结果 | 断言 |
|---|---|---|---|
| 默认 | 列表渲染一行 | 文件名一行，超出省略；大小、类型、时间按断点排列；行底 1px `--line-soft` 分隔 | 四个字段节点都存在，文本非空 |
| 悬停 | 不适用：本次行没有点击、预览与下载操作，不设悬停反馈 | 无 | 行无 `cursor: pointer`，无 `:hover` 样式 |
| 聚焦 | 不适用：行不可聚焦，读屏按列表项读取 | 无 | 行无 `tabindex`，无 `role="button"` |
| 按下 | 不适用：行无按下态 | 无 | 无 `:active` 样式 |
| 禁用 | 不适用：行不承载操作，无禁用语义 | 无 | 行无 `aria-disabled` |
| 加载 | 不适用：列表级加载由骨架承担，行内不出现加载 | 无 | 行内无 spinner 节点 |
| 空 | 不适用：空态由 Empty 承担，不渲染行 | 无 | 空态时行数 0 |
| 错误 | 不适用：错误由 ErrorState 承担，行内不显示错误 | 无 | 错误时行数 0 |

**空态块（Empty `inline`，复用）**

| 状态 | 触发条件 | 可见结果 | 断言 |
|---|---|---|---|
| 默认 | `total` 等于 0 且筛选为「全部」 | 标题「本会话还没有文件」，说明「文件会在产生产物、上传或写入工作区后出现在这里」，主行动「刷新」 | `[data-file-empty]` 存在，行数 0，计数不渲染 |
| 悬停 | 不适用：块本身不可交互，交互态由内部按钮承担 | 无 | 块无 `tabindex` |
| 聚焦 | 不适用：块本身不进入 Tab 序列，按钮按 Button 规则聚焦 | 无 | 块无 `tabindex="0"` |
| 按下 | 不适用：块无按下态 | 无 | 无按下样式 |
| 禁用 | 不适用：块无可禁用语义 | 无 | 块无 `aria-disabled` |
| 加载 | 不适用：加载态用骨架，不用空态占位 | 无 | 加载时 `[data-file-empty]` 不存在 |
| 空 | 筛选结果为空，筛选不是「全部」且 `total` 等于 0 | 标题「该类型下暂无文件」，说明「切换到『全部』查看所有文件」，主行动「查看全部」 | 主行动点击后筛选回到「全部」并重新请求 |
| 错误 | 不适用：错误与空态互斥 | 无 | 错误时 `[data-file-empty]` 不存在 |

**错误态块（ErrorState `retryable` 与 `terminal`，扩展）**

| 状态 | 触发条件 | 可见结果 | 断言 |
|---|---|---|---|
| 默认 | 请求返回 5xx、网络失败或 10 秒超时 | 标题「文件列表加载失败」，说明「网络或服务暂时不可用，请重试」，主行动「重试」；无文件行与计数 | `role="alert"`，焦点落在错误标题，行数 0 |
| 悬停 | 不适用：块本身不可交互，交互态由内部按钮承担 | 无 | 块无 `tabindex` |
| 聚焦 | 不适用：块本身不进入 Tab 序列，焦点由内部按钮承接 | 无 | 块无 `tabindex="0"` |
| 按下 | 不适用：块无按下态 | 无 | 无按下样式 |
| 禁用 | 不适用：块无可禁用语义 | 无 | 块无 `aria-disabled` |
| 加载 | 不适用：点重试后错误块消失并转入面板加载态 | 无 | 加载时 `[data-file-error]` 不存在 |
| 空 | 不适用：错误与空态互斥 | 无 | 错误时 `[data-file-empty]` 不存在 |
| 错误 | 重试再次失败 | 标题「文件列表仍无法加载」，说明「已重试 1 次，请稍后再试或返回会话」，行动「重试」与「返回会话」 | 已重试次数加 1，文案与首次失败不同 |
| 错误（不可恢复：404） | 请求返回 404 | 标题「会话不存在」，说明「该会话可能已被删除」，主行动「返回会话列表」；不显示「重试」 | `[data-file-empty]` 不存在，`[data-file-back]` 存在 |
| 错误（不可恢复：400） | 请求返回 400 | 标题「文件类型无效」，说明「请返回会话后重新打开文件面板」，主行动「返回会话」；不显示状态码与错误码原文 | 界面文本不含 400 与后端错误码 |

**加载骨架（LoadingState，复用）**

| 状态 | 触发条件 | 可见结果 | 断言 |
|---|---|---|---|
| 默认 | 不适用：骨架组件挂载即加载态，没有非加载的默认展示 | 无 | 挂载时即渲染占位行 |
| 悬停 | 不适用：骨架不可交互 | 无 | 无 `:hover` 样式 |
| 聚焦 | 不适用：骨架不进入 Tab 序列 | 无 | 无可聚焦节点 |
| 按下 | 不适用：骨架无按下态 | 无 | 无按下样式 |
| 禁用 | 不适用：骨架无禁用语义 | 无 | 无 `aria-disabled` |
| 加载 | 首屏或切换筛选的请求期间 | 首屏 3 行、切换筛选 2 行；行高与当前断点文件行一致；块底色 `--surface-2`、圆角 6px；减少动效偏好下无动画 | 骨架高度等于对应断点行高，`prefers-reduced-motion: reduce` 时动画时长 0s |
| 空 | 不适用：空态由 Empty 承担 | 无 | 空态时骨架不存在 |
| 错误 | 不适用：错误态由 ErrorState 承担 | 无 | 错误时骨架不存在 |

**操作按钮（Button `primary` 与 `secondary`，复用）**

| 状态 | 触发条件 | 可见结果 | 断言 |
|---|---|---|---|
| 默认 | 面板就绪、空态或错误态，按钮可点 | 主按钮高 44px（全档），次按钮高 30px（1180 及以上）或 44px（768 及以下）；圆角 6px，字号 12px；主按钮墨底白字，次按钮白底 `--line` 边框、`--ink-2` 文字 | 计算高度与背景色符合视觉规则表 |
| 悬停 | 指针悬停 | 主按钮底色 `--ink-2`，次按钮底色 `--surface-2`，过渡 120ms | `background-color` 计算值符合视觉规则表 |
| 聚焦 | Tab 移入 | 2px `--accent` 外轮廓，偏移 2px，对比 7.14:1 | `outline` 计算值等于 2px 实线 `rgb(61, 61, 224)` |
| 按下 | 指针按下未释放 | 主按钮底色加深，次按钮底色 `--surface-3`；不位移 | 无 `transform` 变化 |
| 禁用 | 重试请求发出后 | 主按钮禁点，文字 `--faint`，底色 `--surface-2`；禁用态不参与正文对比度判定，登记为对比度例外 | `aria-disabled="true"`，指针事件不触发请求 |
| 加载 | 重试请求进行中 | 按钮内 12px 环形指示加文案「重试中」，再点无效 | `aria-busy="true"`，重复点击不增加请求次数 |
| 空 | 不适用：按钮不单独表达空态 | 无 | 无空态按钮 |
| 错误 | 不适用：错误由错误态块表达，按钮只承载操作 | 无 | 按钮文本不为错误文案 |

#### 事件与状态转移

| 事件 | 前置状态 | 目标状态 | 副作用 |
|---|---|---|---|
| 点击、Enter 或 Space 打开「文件」标签 | 面板关闭或其它标签选中 | 加载 | 筛选重置为「全部」；发起请求；焦点留在标签；面板 `aria-busy="true"` |
| 请求成功且 `total` 大于 0 | 加载 | 默认 | 渲染 `files` 行；显示计数；面板 `aria-busy="false"` |
| 请求成功且 `total` 等于 0 | 加载 | 空 | 渲染空态；隐藏计数；行数 0 |
| 请求失败（5xx、网络、超时） | 加载 | 错误（可恢复） | 渲染错误态；行数 0；`role="alert"` 播报 |
| 请求失败（404） | 加载 | 错误（不可恢复） | 渲染「会话不存在」；行数 0；焦点移到错误标题 |
| 请求失败（400） | 加载 | 错误（不可恢复） | 渲染「文件类型无效」；前端日志记录状态码；行数 0 |
| 点击「重试」 | 错误（可恢复） | 加载 | 发起第二次请求；按钮 `aria-busy="true"`；已重试次数加 1 |
| 切换类型筛选 | 默认、空或错误 | 加载 | 取消进行中请求；选中项更新；列表区显示 2 行骨架 |
| 点击「查看全部」 | 空（筛选为空） | 加载 | 筛选重置为「全部」；发起请求 |
| 点击「刷新」 | 空（首次为空） | 加载 | 发起当前筛选请求 |
| 切换到右栏其它标签 | 任意 | 面板隐藏 | 取消请求；保留筛选条件；焦点回到「文件」标签 |
| 切换会话 | 任意 | 加载（新会话） | 取消旧请求；筛选重置为「全部」；丢弃迟到响应 |
| 按 Esc（768 至 1179 与 375 档） | 任意 | 关闭 | 收起抽屉；焦点回到打开右栏的控件；解除背景 `aria-hidden` |
| 按 Esc（1180 及以上） | 任意 | 保持原状态 | 无 |
| 点击遮罩或关闭按钮（768 至 1179 与 375 档） | 任意 | 关闭 | 同 Esc |
| 点击、双击或右键文件行 | 任意 | 保持原状态 | 无，行不承载操作 |
| 其它未定义事件 | 任意 | 保持原状态 | 无 |

- 未定义事件的验证：点击、双击或右键文件行后，面板行数、筛选选中项与滚动位置保持不变；该用例由 `test.md` 登记，设计不写用例编号。

#### 结构与可访问语义

- 右栏标签行：`role="tablist"`、`aria-label="右栏"`；「文件」标签 `role="tab"`、`id="tab-file"`、`aria-controls="panel-file"`、`aria-selected` 取 true 或 false；面板 `role="tabpanel"`、`id="panel-file"`、`aria-labelledby="tab-file"`、`tabindex="0"`。
- 标签键盘：左右方向键在标签间移动并切换面板，Enter 与 Space 激活，Home 与 End 跳到首末标签；焦点始终停在标签上。
- 类型筛选：`role="group"`、`aria-label="文件类型筛选"`；四个选项用按钮语义，`aria-pressed` 表达选中，文本为「全部」「产物」「上传」「工作区」。
- 文件列表：`role="list"`，每行 `role="listitem"`；行不可聚焦，读屏按列表项读出文件名、大小、类型与时间四个字段。
- 状态区：加载与计数用 `role="status"` 与 `aria-live="polite"`；错误用 `role="alert"`，标题与说明用 `aria-describedby` 关联；空态用 `role="status"` 播报一次。
- 焦点：打开面板后焦点停在「文件」标签，Tab 进入筛选与错误或空态操作；768 至 1179 与 375 档抽屉打开时焦点进入抽屉，Tab 在抽屉内循环，关闭后回到打开控件；文件行与骨架不可聚焦。
- 文案清单：文件、全部、产物、上传、工作区、共 N 个文件、正在加载文件、本会话还没有文件、文件会在产生产物、上传或写入工作区后出现在这里、刷新、该类型下暂无文件、切换到「全部」查看所有文件、查看全部、文件列表加载失败、网络或服务暂时不可用，请重试、重试、文件列表仍无法加载、已重试 1 次，请稍后再试或返回会话、返回会话、会话不存在、该会话可能已被删除、返回会话列表、文件类型无效、请返回会话后重新打开文件面板、重试中、关闭。

### 空态、加载、错误与权限

- 空态：触发条件为请求成功且 `total` 等于 0。首次为空显示「本会话还没有文件」与「刷新」，筛选为空显示「该类型下暂无文件」与「查看全部」；两类都隐藏计数与文件行，不显示假总数。
- 加载：首屏加载用 3 行骨架，切换筛选用 2 行骨架；骨架占住最终行高，数据到达不产生布局跳动；请求超过 10 秒按超时转为可恢复错误，给「重试」，不无限转圈。
- 错误：可恢复错误（5xx、网络失败、超时）给原因、说明与「重试」，首次失败与重试再失败的文案不同；不可恢复错误（404、400）给返回入口，404 标题「会话不存在」与接口 `error.message` 一致；错误提示不显示错误码，需要排障时把错误码写入前端日志。
- 权限：不涉及，理由是产品 spec 的六条 AC 未定义 403，接口只约定 400、404 与 500；若后续契约新增权限错误，按不可恢复错误补「联系管理员」入口，另立变更。
- 四类状态与组件八态的关系：八态描述单个组件的交互与展示，四类状态描述页面结果；本文两处使用同一套词，空态、加载、错误、权限不改名。

### 令牌与可访问性

#### 令牌来源与本次变更

- 令牌来源：`frontend/src/styles/tokens.css`（唯一定义处）与 `DESIGN.md` v2 的色板、字体、间距与圆角；本次只引用现有令牌，不新增、不改值、不改作用域、不废弃任何令牌。本次界面用到 `--faint` 与 `--overlay-scrim` 两个既有令牌，前者用于主按钮禁用文字，后者用于 `[data-file-scrim]` 的抽屉遮罩，两者都已登记在下面的镜像表。
- 令牌变更记录：按 `docs/framework/templates/engineering/token-change.md` 第 1 节的使用条件，令牌新增、改值、改作用域、废弃四项都不成立时要在变更目录写 `N/A：<理由>` 与批准人；本节结论为 `N/A：界面只引用 tokens.css 现有令牌，令牌新增、改值、改作用域、废弃四项均不成立，因此没有需要评审的令牌变更`，批准人为设计 owner，批准形式为授权设计决定，令牌口径按同模板第 7 节由设计 owner 自证。据此不产出 `token-change.md`，判定记录在本节。如实现中发现缺少令牌，先按同模板补记录，再改 `tokens.css`。
- 本次改令牌的影响面：不适用，理由是令牌零变更；受影响组件、受影响页面与视觉基线更新三项均无变化。
- 字号与断点：文件名 13px、大小 11px、类型标签与时间 10px，四档断点取同一值；行高在四档变化，见「组件几何与视觉规则」。
- 目标尺寸与对比度的数值与 WCAG 条目号：见本节第七项检查表与「组件几何与视觉规则」；1.4.3、1.4.11、2.5.8、2.4.11 均出现并逐项给结论。

#### 令牌镜像（DTCG）

下列 36 个令牌与 `frontend/src/styles/tokens.css` 同名同值，只列本次界面用到的部分。`$type` 与 `$value` 按 DTCG 格式写，代码里引用同名 CSS 变量。

| 令牌名 | $type | $value | 用途 |
|---|---|---|---|
| `--paper` | `color` | `#FAF9F6` | 页面底色，面板不直接使用，作为对照基准 |
| `--surface` | `color` | `#FFFFFF` | 面板、文件行、次级按钮底色 |
| `--surface-2` | `color` | `#F4F3EF` | 悬停底色、类型标签底色、骨架底色、禁用底色 |
| `--surface-3` | `color` | `#EFEDE8` | 按下底色 |
| `--line` | `color` | `#E6E4DE` | 面板边界、次级按钮边框 |
| `--line-soft` | `color` | `#EFEDE8` | 文件行分隔线 |
| `--ink` | `color` | `#16171B` | 选中标签文字、主按钮底色 |
| `--ink-2` | `color` | `#3A3C43` | 文件名、类型标签文字、次按钮文字 |
| `--muted` | `color` | `#686B73` | 计数、大小、时间、说明文字、未选中项 |
| `--faint` | `color` | `#9A9CA4` | 主按钮禁用文字，对比度例外，见「可访问性七项检查」 |
| `--accent` | `color` | `#3D3DE0` | 选中下划线、筛选选中文字、焦点轮廓 |
| `--danger` | `color` | `#C43D49` | 错误标题、错误块左边框 |
| `--danger-soft` | `color` | `#FBEEEF` | 错误块底色 |
| `--sans` | `fontFamily` | `"Segoe UI Variable", "Segoe UI", "PingFang SC", "Microsoft YaHei", sans-serif` | 界面正文与控件文字 |
| `--mono` | `fontFamily` | `Consolas, "SF Mono", monospace` | 时间文本 |
| `--font-10` | `dimension` | `10px` | 计数、类型标签、时间 |
| `--font-11` | `dimension` | `11px` | 标签、筛选项、说明文字 |
| `--font-13` | `dimension` | `13px` | 文件名、空态标题、错误标题 |
| `--r-4` | `dimension` | `4px` | 类型标签圆角 |
| `--r-6` | `dimension` | `6px` | 按钮、骨架、筛选焦点外框的圆角 |
| `--r-12` | `dimension` | `12px` | 面板圆角（窄档抽屉） |
| `--sp-4` | `dimension` | `4px` | 行内小间距 |
| `--sp-8` | `dimension` | `8px` | 标签行、筛选项、行间距 |
| `--sp-12` | `dimension` | `12px` | 面板上下内边距 |
| `--sp-16` | `dimension` | `16px` | 面板左右内边距 |
| `--sp-20` | `dimension` | `20px` | 错误块与空态块内组间距 |
| `--sp-24` | `dimension` | `24px` | 错误块上下内边距 |
| `--sp-32` | `dimension` | `32px` | 空态块上下内边距 |
| `--size-30` | `dimension` | `30px` | 标签、筛选项、次按钮的桌面高度 |
| `--size-48` | `dimension` | `48px` | 1180 及以上行高 |
| `--size-56` | `dimension` | `56px` | 768 至 1179 行高 |
| `--chat-tabs-h` | `dimension` | `calc(var(--sp-8) + var(--size-30) + var(--sp-12) + 1px)` | 右栏标签行高度，计算值 51px |
| `--rail` | `dimension` | `320px` | 右栏与抽屉宽度 |
| `--rail-strip` | `dimension` | `40px` | 右栏收起时的竖条宽度 |
| `--overlay-scrim` | `color` | `rgba(22, 23, 27, 0.34)` | 768 与 375 档抽屉遮罩底色 |
| `--shadow-pop` | `shadow` | `0 18px 40px -20px rgba(22, 23, 27, 0.28)` | 窄档抽屉外缘阴影 |

#### 组件几何与视觉规则

数值列写浏览器计算后的取值，实现必须引用令牌镜像表里的同名变量；44px、64px、88px、72px、80px 这些未登记为令牌的数值按本表写死，不新增令牌。选择器只用 `data-*` 属性与 `role`，不用类名、`nth-child` 与结构位置。

| 选择器 | 属性 | 数值 | 单位 | 断点 | 采样点 | 容差 |
|---|---|---|---|---|---|---|
| `[data-file-panel]` | inline-size | 320 | px | 1180 | 面板外框宽 | ±0 |
| `[data-file-panel]` | inline-size | 320 | px | 1600 | 面板外框宽 | ±0 |
| `[data-file-panel]` | inline-size | 320 | px | 768 | 覆盖抽屉外框宽 | ±0 |
| `[data-file-panel]` | inline-size | 100 | % | 375 | 抽屉外框宽 | ±0 |
| `[data-file-panel]` | padding-inline | 16 | px | 全档 | 面板左内边距 | ±1 |
| `[data-file-panel]` | padding-block | 12 | px | 全档 | 面板上内边距 | ±1 |
| `[data-file-panel]` | border-inline-start | 1px solid #E6E4DE | — | 1180 | 面板左边界 | ±0 |
| `[data-file-panel]` | border-inline-start | 1px solid #E6E4DE | — | 1600 | 面板左边界 | ±0 |
| `[data-file-panel]` | box-shadow | 0 18px 40px -20px rgba(22, 23, 27, 0.28) | — | 768 | 抽屉外缘阴影 | 无 |
| `[data-file-panel]` | box-shadow | 0 18px 40px -20px rgba(22, 23, 27, 0.28) | — | 375 | 抽屉外缘阴影 | 无 |
| `[data-file-panel]` | animation-duration | 140 | ms | 768 | 抽屉展开动画时长 | ±0 |
| `[data-file-panel]` | animation-duration | 0 | s | 768 | 减少动效偏好下的抽屉动画 | 0 |
| `[data-file-panel]` | animation-duration | 140 | ms | 375 | 抽屉展开动画时长 | ±0 |
| `[data-file-panel]` | animation-duration | 0 | s | 375 | 减少动效偏好下的抽屉动画 | 0 |
| `[data-file-scrim]` | background | rgba(22, 23, 27, 0.34) | — | 768 | 抽屉遮罩色 | ±0 |
| `[data-file-scrim]` | background | rgba(22, 23, 27, 0.34) | — | 375 | 抽屉遮罩色 | ±0 |
| `[data-file-tabs]` | block-size | 51 | px | 全档 | 标签行外框高 | ±1 |
| `[data-file-tab]` | font-size | 11 | px | 全档 | 标签文字计算字号 | ±0 |
| `[data-file-tab]` | min-block-size | 30 | px | 1180 | 标签可点区域高 | ±0 |
| `[data-file-tab]` | min-block-size | 30 | px | 1600 | 标签可点区域高 | ±0 |
| `[data-file-tab]` | min-block-size | 44 | px | 768 | 标签可点区域高 | ±0 |
| `[data-file-tab]` | min-block-size | 44 | px | 375 | 标签可点区域高 | ±0 |
| `[data-file-tab]` | transition-duration | 120 | ms | 全档 | 悬停与按下过渡 | ±0 |
| `[data-file-tab]` | transition-duration | 0 | s | 全档 | 减少动效偏好下的过渡 | 0 |
| `[data-file-tab][aria-selected="true"]` | color | #16171B | — | 全档 | 选中标签文字 | ±0 |
| `[data-file-tab][aria-selected="true"]` | border-block-end | 2px solid #3D3DE0 | — | 全档 | 选中标签下缘 | ±0 |
| `[data-file-tab][aria-selected="false"]` | color | #686B73 | — | 全档 | 未选中标签文字 | ±0 |
| `[data-file-tab]:hover` | background-color | #F4F3EF | — | 全档 | 悬停标签底色 | ±0 |
| `[data-file-tab]:focus-visible` | outline | 2px solid #3D3DE0 | px | 全档 | 聚焦轮廓宽与色 | ±0 |
| `[data-file-tab]:focus-visible` | outline-offset | 2 | px | 全档 | 轮廓与元素间距 | ±0 |
| `[data-file-count]` | font-size | 10 | px | 全档 | 计数文字 | ±0 |
| `[data-file-count]` | color | #686B73 | — | 全档 | 计数文字 | ±0 |
| `[data-file-count]` | margin-block-end | 8 | px | 全档 | 计数行到筛选行 | ±1 |
| `[data-file-filter]` | column-gap | 8 | px | 全档 | 选项间水平间距 | ±1 |
| `[data-filter-option]` | min-block-size | 30 | px | 1180 | 选项可点区域高 | ±0 |
| `[data-filter-option]` | min-block-size | 30 | px | 1600 | 选项可点区域高 | ±0 |
| `[data-filter-option]` | min-block-size | 44 | px | 768 | 选项可点区域高 | ±0 |
| `[data-filter-option]` | min-block-size | 44 | px | 375 | 选项可点区域高 | ±0 |
| `[data-filter-option]` | font-size | 11 | px | 全档 | 选项文字 | ±0 |
| `[data-filter-option][aria-pressed="true"]` | color | #3D3DE0 | — | 全档 | 选中项文字 | ±0 |
| `[data-filter-option][aria-pressed="true"]` | border-block-end | 2px solid #3D3DE0 | — | 全档 | 选中项下缘 | ±0 |
| `[data-filter-option][aria-pressed="false"]` | color | #686B73 | — | 全档 | 未选中项文字 | ±0 |
| `[data-filter-option]:hover` | background-color | #F4F3EF | — | 全档 | 悬停项底色 | ±0 |
| `[data-filter-option]:focus-visible` | outline | 2px solid #3D3DE0 | px | 全档 | 聚焦轮廓宽与色 | ±0 |
| `[data-filter-option]:focus-visible` | outline-offset | 2 | px | 全档 | 轮廓与元素间距 | ±0 |
| `[data-file-row]` | min-block-size | 48 | px | 1180 | 行盒高度 | ±1 |
| `[data-file-row]` | min-block-size | 48 | px | 1600 | 行盒高度 | ±1 |
| `[data-file-row]` | min-block-size | 56 | px | 768 | 行盒高度 | ±1 |
| `[data-file-row]` | min-block-size | 64 | px | 375 | 行盒高度 | ±1 |
| `[data-file-row]` | border-block-end | 1px solid #EFEDE8 | — | 全档 | 行下缘分隔 | ±0 |
| `[data-file-row]` | padding-block | 8 | px | 1180 | 行内上下留白 | ±1 |
| `[data-file-row]` | padding-block | 8 | px | 1600 | 行内上下留白 | ±1 |
| `[data-file-row]` | padding-block | 4 | px | 768 | 行内上下留白 | ±1 |
| `[data-file-row]` | padding-block | 4 | px | 375 | 行内上下留白 | ±1 |
| `[data-file-row]` | display | grid | — | 1180 | 行内布局 | 无 |
| `[data-file-row]` | grid-template-columns | minmax(0, 1fr) auto auto auto | — | 1180 | 行内四列 | ±0 |
| `[data-file-row]` | grid-template-columns | minmax(0, 1fr) auto auto auto | — | 1600 | 行内四列 | ±0 |
| `[data-file-row]` | grid-template-columns | minmax(0, 1fr) auto | — | 768 | 行内两列两行 | ±0 |
| `[data-file-row]` | grid-template-columns | minmax(0, 1fr) auto | — | 375 | 行内两列两行 | ±0 |
| `[data-file-row]` | row-gap | 4 | px | 768 | 文件名与元信息行距 | ±1 |
| `[data-file-row]` | row-gap | 4 | px | 375 | 文件名与元信息行距 | ±1 |
| `[data-file-name]` | font-size | 13 | px | 全档 | 文件名文字 | ±0 |
| `[data-file-name]` | color | #3A3C43 | — | 全档 | 文件名文字 | ±0 |
| `[data-file-name]` | line-height | 18.2 | px | 全档 | 文件名行盒 | ±1 |
| `[data-file-name]` | overflow | hidden | — | 全档 | 文件名文本框 | 无 |
| `[data-file-name]` | text-overflow | ellipsis | — | 全档 | 文件名超长时 | 无 |
| `[data-file-name]` | white-space | nowrap | — | 全档 | 文件名单行 | 无 |
| `[data-file-size]` | font-size | 11 | px | 全档 | 大小文字 | ±0 |
| `[data-file-size]` | color | #686B73 | — | 全档 | 大小文字 | ±0 |
| `[data-file-size]` | min-inline-size | 64 | px | 1180 | 大小列宽 | ±1 |
| `[data-file-size]` | min-inline-size | 64 | px | 1600 | 大小列宽 | ±1 |
| `[data-file-size]` | min-inline-size | 56 | px | 768 | 大小列宽 | ±1 |
| `[data-file-size]` | min-inline-size | 48 | px | 375 | 大小列宽 | ±1 |
| `[data-file-kind]` | block-size | 18 | px | 全档 | 类型标签外框高 | ±1 |
| `[data-file-kind]` | padding-inline | 4 | px | 全档 | 类型标签左右内边距 | ±1 |
| `[data-file-kind]` | border-radius | 4 | px | 全档 | 类型标签圆角 | ±1 |
| `[data-file-kind]` | background | #F4F3EF | — | 全档 | 类型标签底色 | ±0 |
| `[data-file-kind]` | color | #3A3C43 | — | 全档 | 类型标签文字 | ±0 |
| `[data-file-kind]` | font-size | 10 | px | 全档 | 类型标签文字 | ±0 |
| `[data-file-time]` | font-family | Consolas, "SF Mono", monospace | — | 全档 | 时间文字字体 | 无 |
| `[data-file-time]` | font-size | 10 | px | 全档 | 时间文字 | ±0 |
| `[data-file-time]` | color | #686B73 | — | 全档 | 时间文字 | ±0 |
| `[data-file-time]` | min-inline-size | 88 | px | 1180 | 时间列宽 | ±1 |
| `[data-file-time]` | min-inline-size | 88 | px | 1600 | 时间列宽 | ±1 |
| `[data-file-time]` | min-inline-size | 80 | px | 768 | 时间列宽 | ±1 |
| `[data-file-time]` | min-inline-size | 72 | px | 375 | 时间列宽 | ±1 |
| `[data-file-skeleton]` | block-size | 48 | px | 1180 | 骨架行高 | ±1 |
| `[data-file-skeleton]` | block-size | 48 | px | 1600 | 骨架行高 | ±1 |
| `[data-file-skeleton]` | block-size | 56 | px | 768 | 骨架行高 | ±1 |
| `[data-file-skeleton]` | block-size | 64 | px | 375 | 骨架行高 | ±1 |
| `[data-file-skeleton]` | background | #F4F3EF | — | 全档 | 骨架块底色 | ±0 |
| `[data-file-skeleton]` | border-radius | 6 | px | 全档 | 骨架块圆角 | ±1 |
| `[data-file-empty]` | padding-block | 32 | px | 全档 | 空态块上下内边距 | ±2 |
| `[data-file-empty]` | text-align | center | — | 全档 | 空态文本对齐 | 无 |
| `[data-file-empty] [data-file-empty-title]` | font-size | 13 | px | 全档 | 空态标题 | ±0 |
| `[data-file-empty] [data-file-empty-title]` | color | #3A3C43 | — | 全档 | 空态标题 | ±0 |
| `[data-file-empty] [data-file-empty-detail]` | font-size | 11 | px | 全档 | 空态说明 | ±0 |
| `[data-file-empty] [data-file-empty-detail]` | color | #686B73 | — | 全档 | 空态说明 | ±0 |
| `[data-file-error]` | padding-block | 24 | px | 全档 | 错误块上下内边距 | ±2 |
| `[data-file-error]` | padding-inline | 12 | px | 全档 | 错误块左右内边距 | ±1 |
| `[data-file-error]` | border-inline-start | 2px solid #C43D49 | — | 全档 | 错误块左缘 | ±0 |
| `[data-file-error]` | background | #FBEEEF | — | 全档 | 错误块底色 | ±0 |
| `[data-file-error] [data-file-error-title]` | font-size | 13 | px | 全档 | 错误标题 | ±0 |
| `[data-file-error] [data-file-error-title]` | color | #C43D49 | — | 全档 | 错误标题 | ±0 |
| `[data-file-error] [data-file-error-detail]` | font-size | 11 | px | 全档 | 错误说明 | ±0 |
| `[data-file-error] [data-file-error-detail]` | color | #686B73 | — | 全档 | 错误说明 | ±0 |
| `[data-file-action="primary"]` | min-block-size | 44 | px | 1180 | 主按钮可点区域高 | ±0 |
| `[data-file-action="primary"]` | min-block-size | 44 | px | 1600 | 主按钮可点区域高 | ±0 |
| `[data-file-action="primary"]` | min-block-size | 44 | px | 768 | 主按钮可点区域高 | ±0 |
| `[data-file-action="primary"]` | min-block-size | 44 | px | 375 | 主按钮可点区域高 | ±0 |
| `[data-file-action="primary"]` | background | #16171B | — | 全档 | 主按钮底色 | ±0 |
| `[data-file-action="primary"]` | color | #FFFFFF | — | 全档 | 主按钮文字 | ±0 |
| `[data-file-action="primary"]` | border-radius | 6 | px | 全档 | 主按钮圆角 | ±1 |
| `[data-file-action="primary"]` | font-size | 12 | px | 全档 | 主按钮文字 | ±0 |
| `[data-file-action="primary"]:hover` | background | #3A3C43 | — | 全档 | 主按钮悬停底色 | ±0 |
| `[data-file-action="primary"]:focus-visible` | outline | 2px solid #3D3DE0 | px | 全档 | 焦点轮廓宽与色 | ±0 |
| `[data-file-action="primary"]:focus-visible` | outline-offset | 2 | px | 全档 | 轮廓与元素间距 | ±0 |
| `[data-file-action="primary"][aria-disabled="true"]` | color | #9A9CA4 | — | 全档 | 禁用文字，对比度例外 | ±0 |
| `[data-file-action="primary"][aria-disabled="true"]` | background | #F4F3EF | — | 全档 | 禁用底色，对比度例外 | ±0 |
| `[data-file-action="secondary"]` | min-block-size | 30 | px | 1180 | 次按钮可点区域高 | ±0 |
| `[data-file-action="secondary"]` | min-block-size | 30 | px | 1600 | 次按钮可点区域高 | ±0 |
| `[data-file-action="secondary"]` | min-block-size | 44 | px | 768 | 次按钮可点区域高 | ±0 |
| `[data-file-action="secondary"]` | min-block-size | 44 | px | 375 | 次按钮可点区域高 | ±0 |
| `[data-file-action="secondary"]` | background | #FFFFFF | — | 全档 | 次按钮底色 | ±0 |
| `[data-file-action="secondary"]` | border | 1px solid #E6E4DE | — | 全档 | 次按钮边框 | ±0 |
| `[data-file-action="secondary"]` | color | #3A3C43 | — | 全档 | 次按钮文字 | ±0 |
| `[data-file-action="secondary"]` | border-radius | 6 | px | 全档 | 次按钮圆角 | ±1 |
| `[data-file-action="secondary"]:hover` | background | #F4F3EF | — | 全档 | 次按钮悬停底色 | ±0 |
| `[data-file-action="secondary"]:focus-visible` | outline | 2px solid #3D3DE0 | px | 全档 | 焦点轮廓宽与色 | ±0 |
| `[data-file-action="secondary"]:focus-visible` | outline-offset | 2 | px | 全档 | 轮廓与元素间距 | ±0 |
| `[data-file-close]` | inline-size | 44 | px | 768 | 关闭按钮可点区域宽 | ±0 |
| `[data-file-close]` | block-size | 44 | px | 768 | 关闭按钮可点区域高 | ±0 |
| `[data-file-close]` | inline-size | 44 | px | 375 | 关闭按钮可点区域宽 | ±0 |
| `[data-file-close]` | block-size | 44 | px | 375 | 关闭按钮可点区域高 | ±0 |

#### 可访问性七项检查

| 项 | WCAG 2.2 准则 | 阈值 | 本次结论 | 证据落点 |
|---|---|---|---|---|
| 键盘操作 | 2.1.1、2.1.2、2.4.3 | 主路径只需 Tab、Shift+Tab、Enter、Space、Esc | 键盘序列按「结构与可访问语义」设计：Tab 进入筛选与操作，方向键在标签间移动，Esc 收起窄档抽屉，焦点不困在抽屉内。实现后的焦点序列待验证 | 待验证：`frontend/review/CHG-FILE-153/focus-order.txt` |
| 焦点可见 | 2.4.7、2.4.11 | 轮廓 ≥2px、偏移 ≥2px、对比 ≥3:1、可见面积 ≥90% | 焦点轮廓 2px `--accent`、偏移 2px，对比计算值 7.14:1；抽屉打开时背景 `aria-hidden`，焦点不被遮挡。渲染后的可见面积待验证 | 计算值：`.tmp/CHG-FILE-153/design-selfcheck.log`；可见面积待验证 |
| 可访问名称 | 4.1.2 | 每个交互元素名称非空 | 名称清单：文件、全部、产物、上传、工作区、重试、刷新、查看全部、返回会话、返回会话列表、关闭。实现后按角色查询待验证 | 待验证：无障碍树快照 |
| 对比度 | 1.4.3、1.4.11 | 正文 ≥4.5:1、大字号 ≥3:1、非文本 ≥3:1 | 正文 12 对颜色计算值均达到阈值：正文最低 4.52:1（`--danger` 在 `--danger-soft` 上），次要文字最低 4.72:1，焦点与选中指示 7.14:1。禁用态文字 `--faint` 在 `--surface-2` 上为 2.47:1，按 WCAG 1.4.3 对禁用控件的豁免登记为对比度例外，不参与正文阈值判定。渲染取值待验证 | `.tmp/CHG-FILE-153/design-selfcheck.log` |
| 错误识别 | 3.3.1、3.3.3 | 原因与改法齐全，不只靠颜色 | 错误文案写原因与下一步，错误块用 2px 左边框、`role="alert"` 与文字表达，不单靠颜色；重试再失败更换文案。实现后校验关联待验证 | 待验证：错误态截图与无障碍树 |
| 减少动效 | 2.3.3 | 减少动效偏好下非必要动画 0s | 过渡 120ms、抽屉动画 140ms，`prefers-reduced-motion: reduce` 下均为 0s，规则写入组件样式与视觉规则表。实现后计算样式待验证 | 待验证：减少动效下的计算样式 |
| 目标尺寸 | 2.5.8 | ≥24×24 CSS px，主操作与触控 ≥44×44 | 主按钮可点区域 44×44，四档一致，满足主操作 44×44；标签、筛选项与次按钮在 768 与 375 档 44px，在 1180 与 1600 指针档 30px，满足 2.5.8 的 24×24 下限；文件行不承载点击，不参与目标尺寸判定。实现后测量待验证 | 待验证：四档可点区域测量，重点 1180 与 1600 档主按钮 44px |

### 设计约束

- 视觉体系：只用 `DESIGN.md` v2 的色板、字体、间距与圆角，不使用渐变、发光、玻璃拟态；来源 `DESIGN.md` §2、§4、§11。
- 令牌边界：`frontend/src/styles/tokens.css` 是唯一定义处，本设计不新增令牌、不改令牌值；实现需要新令牌时先补 `token-change.md` 并另立变更，来源「令牌与可访问性」。
- 组件边界：页面只组合已登记组件，不引入第三方 UI 库；新组件与变体按 `frontend/src/components/manifest.json` 登记，来源 `DESIGN.md` §1、§5。
- 性能预算：不引入新运行时依赖；首屏先渲染骨架再渲染数据；动画时长上限 140ms；文件行不做虚拟化，分页交互不在本次范围。
- 布局：四档断点 375、768、1180、1600，档间只做流式收缩，不新增临时断点；375 档无横向滚动，文件名超长省略。
- 放大与文字：文本放大到 200% 时内容不截断、不重叠、不出现页面横向滚动，行高用 `min-block-size` 承载换行；固定高度容器不得裁掉放大后的文字。
- 文案：术语统一用「产物」「上传」「工作区」；错误提示不显示错误码；所有数字来自接口，不显示假的统计值。
- 入口：只在会话右栏「文件」标签进入，不新增顶栏、侧栏或消息区的文件入口；来源 `product.md` AC-FILE-001-01 的 2026-11-22 裁决。

## 二、设计点与页面、交互说明

### 设计点承接表

| 需求点编号 | 设计点 | 页面或组件 | 交互说明 | 依赖 |
|---|---|---|---|---|
| `REQ-F04-001` / `AC-FILE-001-01` | 入口与条数：入口固定在会话右栏「文件」标签；面板行数等于 `files.length`，计数取接口 `total`，界面不伪造数字。 | 右栏标签 Tabs `sm`（复用）、文件面板 FilePanel（新建）、计数节点 `[data-file-count]` | 点「文件」标签打开面板并进入加载态，默认筛选「全部」；请求成功且 `total` 大于 0 时按 `files` 数组顺序渲染行，计数显示「共 N 个文件」；切标签、切会话或收起抽屉时取消请求并丢弃迟到响应。 | `product.md` 的 AC-FILE-001-01；`GET /api/sessions/{id}/files` 的 `ok`、`total`、`files`；右栏标签行现有实现由 `frontend.md` 给出 |
| `REQ-F04-001` / `AC-FILE-001-02` | 列表字段：每行展示文件名、大小、类型、时间四个字段；接口九字段由契约提供，界面只展示四个、不改字段语义；大小按 1024 进制换算并保留 1 位小数。 | 文件行 FileRow（新建）、`[data-file-name]`、`[data-file-size]`、`[data-file-kind]`、`[data-file-time]` | 列表就绪后逐行渲染四个字段；文件名超长省略并保留完整名称，读屏按 `listitem` 读出四字段；行不可点击，不承载预览与下载。 | `product.md` 的 AC-FILE-001-02；PRD-FILE-001 九字段 `id`、`kind`、`name`、`mime`、`size`、`createdAt`、`source`、`previewUrl`、`downloadUrl`；展示值与接口值容差 0.1 |
| `REQ-F04-001` / `AC-FILE-001-03` | 空态：`total` 等于 0 时显示空态，文件行数为 0，隐藏计数与总数，不显示假总数；首次为空与筛选为空分开写文案。 | 空态 Empty `inline`（复用）、`[data-file-empty]`、主行动 Button | 首次为空显示「本会话还没有文件」与「刷新」，筛选为空显示「该类型下暂无文件」与「查看全部」；点「刷新」重发当前筛选请求，点「查看全部」把筛选重置为「全部」并重新请求。 | `product.md` 的 AC-FILE-001-03；接口 `total=0` 与 `files=[]` |
| `REQ-F04-001` / `AC-FILE-001-04` | 加载失败可重试：错误态显示原因与「重试」，错误期间不渲染文件行，重试触发第二次请求；重试再失败更换文案。 | 错误态 ErrorState `retryable`（扩展）、操作按钮 Button `primary` 与 `secondary`（复用）、`[data-file-error]` | 请求返回 5xx、网络失败或 10 秒超时进入错误态，焦点落在错误标题；点「重试」只重发当前筛选一次并转入加载态，按钮显示「重试中」；已重试次数加 1，再失败时标题改为「文件列表仍无法加载」。 | `product.md` 的 AC-FILE-001-04；错误映射与超时阈值由 `tech.md` 定；前端请求层需支持取消与重试去重 |
| `REQ-F04-001` / `AC-FILE-001-05` | 非法 kind：类型筛选只提供「全部」「产物」「上传」「工作区」，不出现 docx 等非法选项；接口返回 400 时显示「文件类型无效」与返回入口，不显示错误码。 | 类型筛选 Button `filter`（扩展）、`[data-file-filter]`、`[data-filter-option]`；错误态 ErrorState `terminal`（扩展） | 四个筛选项用 `aria-pressed` 互斥选中；「全部」不传 `kind`，三类分别传 `artifact`、`upload`、`workspace`；返回 400 时渲染不可恢复错误并给「返回会话」，错误码只写前端日志。 | `product.md` 的 AC-FILE-001-05；kind 三值白名单与 400 文案「kind 只支持 artifact\|upload\|workspace」；省略 `kind` 时的默认行为由 `tech.md` 写明 |
| `REQ-F04-001` / `AC-FILE-001-06` | 会话不存在：404 显示「会话不存在」与「返回会话列表」，文案与接口 `error.message` 一致，不渲染空态与计数，不给「重试」。 | 错误态 ErrorState `terminal`（扩展）、`[data-file-error]`、`[data-file-back]` | 打开面板请求返回 404 时进入不可恢复错误，行数 0、空态不存在、焦点落在错误标题；「返回会话列表」沿用现有会话列表入口，不新增文件专用路由。 | `product.md` 的 AC-FILE-001-06；404 与 `error.message`「会话不存在」；会话列表路由由 `frontend.md` 引用 |

`REQ-F04-001` 一条需求点下挂六条 AC，本表按 AC 逐行承接，需求点编号在六行重复，测试按 AC 编号把六行设计点对到 `test.md` 的用例矩阵。

### 交给架构的输入

- 右栏标签结构：文件面板作为会话右栏的 `tabpanel`，`id` 与 `aria-controls` 与「文件」标签对应；`frontend.md` 需给出右栏标签的现有 DOM 与新增标签位置，不新增文件专用入口。
- 数据契约：界面只消费 `ok`、`total`、`files`；`files` 每项九字段沿用 PRD-FILE-001；「全部」筛选不传 `kind`，三类筛选分别传 `artifact`、`upload`、`workspace`，省略 `kind` 时的默认行为由 `tech.md` 写明。
- 请求与竞态：切会话、切标签、收起抽屉时中止请求并丢弃迟到响应，前端请求层需支持取消；重试只重发当前筛选一次。
- 错误映射：400、404、5xx、网络失败与超时映射为三种界面状态；404 需透传固定文案「会话不存在」；界面不展示错误码，错误码只写前端日志。
- 字段格式化：大小按 1024 进制换算为 B、KB、MB，保留 1 位小数，展示值与接口值的差不超过 0.1；时间字段格式与时区由 `tech.md` 定，界面按本地时区展示 `YYYY-MM-DD HH:mm`。
- 可访问语义：`tablist`、`tab`、`tabpanel`、`group`、`aria-pressed`、`list`、`listitem`、`alert`、`status`；焦点规则与 44px 触控目标按本 spec 执行。
- 状态与样式：八态矩阵与「组件几何与视觉规则」作为 `frontend.md` 的状态实现清单与视觉验收表；令牌只用 `tokens.css` 现有项，不新增。
- 性能：不引入新运行时依赖；首屏先渲染骨架再渲染数据；不做行虚拟化；分页交互不在本次范围，见「待验证的设计决策」。

## 三、回写长期 spec 方案

### 回写目标章节

1. `specs/contract/design/F04-文件与交付物/INDEX.md`：功能点清单 `FP-F04-001` 行的「本角色材料」从 `N/A：无现有设计材料，批准人：用户` 改为指向新建功能点文件的链接；首部版本 `v1.0` 改 `v1.1`，最近变更号改 `CHG-FILE-153`，更新时间改 `2026-12-11`；「本层范围」说明改为 6 个功能点中 1 个有设计正文、5 个仍为 N/A；变更历史追加一行。
2. 新建 `specs/contract/design/F04-文件与交付物/FP-F04-001-会话文件聚合与列表.md`，照 `docs/framework/templates/long-term/FP-design.md` 的章节写当前有效内容：页面与流程（入口、退出、中断与四档布局）、组件与状态（本 spec 的选型、八态矩阵与事件转移表）、空态、加载、错误与权限（触发条件与文案）、令牌与可访问性（DTCG 镜像表与七项结论）、设计约束（DESIGN.md v2、组件体系、断点与 200% 放大要求）。
3. `specs/contract/design/INDEX.md`：分类清单 `F04` 行的本角色材料改为「6 个功能点，1 个有设计正文（`FP-F04-001`），5 个 N/A」；首部版本 `v1.0` 改 `v1.1`，最近变更号改 `CHG-FILE-153`，更新时间改 `2026-12-11`；变更历史追加一行。
4. 不新建 `topic.md`，理由是本次只有一个功能点；F01、F02、F03、F05 至 F10 不动；不新增组件清单文件。

### 待验证的设计决策

| 决策 | 验证方式 | 确认人 | 落地位置 | 未确认时的影响 |
|---|---|---|---|---|
| 右栏标签行是否已有「文件」标签槽位 | 架构在 `frontend.md` 给出右栏标签的现有 DOM 与新增标签位置 | 架构 owner | `specs/changes/CHG-FILE-153/frontend.md` 的右栏标签结构一节 | 无槽位时在右栏内新增标签，仍不新增文件入口 |
| 768 至 1179 与 375 档打开右栏的现有控件 | 架构在 `frontend.md` 写明控件与焦点归还规则，前端在 768 与 375 视口实测 | 架构 owner（控件与焦点规则）、前端 owner（实测） | `specs/changes/CHG-FILE-153/frontend.md` 的抽屉控件条与 `specs/changes/CHG-FILE-153/test.md` 的焦点回收用例 | 无该控件时移动档无法进入文件面板，退回产品或架构 |
| 分页与单次 `files` 列表的关系 | 产品确认后补 AC，架构在 `tech.md` 写明分页参数 | 产品 owner（AC 范围）、架构 owner（分页参数） | `specs/changes/CHG-FILE-153/tech.md` 的分页结论；补 AC 时更新 `product.md` 并另立变更 | 本次按接口单次返回渲染，不新增分页控件 |
| 时间字段格式与时区 | 架构在 `tech.md` 与 `backend.md` 定字段格式，测试按用例核对 | 架构 owner（契约）、后端 owner（字段实现） | `specs/changes/CHG-FILE-153/tech.md` 的时间字段结论、`specs/changes/CHG-FILE-153/backend.md` 的字段格式与 `specs/changes/CHG-FILE-153/test.md` 的时间格式用例 | 只影响格式化函数，不影响布局 |
| 类型筛选是否属于产品范围 | 产品确认 AC-FILE-001-05 的界面观察项 | 产品 owner | `product.md` 的 AC-FILE-001-05 Observe 句；确认后并入 `specs/contract/design/F04-文件与交付物/FP-F04-001-会话文件聚合与列表.md` 的筛选器结论 | 若确认非范围，隐藏筛选器并固定不传 `kind`，需产品补观察口径 |
| 用户视觉方向确认 | 用户看 375、768、1180、1600 四档截图确认 | 用户 | `frontend/review/CHG-FILE-153/` 的四档截图与 `docs/testing/` 的视觉确认记录 | 未确认前不进入实现 |

### 回写验收

- 核对 F04 INDEX 的版本、最近变更号、更新时间与变更历史四字段已更新，`FP-F04-001` 行链接可打开。
- 核对新建功能点文件含页面与流程、组件与状态、空态、加载、错误与权限、令牌与可访问性、设计约束五节，八态、断点值与文案与本次 `design.md` 一致，没有新增模板章节。
- 核对角色 INDEX 的 F04 行与 F04 INDEX 一致，其它分类未改动。
- 核对令牌镜像表 36 项与 `frontend/src/styles/tokens.css` 同名同值，`--faint` 与 `--overlay-scrim` 都在表内；令牌变更记录仍为 `N/A：` 零变更，批准人为设计 owner。
- 证据位置：回写后的三个文件路径与 `git diff --stat` 输出，留存备查，不写进阶段三回执。

## 自证

按五步自证执行：先识别命令，再真跑，读完整输出，逐条核对断言，把命令、结果与证据路径留档。

- 识别命令：`powershell.exe -NoProfile -ExecutionPolicy Bypass -File E:\dsh_home\workspaces\agent\.tmp\CHG-FILE-153\design-selfcheck.ps1 -Path E:\dsh_home\workspaces\agent\specs\changes\CHG-FILE-153\design.md -Tokens E:\dsh_home\workspaces\agent\frontend\src\styles\tokens.css`
- 自证文件只在 `.tmp/CHG-FILE-153/`：脚本为 `design-selfcheck.ps1`，日志为 `design-selfcheck.log`，日志编码 UTF-8 无 BOM，无 BOM 前缀，首字节为 `0x43`。本 spec 不写 `.out/` 自证文件，`.out/evidence/CHG-FILE-153/` 已整体移入 `E:\dsh_home\trash\pending-delete\workspaces\agent\.out\evidence\CHG-FILE-153\`，保留原路径结构。

结构核对项：

- 首部五字段与 `product.md` 的 sha256 行存在；
- 「一、总体方案」七个小节、「二、设计点与页面、交互说明」两个小节、「三、回写长期 spec 方案」三个小节齐，顺序与模板一致；
- 八个组件各写默认、悬停、聚焦、按下、禁用、加载、空、错误八态，缺态均写「不适用」与理由；
- 组件几何与视觉规则表含选择器、属性、数值、单位、断点、采样点、容差七列，选择器只用 `data-*` 与 `role` 属性，不含类名与结构位置；
- 四档断点 375、768、1180、1600 均出现；
- 设计点承接表六行，每行以 `REQ-F04-001` 与 `AC-FILE-001-01` 至 `AC-FILE-001-06` 开头，逐行写设计点、页面或组件、交互说明与依赖；
- 令牌镜像 36 项按 DTCG 写 `$type` 与 `$value`，含 `--faint` 与 `--overlay-scrim`，逐项与 `frontend/src/styles/tokens.css` 同名同值；
- 令牌变更记录写 `N/A：` 理由与批准人设计 owner；
- 组件几何与视觉规则表七列齐全，主按钮 `[data-file-action="primary"]` 四档 `min-block-size` 均为 44px，表内不再有 30px 的主按钮行；
- 待验证的设计决策表五列六行，逐行写明确认人与落地位置；
- 七项可访问性结论均带 WCAG 条目号，1.4.3、1.4.11、2.5.8、2.4.11 均出现；
- 六条 AC 编号均出现；不可恢复错误写返回入口；空态写明不显示总数。

实际输出摘要与退出码：

- 命令：末行以 `RESULT: PASS failures=0` 开头，`SUMMARY` 行报告结构核对与返工六项逐项 PASS、令牌镜像 36 项缺失 0 与不一致 0、对比度 12 对全部达到声明阈值、禁用态 `--faint` 1 项按 WCAG 1.4.3 豁免；完整输出见 `.tmp/CHG-FILE-153/design-selfcheck.log`，退出码 0。
- 证据落点：`.tmp/CHG-FILE-153/design-selfcheck.log` 与同目录 `design-selfcheck.ps1`；本 spec 的自证结论只覆盖结构与令牌取值、对比度计算与本次返工六项，界面渲染、焦点序列、无障碍树与目标尺寸测量标记为待验证，由前端实现后取证、验收复核。
