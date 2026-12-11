# 变更设计 spec · CHG-FILE-152

| 字段 | 取值 |
|---|---|
| 变更号 | `CHG-FILE-152` |
| 文件类型 | `design` |
| owner 角色 | 设计 |
| 输入文件 | `specs/changes/CHG-FILE-152/product.md`（sha256 `b80ceff0ead67acbc37482098f5212c027d7ac0ec03266045806b439689af478`）、设计角色树入口 `specs/contract/design/INDEX.md` |
| 更新时间 | `2026-12-11` |

## 一、总体方案

### 设计依据

- 产品结论：`specs/changes/CHG-FILE-152/product.md` 第一节的变更背景与目标、用户可见行为九条、范围与非目标、约束与依赖；需求点 `REQ-F04-001` 与验收标准 `AC-FILE-001-01` 至 `AC-FILE-001-06` 见同文件第二节。
- 入口裁决：会话右栏「文件」标签由需求方在 2026-11-22 裁定，位置固定，本次不重新决定（product.md 第一节「约束与依赖」）。
- 长期设计结论：右栏壳沿用设计角色树 `specs/contract/design/F01-会话与消息/INDEX.md` 的 `FP-F01-008` 与 `FP-F01-009`；面板 280 宽加竖条 40 宽、展开与收起、四档断点与抽屉行为见 `specs/design/P1-CONV/spec.md` §8.1 至 §8.2（:492-554）、§17.1 至 §17.2（:767-822）、§17.10（:983-994）。
- 令牌来源：`frontend/src/styles/tokens.css` 是唯一来源，本次全部沿用，新增、改值、改作用域与废弃各 0 项；竖条按钮圆角取其中的 `--r-6`（6px），与现有右栏按钮一致。
- 待确认项：product.md 第一节「待确认」为空，设计侧没有待确认输入。
- 沿用的长期结论：右栏是只读投影，不出现让用户改变数据的入口（`specs/design/P1-CONV/spec.md:773`）；列表行可点必须有真实行为，不做看起来能点的假象（同文件 :508）；空态与错误文案用同一套词（同文件 :509、:849）。

### 设计目标与原则

- 目标：用户从会话右栏竖条的第四个按钮一次点击进入文件页，列表行数等于接口返回的 `files` 条数。
- 目标：每行在一行内读出类型、文件名、大小与时间四个要素，大小与时间按固定格式渲染。
- 目标：首次为空、筛选为空、加载失败、会话不存在与权限拒绝五种情况各有明确结果与恢复或退出路径，用户不必猜下一步。
- 原则：文件页只读，不出现上传、预览、下载与删除入口（product.md 第一节「范围与非目标」）。
- 原则：错误先写原因再给恢复入口，界面不展示错误码与接口报文；不可恢复的 404 给返回入口，401 与 403 另给申请与联系入口，两类用不同文案，不合并成一条。
- 原则：颜色、字号与圆角取现有令牌，本次不新增令牌。
- 原则：分类与状态用文字表达，颜色只作辅助，不单独承担信息。
- 原则：375 档沿用 `AC-CONV-008-03` 与设计 §8.2 的既有裁决，右栏与文件页都不渲染，不新增窄屏入口。

### 页面与流程

- 页面：会话页右栏面板内的「文件」标签页，没有独立路由；面板 280 宽、竖条 40 宽，壳与收起行为沿用 §17.2；页面根节点为 `section[role="tabpanel"][data-file-page]`，状态写在 `data-file-state` 上。
- 入口：竖条第四个按钮，自上而下顺序为概览、任务、交付物、文件；按钮 32×32、圆角 `--r-6`（6px）、图标 18×18、1.5 描边，图形为单页文件；可朗读名称为「文件」，DOM 钩子 `[role="tab"][data-tab="files"]`。
- 主流程（ready）：点击「文件」按钮，面板展开并切到文件标签，发起一次 `GET /api/sessions/{id}/files` 且不带 `kind`；请求成功且 `files` 非空时按数组顺序渲染列表，面板头显示计数，面板脚显示总数与最近更新时间。
- 筛选流程：点「产物」「上传」「工作区」任一筛选片，该片进入选中态并禁用全部筛选片，发起一次带 `kind` 的请求；成功后按结果进入 ready、筛选为空或错误，列表回到顶部。
- 退出：点其他标签，面板内容替换，文件页状态保留；点当前「文件」按钮或面板头收起按钮，面板收起，再展开回到原标签与原滚动位置，不重新请求。
- 中断：切换会话时筛选重置为「全部」、列表回到顶部、重新请求，旧会话的迟到响应直接丢弃；请求失败按错误态处理；404 按不存在态处理；401 与 403 按权限态处理。
- 权限分支：401 或 403 进入权限态，显示权限块、申请入口与返回入口，不渲染筛选条、文件行与空态，不显示总数，不据此推断会话是否存在。
- 375 档：右栏与文件入口都不渲染，`[data-file-page]` 元素数为 0；沿用既有裁决，本次不改。

### 组件与状态

组件选型与登记：

- 新建 `FilePanel`，编号 `COMP-file-panel`，落在右栏标签内容区，承载文件页的容器与状态机；登记四项：组件名 `FilePanel`、编号 `COMP-file-panel`、变体 `files`、截图路径「待验证：前端实现后按 375、768、1180、1600 四档截图」。
- 扩展 `List` 组件新增 `file` 变体，复用 deliverable 变体的行结构与滚动容器；登记四项：组件名 `List`、编号沿用 `List`、变体 `file`、截图路径同上。
- 扩展 `Tabs`（`sm`）新增 `filter` 变体，作为四枚类型筛选片；登记四项：组件名 `Tabs`、编号沿用 `Tabs`、变体 `filter`、截图路径同上。
- 扩展 `ErrorState` 新增 `retry` 变体，错误块内带重试按钮；复用 `EmptyState`（inline）、`Skeleton`（line）、`Button`（secondary、sm，含权限态申请入口）、`Badge`（accent、success、default）。
- 选型理由：壳内概览、任务、交付物三块各有自己的面板，没有能直接承载第四个标签的容器；行结构与筛选片已有同构实现，扩展变体比新建组件少一套样式来源。

行内格式：

- 类型：徽标显示「产物」「上传」「工作区」，分别对应 `artifact`、`upload`、`workspace`；配色为产物 `--accent-soft` 底 `--accent` 字、上传 `--success-soft` 底 `--success-ink` 字、工作区 `--surface-2` 底 `--ink-2` 字。
- 大小：按 1024 进制换算，小于 1024 显示 B、小于 1048576 显示 KB、其余显示 MB，一律保留一位小数，不使用 GB；显示值与接口 `size` 换算值偏差不超过 0.1。
- 时间：取 `createdAt` 转本地时区；当天显示 `HH:MM`，同年非当天显示 `MM-DD HH:MM`，跨年显示 `YYYY-MM-DD HH:MM`。
- 接口九字段中界面使用 `id`（写入 `data-file-id`）、`kind`（写入 `data-file-kind`，决定徽标与筛选）、`name`、`size`、`createdAt`；`mime`、`source`、`previewUrl`、`downloadUrl` 本次不渲染，留给后续预览与下载功能。
- 面板头沿用壳：标题「文件」12.5px、计数「N 个」10.5px `--muted`、收起按钮 26×26；计数只在 ready 且 `total ≥ 1` 时渲染。
- 面板脚沿用壳，DOM 钩子 `[data-file-foot]`，高 28：左侧「共 N 个文件」10.5px `--muted`，右侧「最近更新」加最新 `createdAt` 按行内时间格式渲染；只在 ready 且 `total ≥ 1` 时渲染。

组件八态矩阵：

| 组件 | 状态 | 触发条件 | 可见结果 | 断言 |
|---|---|---|---|---|
| 竖条「文件」按钮 `[role="tab"][data-tab="files"]` | 默认 | 非当前标签且未悬停 | 透明底、`--faint` 图标、32×32 | 背景透明；图标色 `rgb(154, 156, 164)` |
| 竖条「文件」按钮 | 悬停 | 指针悬停 | `--surface-2` 底、`--ink-2` 图标 | 背景 `rgb(244, 243, 239)` |
| 竖条「文件」按钮 | 聚焦 | 键盘 Tab 到达 | 2px `--accent` 轮廓、偏移 2px | `outlineWidth` 2px、`outlineOffset` 2px |
| 竖条「文件」按钮 | 按下 | 指针按下未释放 | `--surface-3` 底 | 背景 `rgb(239, 237, 232)` |
| 竖条「文件」按钮 | 禁用 | 不适用，理由：任何已渲染会话下文件页都可用 | 不适用 | 元素无 `disabled` 属性 |
| 竖条「文件」按钮 | 加载 | 不适用，理由：按钮不反映数据加载状态 | 不适用 | 按钮属性随数据状态不变 |
| 竖条「文件」按钮 | 空 | 不适用，理由：按钮与文件数量无关 | 不适用 | 同上 |
| 竖条「文件」按钮 | 错误 | 不适用，理由：数据错误只改页面状态，不改按钮外观 | 不适用 | 同上 |
| 类型筛选片 `[data-file-filter-chip]` | 默认（未选中） | 筛选值不是该片 | 透明底、1px `--line` 边框、`--ink-2` 文字 10.5px、高 24 | 边框 1px；文字 `rgb(58, 60, 67)` |
| 类型筛选片 | 悬停 | 指针悬停在未选中片 | `--surface-2` 底、边框不变 | 背景 `rgb(244, 243, 239)` |
| 类型筛选片 | 聚焦 | 键盘 Tab 到达 | 2px `--accent` 轮廓、偏移 2px | `outlineWidth` 2px |
| 类型筛选片 | 按下（选中） | 点击后成为当前筛选 | `--ink` 底、`--paper` 文字、无边框 | 背景 `rgb(22, 23, 27)`；`aria-pressed="true"` |
| 类型筛选片 | 禁用 | 请求进行中 | `--faint` 文字、无悬停、`disabled` | `disabled` 为真；点击不发起请求 |
| 类型筛选片 | 加载 | 请求进行中 | 选中片保持选中色，其余片文字转 `--faint` | 选中片背景仍 `rgb(22, 23, 27)` |
| 类型筛选片 | 空 | 不适用，理由：筛选片不显示结果计数，结果为空时外观不变 | 不适用 | 筛选片无计数文本 |
| 类型筛选片 | 错误 | 不适用，理由：错误态与权限态隐藏筛选条 | 不适用 | 筛选条元素数 0 |
| 文件行 `[data-file-row]` | 默认 | 列表有数据 | 高 30、行间 1px `--line-soft`、徽标加名称 12px 加元信息 10.5px | 行高 30±1；行数等于 `files.length` |
| 文件行 | 悬停 | 不适用，理由：文件行不可点，不显示悬停反馈 | 不适用 | 悬停前后样式相同 |
| 文件行 | 聚焦 | 不适用，理由：本次不含预览与下载，行不进入 Tab 序列 | 不适用 | 行上没有 `tabindex` |
| 文件行 | 按下 | 不适用，理由：行没有可按下行为 | 不适用 | 行上没有点击处理 |
| 文件行 | 禁用 | 不适用，理由：行不承载操作状态 | 不适用 | 行上没有 `aria-disabled` |
| 文件行 | 加载 | 不适用，理由：加载态用骨架行，文件行元素数为 0 | 不适用 | `[data-file-row]` 元素数 0 |
| 文件行 | 空 | 不适用，理由：无文件时不渲染文件行 | 不适用 | `[data-file-row]` 元素数 0 |
| 文件行 | 错误 | 不适用，理由：错误态文件行数为 0 | 不适用 | `[data-file-row]` 元素数 0 |
| 重试与返回按钮 `[data-file-retry]`、`[data-file-back]` | 默认 | 错误、超时、不存在或权限态出现 | 高 28、左右内边距 12、1px `--accent` 边框、`--accent` 文字 10.5px | 高度 28±1；文字 `rgb(61, 61, 224)` |
| 重试与返回按钮 | 悬停 | 指针悬停 | `--accent-soft` 底 | 背景 `rgb(238, 238, 252)` |
| 重试与返回按钮 | 聚焦 | 键盘 Tab 到达 | 2px `--accent` 轮廓、偏移 2px | `outlineWidth` 2px |
| 重试与返回按钮 | 按下 | 按下未释放 | `--accent` 底、`--paper` 文字 | 背景 `rgb(61, 61, 224)` |
| 重试与返回按钮 | 禁用 | 重试请求进行中；返回概览不适用，理由：返回不发起请求 | `--faint` 文字、`--line` 边框、文案「重试中…」 | `disabled` 为真；重复点击请求数不变 |
| 重试与返回按钮 | 加载 | 重试请求进行中 | 同禁用，按钮留在错误块内；返回概览不适用 | 请求计数只加 1 |
| 重试与返回按钮 | 空 | 不适用，理由：按钮只在错误、超时、不存在与权限态渲染 | 不适用 | 其余状态元素数 0 |
| 重试与返回按钮 | 错误 | 不适用，理由：按钮不显示错误标记，错误由状态块承载 | 不适用 | 按钮上没有错误标记 |
| 权限申请按钮 `[data-file-apply]` | 默认 | 权限态出现 | 高 28、左右内边距 12、1px `--accent` 边框、`--accent` 文字 10.5px | 高度 28±1；文字 `rgb(61, 61, 224)` |
| 权限申请按钮 | 悬停 | 指针悬停 | `--accent-soft` 底 | 背景 `rgb(238, 238, 252)` |
| 权限申请按钮 | 聚焦 | 键盘 Tab 到达 | 2px `--accent` 轮廓、偏移 2px | `outlineWidth` 2px |
| 权限申请按钮 | 按下 | 按下未释放 | `--accent` 底、`--paper` 文字；复制成功后 2s 内文案「申请信息已复制」 | 背景 `rgb(61, 61, 224)`；复制成功提示 1 条 |
| 权限申请按钮 | 禁用 | 不适用，理由：复制不依赖网络，没有禁用条件 | 不适用 | 元素无 `disabled` 属性 |
| 权限申请按钮 | 加载 | 不适用，理由：复制为同步动作，不显示加载态 | 不适用 | 按钮在复制前后均可点 |
| 权限申请按钮 | 空 | 不适用，理由：按钮只在权限态渲染 | 不适用 | 其余状态元素数 0 |
| 权限申请按钮 | 错误 | 复制失败 | 块内出现「复制失败，请记录会话 id 后联系管理员」10.5px `--danger`，按钮恢复原文案 | 失败提示 1 个；按钮可再点 |

组件八态描述组件，空态、加载、错误与权限四类状态描述页面，两处用同一套词。

事件到状态转移：

| 事件 | 前置状态 | 目标状态 | 副作用与断言 |
|---|---|---|---|
| 打开文件标签（首次） | 未打开 | 加载 | 请求数加 1 且不带 `kind`；筛选为「全部」 |
| 切回文件标签 | 任意已保存状态 | 保持原状态 | 不发请求；保留筛选与滚动位置 |
| 请求成功且 `files` 非空 | 加载 | ready | 行数等于 `files.length`；面板头计数与面板脚出现 |
| 请求成功且 `files` 为空、筛选为「全部」 | 加载 | 空 | 空态节点 1 个；行数 0；不显示总数 |
| 请求成功且 `files` 为空、筛选非「全部」 | 加载 | 筛选为空 | 空态节点 1 个；「查看全部」按钮 1 个；行数 0 |
| 请求失败为 500、网络错误或 8s 超时 | 加载 | 错误 | 错误块 1 个；行数 0；重试按钮 1 个 |
| 请求失败为 404 | 加载 | 不存在 | 显示「会话不存在」；空态节点 0 个；返回概览 1 个 |
| 请求失败为 401 或 403 | 加载 | 权限 | 权限块 1 个；申请入口与返回概览各 1 个；筛选条与行数 0 |
| 点击「重试」 | 错误或超时 | 加载 | 请求数加 1；按钮文案改「重试中…」并禁用 |
| 点击「查看全部」 | 筛选为空 | 加载 | 筛选回「全部」；请求数加 1；列表回顶 |
| 切换筛选 | ready、空、筛选为空 | 加载 | 请求数加 1；筛选值更新；列表回顶 |
| 切换会话 | 任意 | 加载 | 筛选重置「全部」；列表回顶；请求数加 1；旧响应丢弃 |
| 点击其他标签 | 任意 | 保持原状态 | 不发请求；状态保存 |
| 点击「返回概览」 | 不存在或权限 | 保持原状态 | 切到概览标签；不发请求；再进文件标签仍为原状态 |
| 点击「申请访问权限」 | 权限 | 保持权限 | 不发请求；复制成功时块内提示「申请信息已复制」并 2s 后恢复；复制失败显示失败提示 |
| 点击当前标签或面板头收起按钮 | 任意 | 保持原状态 | 不请求；再展开恢复原标签与滚动位置 |
| 非法事件：加载态点击重试、不存在或权限态切换筛选 | 加载、不存在、权限 | 保持原状态 | 重试按钮与筛选条在该态不渲染；请求数不变 |

未定义转移一律保持原状态。非法事件用例两条：加载态点「重试」时按钮不在 DOM，请求计数保持 1；不存在或权限态切换筛选时筛选条元素数为 0，请求计数不变。

### 空态、加载、错误与权限

- 空态（首次为空）：触发条件为响应 `total` 为 0 且筛选为「全部」；列表区渲染 `[data-file-empty][data-file-state="empty"]`，主文案「本会话还没有文件」11px `--muted`，说明「产物、上传与工作区文件会出现在这里」10.5px `--muted`，上下内边距 24；文件行 0，面板头计数与面板脚不渲染，页面任何位置不出现文件总数；主行动 0 个，理由：上传入口属本次非目标 `FP-F04-002`。
- 空态（筛选为空）：触发条件为选中某一类后响应 0 条；渲染 `[data-file-empty][data-file-state="filter-empty"]`，主文案「这个类型下还没有文件」，说明「换一个类型或查看全部」，带「查看全部」按钮 `[data-file-viewall]`，高 24、文字 10.5px `--accent`，粗指针命中区 44×44；点击后筛选回「全部」并重新请求；不显示总数。
- 加载：首次打开与会话切换用首屏加载，筛选切换与重试用区块加载；列表区渲染 `[data-file-skeleton]` 容器与其中 3 行 `[data-file-skeleton-row]`，高 30、宽度 60%、85%、70%、底色 `--surface-2`、圆角 4，1.2s 透明度呼吸；骨架 `aria-hidden="true"`，容器 `aria-busy="true"`，另给读屏文本「文件加载中」；加载态不显示 0 计数、不显示面板脚，文件行数 0；请求超过 8s 未返回按超时进错误态。
- 错误：500、网络中断与 8s 超时进错误态；渲染 `[data-file-error][role="alert"][data-file-state="error"]`，主文案「文件加载失败」11px `--danger`，说明「请检查网络后重试」10.5px `--muted`，按钮「重试」`[data-file-retry]`；错误态文件行 0、筛选条不渲染、总数不显示；重试成功后恢复失败前的筛选值；界面不展示错误码与接口报文。
- 超时：错误态的独立文案为「文件加载超时」，说明「网络较慢或服务无响应，请重试」，块属性 `data-file-state="timeout"`，重试行为与错误态一致。
- 会话不存在（不可恢复）：404 进不存在态，块为 `[data-file-error][role="alert"][data-file-state="missing"]`，主文案直接取 `error.message`，固定为「会话不存在」，说明「这个会话可能已被删除」，按钮「返回概览」`[data-file-back]` 切回概览标签；不渲染空态节点、不渲染筛选条，文件行 0。
- 权限（防御性展示，不可恢复）：产品 spec 未定义权限模型，接口若返回 401 或 403 进权限态；块为 `[data-file-error][role="alert"][data-file-state="denied"]`，主文案「没有查看该会话文件的权限」11px `--danger`，说明「当前账号未被授予该会话的文件权限，请联系会话所有者或管理员申请」10.5px `--muted`，与不存在态用两套文案，不据此推断会话是否存在；主行动「申请访问权限」`[data-file-apply]`，把「申请查看会话《{会话标题}》的文件（会话 id：{id}）」写入剪贴板，成功后按钮文案改为「申请信息已复制」并在 2s 后恢复，块内出现「申请信息已复制，请发给会话所有者或管理员」10.5px `--muted` 并由 `aria-live="polite"` 播报，复制失败时出现「复制失败，请记录会话 id 后联系管理员」10.5px `--danger`；申请入口不发起请求、不改后端契约；次行动「返回概览」`[data-file-back]`；不渲染筛选条、文件行与空态，不显示总数；权限模型上线后另立变更。

### 令牌与可访问性

- 令牌来源为 `frontend/src/styles/tokens.css`；本次新增 0、改值 0、改作用域 0、废弃 0，四项条件均不成立，按 `templates/engineering/token-change.md` §1 无需另写 `token-change.md`，在此登记 N/A 与理由，批准人为设计 owner（自证，四项计数均为 0）。
- 令牌镜像与 `tokens.css` 同名同值，按 DTCG 的 `$type` 与 `$value` 登记如下。

| 令牌名 | $type | $value | 本次用途 |
|---|---|---|
| `--rail-task-panel` | dimension | `280px` | 文件页面板宽 |
| `--rail-strip` | dimension | `40px` | 竖条宽 |
| `--surface` | color | `#FFFFFF` | 面板底、行底、按钮底 |
| `--surface-2` | color | `#F4F3EF` | 悬停底、骨架底、工作区徽标底 |
| `--surface-3` | color | `#EFEDE8` | 竖条按钮按下底 |
| `--line` | color | `#E6E4DE` | 未选中筛选片边框、禁用按钮边框 |
| `--line-soft` | color | `#EFEDE8` | 行分隔、筛选条下边、面板脚上边 |
| `--ink` | color | `#16171B` | 文件名、选中筛选片底 |
| `--ink-2` | color | `#3A3C43` | 未选中筛选片文字、工作区徽标文字 |
| `--muted` | color | `#686B73` | 元信息、说明、面板头计数、面板脚、复制结果提示 |
| `--faint` | color | `#9A9CA4` | 竖条图标、禁用文字 |
| `--accent` | color | `#3D3DE0` | 焦点环、当前标签、重试与返回按钮、权限申请按钮、产物徽标 |
| `--accent-soft` | color | `#EEEEFC` | 产物徽标底、按钮悬停底 |
| `--accent-line` | color | `#D6D6FA` | 当前标签竖条、次级强调线 |
| `--danger` | color | `#C43D49` | 错误、不存在与无权限主文案 |
| `--success-soft` | color | `#EAF3EE` | 上传徽标底 |
| `--success-ink` | color | `rgba(42, 115, 84, 1)` | 上传徽标文字 |
| `--paper` | color | `#FAF9F6` | 选中筛选片文字、按下按钮文字 |
| `--font-10` | dimension | `10px` | 徽标文字 |
| `--font-10-5` | dimension | `10.5px` | 元信息、说明、按钮文字、面板脚 |
| `--font-11` | dimension | `11px` | 空态与错误主文案 |
| `--font-12` | dimension | `12px` | 文件名 |
| `--font-12-5` | dimension | `12.5px` | 面板头标题 |
| `--r-4` | dimension | `4px` | 徽标圆角 |
| `--r-6` | dimension | `6px` | 竖条按钮、筛选片、按钮圆角 |
| `--size-24` | dimension | `24px` | 筛选片高、查看全部按钮高 |
| `--size-28` | dimension | `28px` | 按钮高、面板脚高 |
| `--size-30` | dimension | `30px` | 文件行高、骨架行高 |

对比度按 WCAG 相对亮度公式计算，取值来自上表：

| 用途 | 前景 | 背景 | 计算值 | 阈值 | 结论 |
|---|---|---|---|---|---|
| 文件名 | `--ink` | `--surface` | 17.91:1 | ≥4.5:1 | 通过（1.4.3） |
| 元信息与说明 | `--muted` | `--surface` | 5.33:1 | ≥4.5:1 | 通过（1.4.3） |
| 错误、不存在与无权限主文案 | `--danger` | `--surface` | 5.11:1 | ≥4.5:1 | 通过（1.4.3） |
| 产物徽标 | `--accent` | `--accent-soft` | 6.21:1 | ≥4.5:1 | 通过（1.4.3） |
| 上传徽标 | `--success-ink` | `--success-soft` | 5.04:1 | ≥4.5:1 | 通过（1.4.3） |
| 工作区徽标 | `--ink-2` | `--surface-2` | 9.92:1 | ≥4.5:1 | 通过（1.4.3） |
| 未选中筛选片文字 | `--ink-2` | `--surface` | 11.01:1 | ≥4.5:1 | 通过（1.4.3） |
| 选中筛选片文字 | `--paper` | `--ink` | 17.01:1 | ≥4.5:1 | 通过（1.4.3） |
| 重试按钮按下态文字 | `--paper` | `--accent` | 6.78:1 | ≥4.5:1 | 通过（1.4.3） |
| 权限申请按钮文字 | `--accent` | `--surface` | 7.14:1 | ≥4.5:1 | 通过（1.4.3） |
| 焦点环 | `--accent` | `--surface` | 7.14:1 | ≥3:1 | 通过（1.4.11） |
| 未选中筛选片边框 | `--line` | `--surface` | 1.27:1 | ≥3:1 | 不通过，登记例外：边框不单独承担状态识别，未选中态由文字（11.01:1）与固定位置识别，选中态用 `--ink` 实底（17.01:1）区分，与任务标签筛选条同款。 |
| 禁用重试按钮文字 | `--faint` | `--surface` | 2.74:1 | 不适用 | 禁用态，按设计准则单独登记，不参与正文阈值判定。 |

可访问性七项逐项结论与证据落点：

| 项 | WCAG 2.2 准则 | 结论 | 证据落点 |
|---|---|---|---|
| 键盘操作 | 2.1.1、2.1.2、2.4.3 | 主路径只用 Tab、Shift+Tab、Enter、Space、Esc：竖条四按钮、面板头收起按钮、四枚筛选片、空态「查看全部」、错误态「重试」、不存在或权限态「返回概览」、权限态「申请访问权限」；文件行不进入 Tab 序列；面板内无焦点陷阱；Esc 不收起面板（沿用壳规则）。 | 期望焦点序列写在结论列；实现后录焦点序列，待验证。 |
| 焦点可见 | 2.4.7、2.4.11 | 焦点指示为 2px 实线 `--accent`、偏移 2px，对 `--surface` 7.14:1；文件页可聚焦元素四周内边距不小于 10，焦点环四边不被面板滚动口裁切，可见面积 100%。 | 计算值与几何表；实现后按几何表采样点取 bounding box 与截图，待验证。 |
| 可访问名称 | 4.1.2 | 「文件」按钮可朗读名称「文件」；筛选片名称取文字；「重试」「返回概览」「查看全部」「申请访问权限」名称非空；列表 `aria-label="本会话文件"`；行文本含类型、名称、大小与时间；权限态的复制结果用 `aria-live="polite"` 播报。 | 实现后取无障碍树快照，待验证。 |
| 对比度 | 1.4.3、1.4.11 | 文本对全部不低于 4.5:1，最低 5.04:1；焦点环与选中实底不低于 7.14:1；未选中筛选片边框 1.27:1 与禁用文字 2.74:1 登记为例外。 | `.tmp/CHG-FILE-152/design-selfcheck.log`。 |
| 错误识别 | 3.3.1、3.3.3 | 错误块、不存在块与权限块用 `role="alert"`，写原因与下一步，文字与说明两行表达，不只用颜色，不展示错误码；恢复入口在块内；权限块另有申请入口与联系说明，且与不存在块两套文案。 | 实现后取 DOM 快照，待验证。 |
| 减少动效 | 2.3.3 | `prefers-reduced-motion: reduce` 下面板内容切换 0s、骨架呼吸动画 0s。 | 实现后取计算样式，待验证。 |
| 目标尺寸 | 2.5.8 | 竖条按钮 32×32（细指针）与 44×44（粗指针，既有规则）；筛选片视觉高 24、命中区 44×44（粗指针）；重试与返回按钮高 28、命中区 44×44（粗指针）；「查看全部」高 24、命中区 44×44（粗指针）；「申请访问权限」高 28、命中区 44×44（粗指针）。均不低于 24×24。 | 实现后按几何表采样点实测，待验证。 |

界面几何与采样：

| 选择器 | 属性 | 数值 | 单位 | 断点 | 采样点 | 容差 |
|---|---|---|---|---|---|---|
| `[data-file-page]` | width | 280 | px | 768、1180、1600 | `getBoundingClientRect().width` | ±1 |
| `[data-file-page]` | 元素数 | 0 | 个 | 375 | `document.querySelectorAll('[data-file-page]').length` | 0 |
| `[role="tab"][data-tab="files"]` | 元素数 | 0 | 个 | 375 | `document.querySelectorAll('[role="tab"][data-tab="files"]').length` | 0 |
| `[role="tab"][data-tab="files"]` | width、height | 32 | px | 768、1180、1600 | `getBoundingClientRect()` | ±1 |
| `[role="tab"][data-tab="files"]` | width、height | 44 | px | 768（粗指针） | `getBoundingClientRect()` 配合 `matchMedia('(pointer: coarse)')` | ±1 |
| `[role="tab"][data-tab="files"]` | border-radius | 6 | px | 768、1180、1600 | `getComputedStyle().borderRadius` | 0 |
| `[data-file-filter]` | height | 40 | px | 768、1180、1600 | `getBoundingClientRect().height` | ±1 |
| `[data-file-filter]` | height | 48 | px | 768（粗指针） | `getBoundingClientRect().height` | ±1 |
| `[data-file-filter-chip]` | height | 24 | px | 768、1180、1600 | `getBoundingClientRect().height` | ±1 |
| `[data-file-filter-chip]` | 命中区尺寸 | 44×44 | px | 768（粗指针） | `elementFromPoint` 从中心向上、向下逐像素探测，命中高 = 上探 + 视觉高 + 下探 | ±1 |
| `[data-file-filter-chip]` | 列间距 | 4 | px | 768、1180、1600 | 相邻两片 `left` 差减前一片宽度 | ±1 |
| `[data-file-row]` | height | 30 | px | 768、1180、1600 | `getBoundingClientRect().height` | ±1 |
| `[data-file-row]` | 元素数 | = `files.length` | 行 | 768、1180、1600 | `document.querySelectorAll('[data-file-row]').length` | 0 |
| `[data-file-kind-badge]` | height | 18 | px | 768、1180、1600 | `getBoundingClientRect().height` | ±1 |
| `[data-file-kind-badge]` | min-width | 28 | px | 768、1180、1600 | `getComputedStyle().minWidth` | ±1 |
| `[data-file-kind-badge]` | 左右内边距 | 4 | px | 768、1180、1600 | `getComputedStyle().paddingLeft` | 0 |
| `[data-file-name]` | font-size | 12 | px | 768、1180、1600 | `getComputedStyle().fontSize` | 0 |
| `[data-file-meta]` | font-size | 10.5 | px | 768、1180、1600 | `getComputedStyle().fontSize` | 0 |
| `[data-file-empty]` | 上下内边距 | 24 | px | 768、1180、1600 | `getBoundingClientRect()` 与子元素位置差 | ±1 |
| `[data-file-error]` | 上下内边距 | 24 | px | 768、1180、1600 | `getBoundingClientRect()` 与子元素位置差 | ±1 |
| `[data-file-retry]`、`[data-file-back]` | height | 28 | px | 768、1180、1600 | `getBoundingClientRect().height` | ±1 |
| `[data-file-retry]`、`[data-file-back]` | 命中区尺寸 | 44×44 | px | 768（粗指针） | `elementFromPoint` 从中心向上、向下逐像素探测，命中高 = 上探 + 视觉高 + 下探 | ±1 |
| `[data-file-apply]` | height | 28 | px | 768、1180、1600 | `getBoundingClientRect().height` | ±1 |
| `[data-file-apply]` | 命中区尺寸 | 44×44 | px | 768（粗指针） | `elementFromPoint` 从中心向上、向下逐像素探测，命中高 = 上探 + 视觉高 + 下探 | ±1 |
| `[data-file-viewall]` | height | 24 | px | 768、1180、1600 | `getBoundingClientRect().height` | ±1 |
| `[data-file-viewall]` | 命中区尺寸 | 44×44 | px | 768（粗指针） | `elementFromPoint` 从中心向上、向下逐像素探测，命中高 = 上探 + 视觉高 + 下探 | ±1 |
| `[data-file-foot]` | height | 28 | px | 768、1180、1600 | `getBoundingClientRect().height` | ±1 |
| `[data-file-page] :focus-visible` | outline-width | 2 | px | 768、1180、1600 | `getComputedStyle().outlineWidth` | 0 |
| `[data-file-page] :focus-visible` | outline-offset | 2 | px | 768、1180、1600 | `getComputedStyle().outlineOffset` | 0 |
| `[data-file-skeleton-row]` | height | 30 | px | 768、1180、1600 | `getBoundingClientRect().height` | ±1 |
| `[data-file-page]` | 内容切换时长 | 120 | ms | 768、1180、1600 | `getComputedStyle().transitionDuration` | 0（减少动效偏好下 0s） |

### 设计约束

- 入口位置固定为会话右栏「文件」标签（product.md 第一节「约束与依赖」，需求方 2026-11-22 裁决）。
- 类型筛选只含 `all`、`artifact`、`upload`、`workspace` 四个取值，不出现第四类 kind（`AC-FILE-001-05`）。
- 右栏壳、收起行为与四档断点沿用 F01 壳规范，文件页不改壳宽与壳高（`specs/design/P1-CONV/spec.md` §17.2、§17.10）。
- 只读投影，不出现写操作入口（同文件 §17.1）。
- 不新增路由；页面名与路由由架构在 `frontend.md` 定，本文件只写页面用途与界面方案。
- 不改接口形状，后端沿用现有聚合与分页接口与两类负路径文案（product.md 第一节「约束与依赖」）。
- 权限态是防御性展示：product.md 未定义权限模型，本次不新增权限接口、不改后端契约；401 与 403 只做展示层处理，不据此推断会话是否存在，真正的拒绝由接口返回。
- 本次不涉及上传、预览、下载、交付物列表与文件生成（product.md 第一节「范围与非目标」）。
- 视觉基线：设计期没有截图，四档截图在实现后补拍，登记为待验证。

## 二、设计点与页面、交互说明

### 设计点承接表

| 需求点编号 | 设计点 | 页面或组件 | 交互说明 | 依赖 |
|---|---|---|---|---|
| `REQ-F04-001`（`AC-FILE-001-01`） | 入口与条数一致 | 竖条「文件」按钮 `[role="tab"][data-tab="files"]`、`[data-file-page]`、`[data-file-row]` | 点击第四个竖条按钮进入文件页；请求成功后按 `files` 顺序渲染行，行数等于 `files.length` | F01 §17.2 三标签壳扩为四入口；`GET /api/sessions/{id}/files` |
| `REQ-F04-001`（`AC-FILE-001-02`） | 行内四要素与九字段 | `[data-file-row]`、`[data-file-kind-badge]`、`[data-file-name]`、`[data-file-meta]` | 徽标显示产物、上传、工作区；名称单行省略；大小按 B、KB、MB 换算保留一位小数；时间按当天、同年、跨年三种格式 | 接口九字段；格式规则见本文件「组件与状态」行内格式 |
| `REQ-F04-001`（`AC-FILE-001-03`） | 首次为空的空态 | `[data-file-empty][data-file-state="empty"]` | `total` 为 0 且筛选为「全部」时空态 1 个、行 0、不显示总数、无主行动 | 响应 `total=0`；上传入口属非目标 |
| `REQ-F04-001`（`AC-FILE-001-04`） | 加载失败可重试 | `[data-file-error]`、`[data-file-retry]` | 500、网络错误与超时显示错误块与重试；错误态行 0；每次点击重试只发一次请求，请求中按钮禁用 | 可注入 500；请求计数可观测 |
| `REQ-F04-001`（`AC-FILE-001-05`） | 非法 kind 与筛选取值 | `[data-file-filter]`、`[data-file-filter-chip]` | 筛选片 DOM 取值恰为 `all`、`artifact`、`upload`、`workspace`，界面不产生其它 kind；400 只在接口层验证，界面不展示该文案 | 后端 400 文案与 product.md 第二节一致 |
| `REQ-F04-001`（`AC-FILE-001-06`） | 会话不存在 | `[data-file-error][data-file-state="missing"]`、`[data-file-back]` | 404 显示「会话不存在」，不渲染空态，给「返回概览」 | 后端 404 与 `error.message` |

### 交给架构的输入

- 接口消费口径（用于 `tech.md`）：`GET /api/sessions/{id}/files`；筛选具体类型时带 `kind=artifact`、`kind=upload`、`kind=workspace`，筛选「全部」时不带该参数；`total` 用于面板头计数与面板脚总数，`files` 顺序即渲染顺序，前端不排序、不二次过滤；`ok=false` 时按状态码分支，404 进不存在态，401 与 403 进权限态，其余进错误态；请求进行中禁止重复发起；旧会话的迟到响应丢弃。
- 超时口径（用于 `tech.md` 与 `frontend.md`）：请求 8s 未返回切错误态，文案「文件加载超时」，保留重试入口；8s 为本设计取值，架构可调整阈值，但必须保留超时到错误态加重试的出口。
- 组件与 DOM 锚点（用于 `frontend.md`）：`[data-file-page]`、`[data-file-filter]`、`[data-file-filter-chip]`（取值 `all`、`artifact`、`upload`、`workspace`）、`[data-file-list]`、`[data-file-row]`（带 `data-file-id`、`data-file-kind`）、`[data-file-kind-badge]`、`[data-file-name]`、`[data-file-meta]`、`[data-file-empty]`、`[data-file-error]`、`[data-file-retry]`、`[data-file-back]`、`[data-file-apply]`、`[data-file-viewall]`、`[data-file-skeleton]`、`[data-file-skeleton-row]`、`[data-file-foot]`；尺寸与采样点取本文件几何表。
- 权限态口径（用于 `frontend.md` 与 `tech.md`）：401 与 403 只进展示层权限态，与 404 用两套文案；申请入口只把申请信息写入剪贴板，不发请求，不改后端契约；权限判断的真正拒绝由接口返回。
- 断点与壳（用于 `frontend.md`）：文件页沿用 F01 §17.2 与 §17.10 的壳与抽屉规则；375 档不渲染；触控档竖条按钮 44×44 沿用既有规则，筛选条 48 高、筛选片与三个入口按钮的命中区 44×44 由本次新增。
- 可访问性断言（用于 `frontend.md` 与 `test.md`）：焦点序列、对比度值、目标尺寸、减少动效四组，数值取本文件「令牌与可访问性」两表。
- 后端输入（用于 `backend.md`）：本变更不改后端；接口沿用现有聚合与分页能力，两类负路径的状态码与文案按 product.md 固定，后端不因本次改动调整；401 与 403 若由运行环境返回，按前端防御性权限态处理。

## 三、回写长期 spec 方案

### 回写目标章节

- `specs/contract/design/F04-文件与交付物/INDEX.md`：功能点清单 `FP-F04-001` 的「本角色材料」由 `N/A` 改为「有设计材料，见 `specs/changes/CHG-FILE-152/design.md`」；「本层范围」把「全部登记为 N/A」改为「`FP-F04-001` 有设计材料，其余 5 个仍为 N/A」；新增「功能点概要 › FP-F04-001 会话文件聚合与列表」一段，写设计目标、关键交互、401 与 403 的防御性权限态与来源。
- `specs/contract/design/F01-会话与消息/INDEX.md`：`FP-F01-009` 概要里的「三标签」改为「四入口：概览、任务、交付物、文件」，并注明文件页归 `FP-F04-001`；`FP-F01-008` 的右栏投影条目不改。
- `specs/contract/design/INDEX.md`：分类清单 `F04` 行的「6 个功能点，全部 N/A（无现有设计材料）」改为「6 个功能点，`FP-F04-001` 有设计材料，其余 5 个 N/A」，分类数量与其余状态不变。
- 三份 INDEX 首部版本各升一版（角色入口与 F04、F01 均由 v1.0 升 v1.1），最近变更号写 `CHG-FILE-152`，更新时间写回写当天；每份文末变更历史追加一行。

### 待验证的设计决策

- 375 档文件页不渲染，沿用 `AC-CONV-008-03` 与设计 §8.2 的既有裁决。确认人：产品 owner。验证结果落地：本文件「页面与流程」375 一行与回写 `specs/contract/design/F04-文件与交付物/INDEX.md` 的 `FP-F04-001` 概要；375 走查记录写入 `docs/testing/ACCEPT-CHG-FILE-152-<YYYYMMDD>.md` 证据节。影响：375 用户无法打开文件页，若产品要求可达需另立变更新增窄屏入口。
- 筛选为空态的文案与「查看全部」按钮是设计补充，产品 spec 未定义。确认人：产品 owner（阶段一评审复核）。验证结果落地：本文件「空态、加载、错误与权限」的筛选为空一条与回写 `FP-F04-001` 概要；评审结论写入验收报告评审节。影响：文案或动作调整只改本文件与前端 spec。
- 触控档筛选条 48 高、筛选片与三个入口按钮命中区 44×44 为本次新增（沿用既有粗指针 44 规则）。确认人：设计 owner（阶段一评审由验收复核）。验证结果落地：本文件几何表的粗指针四行与 `frontend.md` 的断点节；760 到 1023 抽屉档触屏实测截图写入验收报告证据节。影响：触屏下筛选条比宽档高 8。
- 错误块隐藏筛选条、失败后保留筛选值。确认人：产品 owner（`AC-FILE-001-04` 只要求错误态与重试，未要求错误态可换筛选）。验证结果落地：本文件状态转移表与回写 `FP-F04-001` 概要；错误态走查记录写入验收报告 `AC-FILE-001-04` 证据行。影响：错误态下用户不能切换类型，只能重试。

### 回写验收

- 三份 INDEX 的版本、最近变更号、更新时间与变更历史一致，均指向 `CHG-FILE-152`。
- `FP-F04-001` 不再出现 `N/A`，概要含入口、三类聚合、空态与错误出口、两类负路径、401 与 403 防御性权限态（申请与联系入口、返回入口）；`FP-F01-009` 不再写「三标签」，四入口顺序与本文入口顺序一致。
- 回写后设计树内不再有「三标签」的当前口径表述，历史变更记录中的旧表述除外；核对证据为回写后的三份 INDEX 与检索输出。
- 证据位置：`specs/contract/design/INDEX.md`、`specs/contract/design/F04-文件与交付物/INDEX.md`、`specs/contract/design/F01-会话与消息/INDEX.md`。

## 自证

本步按五步自证执行：识别命令、真跑、读完整输出、逐条核对断言、把命令与结果留档。自证范围是本文档可离线判定的两项：结构与一致性、对比度计算值。下列两段命令在 Windows PowerShell 5.1（`powershell.exe`）下于工作区根 `E:\dsh_home\workspaces\agent` 执行，第一条覆盖写入 `.tmp/CHG-FILE-152/design-selfcheck.log`，第二条追加写入同一文件，日志为 UTF-8 无 BOM。返工时原自证脚本与两份 UTF-16LE 日志已整体移入 `E:\dsh_home\trash\pending-delete\` 下的隔离目录，保留原路径结构，不删除；工作区只保留这一份自证日志。键盘走查、焦点序列、计算样式、粗指针实测、四档截图与 401、403 权限态实测在实现后产出，已在可访问性表与「待验证的设计决策」标「待验证」。

### 结构与一致性核对

命令原文，在结构核对之后运行对比度命令，两项按顺序执行可得到完整日志；改动本文任一表、选择器、版本或权限入口时，同步改本段断言。

```powershell
$ErrorActionPreference = 'Stop'
$root = 'E:\dsh_home\workspaces\agent'
$design = Join-Path $root 'specs\changes\CHG-FILE-152\design.md'
$product = Join-Path $root 'specs\changes\CHG-FILE-152\product.md'
$css = Join-Path $root 'frontend\src\styles\tokens.css'
$log = Join-Path $root '.tmp\CHG-FILE-152\design-selfcheck.log'
$t = Get-Content -LiteralPath $design -Raw -Encoding UTF8
$body = ($t -split '(?m)^## 自证\s*$')[0]
$bodyLines = @($body -split '\r?\n')
$checks = @()
function Add-Check([string]$name, [bool]$ok, [string]$evidence) { $script:checks += [pscustomobject]@{ Name = $name; Ok = $ok; Evidence = $evidence } }
function Get-TableRows([string[]]$Lines, [string]$HeaderPrefix) {
  $start = -1
  for ($i = 0; $i -lt $Lines.Count; $i++) { if ($Lines[$i].StartsWith($HeaderPrefix)) { $start = $i; break } }
  if ($start -lt 0) { return @() }
  $rows = @()
  for ($j = $start + 1; $j -lt $Lines.Count; $j++) {
    $l = $Lines[$j]
    if (-not $l.StartsWith('|')) { break }
    if ($l -match '^\|[\s\-:|]+\|$') { continue }
    $rows += ,$l
  }
  return $rows
}
function Get-Cells([string]$Row) { $x = $Row.Trim(); $x = $x.Substring(1, $x.Length - 2); return @(($x -split '\|') | ForEach-Object { $_.Trim() }) }
$dot = [string][char]46

# 1 首部五字段与输入哈希
$head = ($body -split '(?m)^## ')[0]
$fields = @('变更号', '文件类型', 'owner 角色', '输入文件', '更新时间')
$missFields = @($fields | Where-Object { $head -notmatch ('\|\s*' + [regex]::Escape($_) + '\s*\|') })
$sha = (Get-FileHash -LiteralPath $product -Algorithm SHA256).Hash.ToLowerInvariant()
Add-Check '1 首部五字段与输入哈希' ($missFields.Count -eq 0 -and $t.Contains($sha)) ('缺失字段=' + $(if ($missFields.Count) { $missFields -join '、' } else { '无' }) + '；product.md sha256=' + $sha)

# 2 一级章节与自证节
$headOk = ($body -match '(?m)^## 一、总体方案\s*$') -and ($body -match '(?m)^## 二、设计点与页面、交互说明\s*$') -and ($body -match '(?m)^## 三、回写长期 spec 方案\s*$') -and ($t -match '(?m)^## 自证\s*$')
Add-Check '2 一级章节与自证节' $headOk '应有 3 个一级章节加 1 个自证节'

# 3 模板二级小节 12 个
$subs = @('### 设计依据', '### 设计目标与原则', '### 页面与流程', '### 组件与状态', '### 空态、加载、错误与权限', '### 令牌与可访问性', '### 设计约束', '### 设计点承接表', '### 交给架构的输入', '### 回写目标章节', '### 待验证的设计决策', '### 回写验收')
$missSubs = @($subs | Where-Object { -not $body.Contains($_) })
Add-Check '3 模板二级小节' ($missSubs.Count -eq 0) ('应有 12，缺失=' + $(if ($missSubs.Count) { $missSubs -join '、' } else { '无' }))

# 4 设计点承接表
$dp = Get-TableRows $bodyLines '| 需求点编号 | 设计点 | 页面或组件 | 交互说明 | 依赖 |'
$dpOk = ($dp.Count -eq 6)
foreach ($r in $dp) { if ((Get-Cells $r).Count -ne 5) { $dpOk = $false } }
Add-Check '4 设计点承接表' $dpOk ('行=' + $dp.Count + '；列=5')

# 5 组件八态矩阵
$st = Get-TableRows $bodyLines '| 组件 | 状态 | 触发条件 | 可见结果 | 断言 |'
$stOk = ($st.Count -eq 40)
foreach ($r in $st) { if ((Get-Cells $r).Count -ne 5) { $stOk = $false } }
Add-Check '5 组件八态矩阵' $stOk ('行=' + $st.Count + '；列=5')

# 6 状态转移
$tr = Get-TableRows $bodyLines '| 事件 | 前置状态 | 目标状态 | 副作用与断言 |'
$trOk = ($tr.Count -eq 17)
foreach ($r in $tr) { if ((Get-Cells $r).Count -ne 4) { $trOk = $false } }
Add-Check '6 状态转移表' $trOk ('行=' + $tr.Count + '；列=4')

# 7 几何规则表：31 行、七列、选择器合规、断点覆盖
$geo = Get-TableRows $bodyLines '| 选择器 | 属性 | 数值 | 单位 | 断点 | 采样点 | 容差 |'
$geoOk = ($geo.Count -eq 31)
$selBad = @()
$bpText = @()
foreach ($r in $geo) {
  $c = Get-Cells $r
  if ($c.Count -ne 7) { $geoOk = $false; continue }
  foreach ($x in $c) { if ([string]::IsNullOrWhiteSpace($x)) { $geoOk = $false } }
  $sel = $c[0].Trim('`')
  if ($sel -match '[\u4e00-\u9fff]') { $selBad += $sel }
  if ($sel.Contains($dot)) { $selBad += $sel }
  if ($sel -notmatch '^\[data-|^\[role=') { $selBad += $sel }
  $bpText += $c[4]
}
$bpJoined = $bpText -join ' '
$bpOk = ($bpJoined -match '375') -and ($bpJoined -match '768') -and ($bpJoined -match '1180') -and ($bpJoined -match '1600')
Add-Check '7 几何规则表' ($geoOk -and $selBad.Count -eq 0 -and $bpOk) ('行=' + $geo.Count + '；七列齐全=' + $geoOk + '；选择器不合规=' + $(if ($selBad.Count) { $selBad -join ' ' } else { '无' }) + '；断点四值=' + $bpOk)

# 8 几何表关键行
$rowCoarse = @($geo | Where-Object { $_ -match '44×44' -and $_ -match '\[data-file-retry\]' -and $_ -match '\[data-file-back\]' })
$rowApply = @($geo | Where-Object { $_ -match '\[data-file-apply\]' })
$rowRadius = @($geo | Where-Object { $_ -match 'border-radius' -and $_ -match '\|\s*6\s*\|' })
Add-Check '8 几何表关键行' (($rowCoarse.Count -eq 1) -and ($rowApply.Count -ge 1) -and ($rowRadius.Count -eq 1)) ('重试返回粗指针行=' + $rowCoarse.Count + '；权限入口行=' + $rowApply.Count + '；竖条圆角行=' + $rowRadius.Count)

# 9 令牌镜像
$tok = Get-TableRows $bodyLines '| 令牌名 | $type | $value | 本次用途 |'
$cssText = Get-Content -LiteralPath $css -Raw -Encoding UTF8
$cssTokens = @{}
foreach ($m in [regex]::Matches($cssText, '--([a-zA-Z0-9\-]+)\s*:\s*([^;]+);')) { $cssTokens[$m.Groups[1].Value] = (($m.Groups[2].Value -replace '\s+', ' ').Trim()) }
$tokOk = ($tok.Count -eq 28)
$bad = @()
foreach ($r in $tok) {
  $c = Get-Cells $r
  if ($c.Count -ne 4) { $tokOk = $false; continue }
  $name = $c[0].Trim('`'); $type = $c[1].Trim('`'); $val = $c[2].Trim('`')
  $key = $name.TrimStart('-')
  if (-not $cssTokens.ContainsKey($key)) { $tokOk = $false; $bad += $name; continue }
  if ($cssTokens[$key] -ne (($val -replace '\s+', ' ').Trim())) { $tokOk = $false; $bad += $name }
  if ($type -notin @('color', 'dimension')) { $tokOk = $false; $bad += $name }
}
Add-Check '9 令牌镜像' $tokOk ('行=' + $tok.Count + '；不一致=' + $(if ($bad.Count) { $bad -join '、' } else { '无' }))

# 10 可访问性七项
$a11y = Get-TableRows $bodyLines '| 项 | WCAG 2.2 准则 | 结论 | 证据落点 |'
$wcOk = ($body -match '1\.4\.3') -and ($body -match '1\.4\.11') -and ($body -match '2\.4\.11') -and ($body -match '2\.5\.8')
Add-Check '10 可访问性七项' (($a11y.Count -eq 7) -and $wcOk) ('行=' + $a11y.Count + '；WCAG 条目=' + $wcOk)

# 11 空、加载、错误、权限条目
$stateOk = ($body -match '(?m)^- 空态（首次为空）：') -and ($body -match '(?m)^- 空态（筛选为空）：') -and ($body -match '(?m)^- 加载：') -and ($body -match '(?m)^- 错误：') -and ($body -match '(?m)^- 超时：') -and ($body -match '(?m)^- 会话不存在（不可恢复）：') -and ($body -match '(?m)^- 权限[（：]')
Add-Check '11 状态条目' $stateOk '空态两条、加载、错误、超时、不存在、权限各一条'

# 12 权限态入口
$emptySec = (($body -split '(?m)^### 空态、加载、错误与权限\s*$')[1] -split '(?m)^### 令牌与可访问性\s*$')[0]
$permOk = $emptySec.Contains('[data-file-error][role="alert"][data-file-state="denied"]') -and $emptySec.Contains('[data-file-apply]') -and $emptySec.Contains('申请访问权限') -and $emptySec.Contains('联系会话所有者或管理员') -and $emptySec.Contains('[data-file-back]')
Add-Check '12 权限态入口' $permOk ('denied 块=' + $emptySec.Contains('data-file-state="denied"') + '；申请入口=' + $emptySec.Contains('[data-file-apply]') + '；联系说明=' + $emptySec.Contains('联系会话所有者或管理员') + '；返回入口=' + $emptySec.Contains('[data-file-back]'))

# 13 待验证决策
$decSec = (($body -split '(?m)^### 待验证的设计决策\s*$')[1] -split '(?m)^### 回写验收\s*$')[0]
$decLines = @($decSec -split '\r?\n' | Where-Object { $_.StartsWith('- ') })
$decOk = ($decLines.Count -eq 4)
foreach ($d in $decLines) { if (-not ($d.Contains('确认人：') -and $d.Contains('验证结果落地：'))) { $decOk = $false } }
Add-Check '13 待验证决策' $decOk ('条目=' + $decLines.Count + '；含确认人与验证结果落地=' + $decOk)

# 14 圆角与旧类名选择器
$radiusOld = $body.Contains('圆角' + ' 7')
$radiusToken = $body.Contains('--r-6')
$classHit = $body.Contains($dot + 'file-') -or $body.Contains($dot + 'insp-')
Add-Check '14 圆角与旧类名' ((-not $radiusOld) -and $radiusToken -and (-not $classHit)) ('非令牌圆角残留=' + $radiusOld + '；含 --r-6=' + $radiusToken + '；类名选择器残留=' + $classHit)

# 15 自证落点
$selfIntro = (($t -split '(?m)^## 自证\s*$')[1] -split '(?m)^### 结构与一致性核对\s*$')[0]
$logPath = '.tmp/CHG-FILE-152/design-selfcheck.log'
$staleDir = '.tmp/CHG-FILE-152/' + 'design/'
Add-Check '15 自证落点' ($selfIntro.Contains($logPath) -and (-not $t.Contains($staleDir))) ('日志=' + $logPath + '；旧 design/ 路径=' + $t.Contains($staleDir))

# 16 骨架选择器统一
$anchorSec = (($body -split '(?m)^### 交给架构的输入\s*$')[1] -split '(?m)^## 三、回写长期 spec 方案\s*$')[0]
$skelOk = $emptySec.Contains('[data-file-skeleton]') -and $emptySec.Contains('[data-file-skeleton-row]') -and $anchorSec.Contains('[data-file-skeleton]') -and $anchorSec.Contains('[data-file-skeleton-row]')
Add-Check '16 骨架选择器统一' $skelOk ('空态节容器与行=' + ($emptySec.Contains('[data-file-skeleton]') -and $emptySec.Contains('[data-file-skeleton-row]')) + '；锚点节容器与行=' + ($anchorSec.Contains('[data-file-skeleton]') -and $anchorSec.Contains('[data-file-skeleton-row]')))

# 17 文件编码
$bytes = [System.IO.File]::ReadAllBytes($design)
$bom = ($bytes.Length -ge 3 -and $bytes[0] -eq 239 -and $bytes[1] -eq 187 -and $bytes[2] -eq 191)
$strict = New-Object System.Text.UTF8Encoding($false, $true)
$utf8 = $true
try { $null = $strict.GetString($bytes) } catch { $utf8 = $false }
$lf = -not $t.Contains([string][char]13)
Add-Check '17 文件编码' ((-not $bom) -and $utf8 -and $lf) ('BOM=' + $bom + '；UTF-8=' + $utf8 + '；LF=' + $lf)

$out = @('【结构核对】CHG-FILE-152 design.md')
foreach ($c in $checks) { $out += ('{0}：{1}；结论：{2}' -f $c.Name, $c.Evidence, $(if ($c.Ok) { '通过' } else { '不通过' })) }
$pass = @($checks | Where-Object { $_.Ok }).Count
$fail = @($checks | Where-Object { -not $_.Ok }).Count
$out += ('【结果】通过 ' + $pass + ' 项、不通过 ' + $fail + ' 项')
$out += ('【exit code】' + $(if ($fail -gt 0) { 1 } else { 0 }))
$out | Write-Output
$utf8NoBom = New-Object System.Text.UTF8Encoding($false)
[System.IO.File]::WriteAllText($log, (($out -join "`n") + "`n"), $utf8NoBom)
if ($fail -gt 0) { exit 1 } else { exit 0 }
```

实际输出摘要：17 项全部通过，末行「【结果】通过 17 项、不通过 0 项」，退出码 0。逐项中，组件八态 40 行、状态转移 17 行、几何规则 31 行七列齐全，选择器不合规 0 个、断点覆盖 375、768、1180、1600；重试与返回粗指针 44×44 行 1 行、权限入口几何行 2 行、竖条圆角 6px 行 1 行；令牌镜像 28/28 与 `tokens.css` 同名同值；可访问性七项 7/7 且含 1.4.3、1.4.11、2.4.11、2.5.8；待验证决策 4 条均含确认人与验证结果落地；非令牌圆角残留 0、类名选择器残留 0；自证日志路径为新路径、旧 `design/` 路径 0；设计 spec 编码为 UTF-8 无 BOM、LF。

### 对比度核对

命令原文，在结构核对之后运行，追加写入同一日志；期望值逐条抄自本文对比度表，改动任一比值时同步改命令。

```powershell
$ErrorActionPreference = 'Stop'
$log = 'E:\dsh_home\workspaces\agent\.tmp\CHG-FILE-152\design-selfcheck.log'
function Lin([double]$c) { $c = $c / 255; if ($c -le 0.04045) { return $c / 12.92 }; return [math]::Pow((($c + 0.055) / 1.055), 2.4) }
function Lum([string]$hex) {
  $h = $hex.TrimStart('#')
  $r = [Convert]::ToInt32($h.Substring(0, 2), 16)
  $g = [Convert]::ToInt32($h.Substring(2, 2), 16)
  $b = [Convert]::ToInt32($h.Substring(4, 2), 16)
  return 0.2126 * (Lin $r) + 0.7152 * (Lin $g) + 0.0722 * (Lin $b)
}
function Cr([string]$fg, [string]$bg) { $a = Lum $fg; $b = Lum $bg; if ($a -lt $b) { $x = $a; $a = $b; $b = $x }; return [math]::Round(($a + 0.05) / ($b + 0.05), 2) }
$pairs = @(
  @('文件名', '#16171B', '#FFFFFF', 17.91),
  @('元信息与说明', '#686B73', '#FFFFFF', 5.33),
  @('错误、不存在与无权限主文案', '#C43D49', '#FFFFFF', 5.11),
  @('产物徽标', '#3D3DE0', '#EEEEFC', 6.21),
  @('上传徽标', '#2A7354', '#EAF3EE', 5.04),
  @('工作区徽标', '#3A3C43', '#F4F3EF', 9.92),
  @('未选中筛选片文字', '#3A3C43', '#FFFFFF', 11.01),
  @('选中筛选片文字', '#FAF9F6', '#16171B', 17.01),
  @('重试按钮按下态文字', '#FAF9F6', '#3D3DE0', 6.78),
  @('权限申请按钮文字', '#3D3DE0', '#FFFFFF', 7.14)
)
$out = @('【对比度核对】CHG-FILE-152 design.md')
$fail = 0
$passText = 0
$min = 99
foreach ($p in $pairs) {
  $v = Cr $p[1] $p[2]
  $ok = ($v -ge 4.5) -and ([math]::Abs($v - $p[3]) -le 0.02)
  if ($ok) { $passText++ } else { $fail++ }
  if ($v -lt $min) { $min = $v }
  $out += ('{0}：{1} on {2} = {3}:1（设计表 {4}:1）{5}' -f $p[0], $p[1], $p[2], $v, $p[3], $(if ($ok) { 'PASS' } else { 'FAIL' }))
}
$focusV = Cr '#3D3DE0' '#FFFFFF'
$focusOk = ($focusV -ge 3)
if (-not $focusOk) { $fail++ }
$out += ('焦点环：{0}:1（阈值 3:1）{1}' -f $focusV, $(if ($focusOk) { 'PASS' } else { 'FAIL' }))
$lineV = Cr '#E6E4DE' '#FFFFFF'
$disabledV = Cr '#9A9CA4' '#FFFFFF'
$out += ('登记例外 2 条：未选中筛选片边框 {0}:1、禁用文字 {1}:1' -f $lineV, $disabledV)
$out += ('【结果】文本对比 {0}/{1} 达标，最低 {2}:1；焦点环 {3}:1；不通过 {4} 项' -f $passText, $pairs.Count, $min, $focusV, $fail)
$out | Write-Output
$utf8NoBom = New-Object System.Text.UTF8Encoding($false)
[System.IO.File]::AppendAllText($log, (($out -join "`n") + "`n"), $utf8NoBom)
$bytes = [System.IO.File]::ReadAllBytes($log)
$bom = ($bytes.Length -ge 3 -and $bytes[0] -eq 239 -and $bytes[1] -eq 187 -and $bytes[2] -eq 191)
$strict = New-Object System.Text.UTF8Encoding($false, $true)
$utf8Ok = $true
try { $null = $strict.GetString($bytes) } catch { $utf8Ok = $false }
$code = if ($fail -gt 0 -or $bom -or (-not $utf8Ok)) { 1 } else { 0 }
$tail = @(('【日志编码】BOM=' + $bom + '；UTF-8 可解码=' + $utf8Ok + '；首字节=0x' + $bytes[0].ToString('X2')), ('【exit code】' + $code))
$tail | Write-Output
[System.IO.File]::AppendAllText($log, (($tail -join "`n") + "`n"), $utf8NoBom)
exit $code
```

实际输出摘要：10 组文本对比全部不低于 4.5:1，最低 5.04:1（上传徽标）；焦点环 7.14:1；登记例外 2 条（未选中筛选片边框 1.27:1、禁用文字 2.74:1）；末行「【结果】文本对比 10/10 达标，最低 5.04:1；焦点环 7.14:1；不通过 0 项」，日志编码行「BOM=False；UTF-8 可解码=True；首字节=0xE3」，退出码 0。

### 结论

| 自证项 | 命令 | 实际输出摘要 | 退出码 | 落点 |
|---|---|---|---|---|
| 结构与一致性核对 | 见「结构与一致性核对」的 powershell 命令块 | 通过 17 项、不通过 0 项 | 0 | `.tmp/CHG-FILE-152/design-selfcheck.log`（覆盖写入） |
| 对比度核对 | 见「对比度核对」的 powershell 命令块 | 文本对比 10/10、焦点环 1/1、不通过 0 项 | 0 | 同上（追加写入） |

两项自证均通过，证据落点为 `.tmp/CHG-FILE-152/design-selfcheck.log`，日志为 UTF-8 无 BOM，含结构核对与对比度两段完整输出及各自退出码。未验证项为浏览器内的焦点序列、减少动效计算样式、粗指针命中区实测、四档截图与 401、403 权限态实测，已在可访问性表与「待验证的设计决策」标「待验证」，由前端实现后按几何表的采样点与容差复取，证据回填验收报告。
