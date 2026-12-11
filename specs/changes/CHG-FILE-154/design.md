# 变更设计 spec · CHG-FILE-154

| 字段 | 取值 |
|---|---|
| 变更号 | `CHG-FILE-154` |
| 文件类型 | `design` |
| owner 角色 | 设计 |
| 输入文件 | `specs/changes/CHG-FILE-154/product.md`、设计角色树入口 `specs/contract/design/INDEX.md`、`specs/contract/design/F04-文件与交付物/INDEX.md`、`specs/contract/design/F01-会话与消息/INDEX.md` |
| 更新时间 | `2026-12-11` |

product.md sha256：`775f43a20a4c1c9fd0bf93ee7e562fdc3717e8fd7c9fe676611662c3c6bba90f`

## 一、总体方案

### 设计依据

- 产品结论取自 `specs/changes/CHG-FILE-154/product.md` 第一部分「用户可见行为与结果」的九条与第二部分 `REQ-F04-001`、`AC-FILE-001-01` 至 `AC-FILE-001-06`，本文只引用编号与结论，不改写验收标准与固定文案。
- 沿用的长期设计结论见 `specs/contract/design/F01-会话与消息/INDEX.md`：`FP-F01-008` 规定右栏由 40 宽图标条与 280 内容区组成，`FP-F01-009` 规定右栏三标签、任务与交付物标签的加载/空/错误写法，以及四档断点只改面板宽度与浮层覆盖范围。本次在该标签组末尾追加第四个「文件」标签，壳体、选中与收起逻辑沿用。
- 现有设计材料见 `specs/contract/design/F04-文件与交付物/INDEX.md`：`FP-F04-001` 原为 `N/A：无现有设计材料`，本次为该功能点补设计材料；同分类其余五个功能点本次不动。
- 设计系统见 `DESIGN.md` v2 的色板、字号、圆角、对比度与动效规则；令牌取值以 `frontend/src/styles/tokens.css` 为唯一来源。`--rail` 在 `tokens.css:87` 定义为 300px、在 `tokens.css:175` 覆盖为 320px，本文取最终值 320px。
- 待确认项：产品 spec 的「待确认」为无。产品未定义 375 档右栏入口与 401/403 权限态，本文按防御规则给出界面并登记在第三部分「待验证的设计决策」，不新增产品需求。

### 设计目标与原则

- 目标一：右栏固定提供「文件」标签，点击后在右栏内打开文件页，文件行数与接口 `total` 一致（`AC-FILE-001-01`）。
- 目标二：每行显示文件名、大小、类型与时间，接口九字段在行 DOM 上完整落位（`AC-FILE-001-02`）。
- 目标三：筛选只出现产物、上传、工作区与全部四个选项，界面不可能产生第五个值（`AC-FILE-001-05` 的前端部分）。
- 目标四：无文件时空态 0 行且不显示总数；加载失败可重试且接口请求计数由 1 变 2；会话不存在显示「会话不存在」且不渲染空态（`AC-FILE-001-03`、`AC-FILE-001-04`、`AC-FILE-001-06`）。
- 原则一：复用右栏壳体与标签的选中、收起、抽屉逻辑，不新增路由、弹窗与第二套滚动容器。
- 原则二：组件八态描述组件，页面四态描述文件页，两处用同一套状态词，不混写。
- 原则三：本次不新增、不改值、不改作用域、不废弃任何设计令牌；新增几何值写在规则表里，不回写 `tokens.css`。
- 原则四：错误态写原因与下一步，可恢复错误给重试入口，不可恢复错误给返回入口，权限错误给联系入口。

### 页面与流程

- 页面：会话页右栏内的「文件」标签页，与概览、任务、交付物共用 `aside[aria-label="会话右栏"]` 容器与 `[role="region"]` 滚动区，不新增路由。1180 与 1600 档为右栏内面板，768 档为右栏抽屉，375 档右栏整块不渲染。
- 入口：右栏导航第四个按钮，`aria-label="文件"`，图标 `▦` 为装饰性（`aria-hidden="true"`），按钮恒定存在且可点，文件数为零时也不禁用。
- 主流程：用户选中会话后点击「文件」标签，面板切到文件页并向 `GET /api/sessions/{id}/files` 发一次请求，响应到达前显示两行骨架；成功后头部显示「共 N 个文件」，筛选条显示四个选项并选中「全部」，列表逐行渲染。
- 筛选分支：切换筛选项只在已加载的 `files` 数组上按 `kind` 过滤，不重新请求；过滤结果为空显示筛选空态，点「查看全部」回到「全部」并恢复列表。
- 退出与中断：再次点击已激活的「文件」标签收起右栏（既有行为）；点击其它标签切走并保留已加载内容，切回时保留旧行并重新请求，响应到达后替换，失败进入错误态；切换会话时文件页回到加载态并向新会话请求；收起右栏不销毁内容，重新展开不重复请求。
- 错误分支：请求返回 500 或网络失败进入可重试错误态；返回 404 进入会话不存在态；返回 401/403 进入无权限态。三种状态都在同一滚动区内替换列表，不与空态叠加。
- 草稿会话：尚未落库的会话不发送文件请求，显示「会话创建后可查看文件」的占位说明，不渲染空态节点，沿用概览对草稿会话的占位做法。

### 组件与状态

组件选型按复用、扩展、新建的顺序判断，结果如下表。组件登记键沿用 `frontend/src/components/manifest.json` 的 `name` 字段；该文件没有数字编号字段，本次不新造编号。

| 组件 | 选型 | 依据 | 登记名与变体 | 截图路径 |
|---|---|---|---|---|
| 右栏竖条按钮 | 扩展 | 四个标签共用 `components.css` 的 `.insp-rail button`，只加一个实例与两种取值，不另造按钮 | `RightPanel` 的 `tab-files` 变体 | `frontend/review/CHG-FILE-154/rail-tabs-{768,1180,1600}.png`（待验证） |
| 文件页 | 新建 | 现有 `DeliverablesTab` 按任务分组、每行只有名称与时间，不能承载类型徽标、大小与九字段；与 `TasksTab`、`DeliverablesTab` 同级放在右栏标签页层 | `FilesTab`，变体 `default` | `frontend/review/CHG-FILE-154/files-tab-{768,1180,1600}.png`（待验证） |
| 类型筛选条 | 扩展 | 复用 `.task-filter` 的 40 高条、24 高 chip、6 圆角与配色，作为文件页的 `files` 变体；任务筛选的四值语义不复用 | `FileFilterBar`，变体 `files` | `frontend/review/CHG-FILE-154/file-filter-{768,1180,1600}.png`（待验证） |
| 文件行 | 新建 | 现有 `DeliverableItem` 绑定下载动作与分组语义，30 高单行放不下类型徽标与大小；文件行只读，无预览与下载动作 | `FileRow`，变体 `two-line` | `frontend/review/CHG-FILE-154/file-row-{768,1180,1600}.png`（待验证） |
| 文件页状态块 | 新建 | 现有 `EmptyState`、`ErrorState` 的说明文字取 `--faint`（对 `--surface` 2.74:1），不满足 1.4.3；改公共组件会波及其它页面，因此在文件页内新建状态块 | `FilesTab` 内部块，用 `data-files-state` 区分 | 随 `files-tab` 截图（待验证） |

组件八态矩阵按默认、悬停、聚焦、按下、禁用、加载、空与错误逐态写，不适用态写理由。

| 组件 | 状态 | 触发条件 | 可见结果 | 断言 |
|---|---|---|---|---|
| 文件标签按钮 | 默认 | 文件标签未激活 | 28×28，透明底，图标 `--muted`，圆角 6px | `color` 等于 rgb(104,107,115)，`background-color` 透明 |
| 文件标签按钮 | 悬停 | 指针悬停未激活标签 | 底色 `--surface-2`，图标 `--ink-2` | `:hover` 时 `background-color` 等于 rgb(244,243,239)，`color` 等于 rgb(58,60,67) |
| 文件标签按钮 | 聚焦 | 键盘焦点落在标签 | 2px `--accent` 实线轮廓，偏移 2px | `outline-width` 2px，`outline-offset` 2px，轮廓对 `--surface` 对比 7.14:1 |
| 文件标签按钮 | 按下 | 点击未激活标签或再次点击激活标签 | 选中态为 `--accent-soft` 底、`--accent` 图标；再点激活标签收起面板，无独立瞬时态 | `aria-current="page"` 时 `background-color` 等于 rgb(238,238,252) |
| 文件标签按钮 | 禁用 | 不适用 | 文件标签恒定可点，零文件也不设 `aria-disabled` | 无 `aria-disabled` 属性 |
| 文件标签按钮 | 加载 | 不适用 | 标签不承载加载 | 加载由文件页骨架表达 |
| 文件标签按钮 | 空 | 不适用 | 空态由文件页状态块表达 | 标签外观不变 |
| 文件标签按钮 | 错误 | 不适用 | 错误由文件页状态块表达 | 标签外观不变 |
| 类型筛选项 | 默认 | 筛选项不是当前选中值 | 高 24px，左右内边距 8px，圆角 6px，`--surface-2` 底，10px `--muted` 字 | `background-color` 等于 rgb(244,243,239)，`color` 等于 rgb(104,107,115)，高度不小于 24px |
| 类型筛选项 | 悬停 | 指针悬停 | `--surface-3` 底，文字保持 `--muted` | `background-color` 等于 rgb(239,237,232)，对比 4.56:1 |
| 类型筛选项 | 聚焦 | 键盘 Tab 到筛选项 | 2px `--accent` 轮廓，偏移 2px | `outline-width` 2px，`outline-offset` 2px，对 `--surface` 对比 7.14:1 |
| 类型筛选项 | 按下 | 点击选中，与选中态同义 | `aria-pressed="true"`，`--accent-soft` 底、`--accent` 字 | `background-color` 等于 rgb(238,238,252)，`color` 等于 rgb(61,61,224)，对比 6.21:1 |
| 类型筛选项 | 禁用 | 不适用 | 四个筛选项恒定可选，不随数据量禁用 | 无 `disabled` 与 `aria-disabled` |
| 类型筛选项 | 加载 | 不适用 | 骨架由文件页承担，筛选条保持可读 | 加载中切换筛选只改内存筛选值 |
| 类型筛选项 | 空 | 不适用 | 空态由文件页状态块承担 | 筛选条保持显示与选中值 |
| 类型筛选项 | 错误 | 不适用 | 错误态由文件页状态块承担 | 筛选条保持显示与选中值 |
| 文件行 | 默认 | 文件页就绪且行在列表内 | 最小高 44px，上下内边距 8px，列间距 8px，下边框 1px 虚线 `--line-soft`（末行无）；徽标 34×18、圆角 4px、`--surface-2` 底、10px `--muted` 字；文件名 12px `--ink-2` 单行省略；元信息 10px `--muted`，时间用 `--mono` | 行高不小于 44px，文件名 `text-overflow` 为 ellipsis，元信息同时含大小与时间 |
| 文件行 | 悬停 | 不适用 | 行只读，产品非目标不含预览与下载 | 无 `:hover` 样式 |
| 文件行 | 聚焦 | 不适用 | 行与文本不可聚焦 | 无 `tabindex` |
| 文件行 | 按下 | 不适用 | 行无点击行为 | 无点击处理 |
| 文件行 | 禁用 | 不适用 | 列表只读，不提供单行禁用 | 无 `disabled` 语义 |
| 文件行 | 加载 | 不适用 | 加载由文件页两行骨架承担 | 骨架行沿用 44px 行高 |
| 文件行 | 空 | 不适用 | 空由文件页空态块承担 | 列表不渲染行 |
| 文件行 | 错误 | 不适用 | 错误由文件页错误态承担 | 列表不渲染行 |

事件到状态的转移逐行写事件、前置状态、目标状态与副作用，未定义转移的事件保持原状态。

| 事件 | 前置状态 | 目标状态 | 副作用 |
|---|---|---|---|
| 点击未激活的「文件」标签 | 其它标签激活或右栏收起 | 加载 | 记录筛选为「全部」；展开右栏；发一次请求；焦点留在标签按钮 |
| 请求成功且 files 非空 | 加载 | 就绪 | 头部显示「共 N 个文件」；渲染行 |
| 请求成功且 total=0、files 为空 | 加载 | 空（首次为空） | 头部计数置空；0 行；渲染空态块 |
| 请求失败 500 或网络失败 | 加载 | 错误（可重试） | 0 行；`role="alert"`；保留当前筛选 |
| 请求失败 404 | 加载 | 错误（不可恢复） | 固定显示「会话不存在」；0 行；不渲染空态 |
| 请求失败 401 或 403 | 加载 | 权限 | 显示联系入口与返回入口；0 行；不渲染空态 |
| 点击「重试」 | 错误（可重试） | 加载 | 请求计数加一；错误块替换为骨架 |
| 点击筛选项 | 就绪或空（筛选为空） | 就绪或空（筛选为空） | 不发请求；按 `kind` 过滤；头部计数改为 `n / {total}`；列表回顶 |
| 点击已激活的「文件」标签 | 任意 | 同状态 | 收起右栏，内容保留，不发请求 |
| 切换会话 | 任意 | 加载 | 清空上一会话的行；向新会话发一次请求 |
| 点击「刷新」 | 空（首次为空） | 加载 | 请求计数加一；保留筛选 |
| 点击「查看全部」 | 空（筛选为空） | 就绪 | 筛选切回「全部」；不发请求 |
| 点击「返回会话列表」 | 错误（不可恢复）或权限 | 同状态 | 焦点移到左栏会话树 `div[data-session-id][role="button"]` 的当前行；右栏状态不变 |

文件行九字段全部落到行 DOM，可见的只有产品要求的四项，其余五项以 data 属性承载，供 `FP-F04-004` 的预览与下载使用。

| 接口字段 | 行内落点 | 展示规则 |
|---|---|---|
| `id` | `li[data-file-id]` | 不显示 |
| `kind` | `[data-file-kind]` 徽标 | artifact 显示产物、upload 显示上传、workspace 显示工作区；未知值显示原值，只在「全部」下可见，不新增筛选项 |
| `name` | `[data-file-name]` 与 `title` | 单行省略，完整文件名在 `title` |
| `mime` | `data-mime` | 不显示 |
| `size` | `[data-file-size]` | 按 AC-FILE-001-02 统一保留 1 位小数：`formatFileSize` 换算为 B/KB/MB 后以 `toFixed(1)` 输出，例如 `512.0 B`、`1.5 KB`、`2.0 MB`，与 0.1 容差一致 |
| `createdAt` | `[data-file-time]` 与 `<time datetime>` | 24 小时制：同年显示 `MM-DD HH:MM`，跨年显示 `YYYY-MM-DD HH:MM` |
| `source` | `data-source` | 不显示 |
| `previewUrl` | `data-preview-url` | 不显示，作为 `FP-F04-004` 的预览地址 |
| `downloadUrl` | `data-download-url` | 不显示，作为 `FP-F04-004` 的下载地址 |

### 空态、加载、错误与权限

文件页的加载、空、错误与权限四态各写触发条件与界面表现，空态分首次为空与筛选为空两种，无权限单独成态并写联系入口。

| 页面状态 | 触发条件 | 界面表现 |
|---|---|---|
| 加载 | 首次进入文件标签、切换会话、点击重试或刷新 | 两行骨架，行高 44px、圆角 6px、`--surface-2` 底；容器 `role="status"` 且 `aria-label="文件加载中"`；头部计数位置显示「加载中」；不渲染空态 |
| 空（首次为空） | `ok=true`、`total=0`、`files=[]` | 状态块标题「本会话还没有文件」，说明「产物、上传与工作区文件会显示在这里。」，按钮「刷新」；头部不显示计数；0 行 |
| 空（筛选为空） | `files` 非空但当前 `kind` 过滤后为 0 | 状态块标题「没有符合条件的文件」，说明「当前筛选下没有文件，切回「全部」查看其它类型。」，按钮「查看全部」；头部显示 `0 / {total} 个文件`；0 行 |
| 错误（可重试） | 500 或网络失败 | 状态块 `role="alert"`，标题「文件加载失败」，说明「网络异常或服务暂时不可用，请稍后重试。」，按钮「重试」；不展示错误码原文；0 行 |
| 错误（不可恢复） | 404 | 状态块 `role="alert"`，标题「会话不存在」，说明「该会话可能已被删除，返回会话列表后重新选择。」，按钮「返回会话列表」；不提供重试；不渲染空态节点 |
| 权限 | 401 或 403 | 状态块 `role="alert"`，标题「无权限查看该会话的文件」，说明「请联系会话所有者或管理员申请权限后重试。」，按钮「返回会话列表」；不提供重试；不渲染空态节点 |

空态的主行动各有去处：首次为空给「刷新」，筛选为空给「查看全部」，两者都不改变会话或路由。无权限与不存在是两种不同提示，避免用同一条文案泄露资源是否存在；无权限态写明联系谁，不可恢复错误态写明返回入口。

### 令牌与可访问性

令牌取值以 `frontend/src/styles/tokens.css` 为唯一来源，本文的令牌镜像是该文件同名声明的子集，取值逐项一致。本次界面调整不涉及令牌新增、改值、改作用域与废弃，`token-change.md` 记 `N/A：本次无令牌新增、改值、改作用域与废弃；批准人：设计；日期：2026-12-11`。

| 令牌 | `$type` | `$value` | 本次用途 | 取值来源 |
|---|---|---|---|---|
| `--surface` | `color` | `#FFFFFF` | 右栏面板、筛选条与行底色 | `tokens.css:5` |
| `--surface-2` | `color` | `#F4F3EF` | 筛选项默认底、徽标底、骨架底、标签悬停底 | `tokens.css:6` |
| `--surface-3` | `color` | `#EFEDE8` | 筛选项悬停底 | `tokens.css:7` |
| `--line` | `color` | `#E6E4DE` | 状态块虚线边框 | `tokens.css:10` |
| `--line-soft` | `color` | `#EFEDE8` | 筛选条与行的分隔线 | `tokens.css:11` |
| `--ink` | `color` | `#16171B` | 文件页头部标题 | `tokens.css:14` |
| `--ink-2` | `color` | `#3A3C43` | 文件名、空态标题、标签悬停图标 | `tokens.css:15` |
| `--muted` | `color` | `#686B73` | 元信息、说明文字、筛选项与徽标文字、标签默认图标 | `tokens.css:16` |
| `--accent` | `color` | `#3D3DE0` | 选中筛选项文字、焦点轮廓、激活标签图标 | `tokens.css:20` |
| `--accent-soft` | `color` | `#EEEEFC` | 选中筛选项与激活标签底色 | `tokens.css:21` |
| `--danger` | `color` | `#C43D49` | 错误、会话不存在与无权限标题 | `tokens.css:27` |
| `--mono` | `fontFamily` | `Consolas, "SF Mono", monospace` | 行内时间 | `tokens.css:35` |
| `--r-4` | `dimension` | `4px` | 类型徽标圆角 | `tokens.css:38` |
| `--r-6` | `dimension` | `6px` | 标签按钮、筛选项、骨架行圆角 | `tokens.css:39` |
| `--r-8` | `dimension` | `8px` | 状态块圆角 | `tokens.css:40` |
| `--sp-4` | `dimension` | `4px` | 筛选条列间距与标签按钮间距 | `tokens.css:64` |
| `--sp-8` | `dimension` | `8px` | 筛选项内边距、行内边距与列间距 | `tokens.css:65` |
| `--sp-12` | `dimension` | `12px` | 文件页区域内边距 | `tokens.css:66` |
| `--sp-16` | `dimension` | `16px` | 状态块内边距 | `tokens.css:67` |
| `--font-10` | `dimension` | `10px` | 筛选项、徽标、元信息、状态块按钮 | `tokens.css:99` |
| `--font-11` | `dimension` | `11px` | 状态块说明 | `tokens.css:101` |
| `--font-12` | `dimension` | `12px` | 文件名、状态块标题 | `tokens.css:102` |
| `--font-14` | `dimension` | `14px` | 标签按钮图标 | `tokens.css:106` |
| `--size-24` | `dimension` | `24px` | 筛选项最小高度 | `tokens.css:119` |
| `--size-28` | `dimension` | `28px` | 标签按钮与状态块按钮最小尺寸 | `tokens.css:121` |
| `--size-96` | `dimension` | `96px` | 状态块最小高度 | `tokens.css:134` |
| `--space-6` | `dimension` | `6px` | 状态块行间距 | `tokens.css:155` |
| `--space-14` | `dimension` | `14px` | 文件页区域内边距与筛选条内边距 | `tokens.css:157` |
| `--rail` | `dimension` | `320px` | 1180 与 1600 档右栏整栏宽 | `tokens.css:175`（`tokens.css:87` 定义 300px，L175 覆盖） |
| `--rail-task-panel` | `dimension` | `280px` | 右栏面板宽 | `tokens.css:176` |
| `--rail-strip` | `dimension` | `40px` | 768 档收起后的图标条宽 | `tokens.css:177` |

镜像与 `tokens.css` 逐项同名同值，`--rail` 取 L175 的覆盖值 320px。`--insp-rail-w` 定义在 `components.css:202`，不是设计令牌，几何表直接写 40px，不进入镜像。

几何与视觉规则按下表逐条写选择器、属性、数值、单位、断点、采样点与容差；数值为令牌表达式时，单位列写令牌解析后的单位。

| 选择器 | 属性 | 数值 | 单位 | 断点 | 采样点 | 容差 |
|---|---|---|---|---|---|---|
| `aside[aria-label="会话右栏"]` | `width` | `var(--rail)` | px | 1180、1600 | 1440×900 视口，取 `getBoundingClientRect().width` | 0 px |
| `aside[aria-label="会话右栏"]` | `width` | 40 | px | 768（细指针） | 900×900 视口，抽屉收起态，取 rect.width，来源 `--insp-rail-w`（`components.css:202`） | 0 px |
| `aside[aria-label="会话右栏"][data-collapsed="true"]` | `width` | `var(--rail-strip)` | px | 1180、1600 | 收起点后取 rect.width | 0 px |
| `aside[aria-label="会话右栏"]` | `display` | `none` | — | 375 | 375×812 视口，取 `getComputedStyle().display` | 值等于 none |
| `[role="region"][aria-label="文件"]` | `width` | `var(--rail-task-panel)` | px | 768、1180、1600 | 同档视口，取 region 宽度 | 0 px |
| `[role="region"][aria-label="文件"]` | `padding-block` | `var(--sp-12)` | px | 768、1180、1600 | 取 `getComputedStyle().paddingTop` | 0 px |
| `[role="region"][aria-label="文件"]` | `padding-inline` | `var(--space-14)` | px | 768、1180、1600 | 取 `getComputedStyle().paddingLeft` | 0 px |
| `[role="region"][aria-label="文件"]` | `scroll-padding-top` | 48 | px | 768、1180、1600 | 取计算样式 | 0 px |
| `nav[aria-label="右栏导航"] button[data-tab="files"]` | `width` | `var(--size-28)` | px | 768、1180、1600 | 取 `getBoundingClientRect().width` | 0 px |
| `nav[aria-label="右栏导航"] button[data-tab="files"]` | `height` | `var(--size-28)` | px | 768、1180、1600 | 取 rect.height | 0 px |
| `nav[aria-label="右栏导航"] button[data-tab="files"]` | `width` | 44 | px | 768、1180、1600（`pointer: coarse`） | 触屏模拟后取 rect.width | 0 px |
| `nav[aria-label="右栏导航"] button[data-tab="files"]` | `height` | 44 | px | 768、1180、1600（`pointer: coarse`） | 触屏模拟后取 rect.height | 0 px |
| `nav[aria-label="右栏导航"] button[data-tab="files"]` | `border-radius` | `var(--r-6)` | px | 768、1180、1600 | 取计算样式 | 0 px |
| `nav[aria-label="右栏导航"] button[data-tab="files"]` | `font-size` | `var(--font-14)` | px | 768、1180、1600 | 取计算样式 | 0 px |
| `nav[aria-label="右栏导航"] button[data-tab="files"]` | `color` | `var(--muted)` | 颜色令牌 | 768、1180、1600 | 取计算样式，与 `--muted` 的 #686B73 一致 | 0 |
| `nav[aria-label="右栏导航"] button[data-tab="files"]` | `background-color` | `var(--surface-2)` | 颜色令牌 | 768、1180、1600（`:hover`） | 悬停后取计算样式，与 #F4F3EF 一致 | 0 |
| `nav[aria-label="右栏导航"] button[data-tab="files"]` | `color` | `var(--ink-2)` | 颜色令牌 | 768、1180、1600（`:hover`） | 悬停后与 #3A3C43 一致 | 0 |
| `nav[aria-label="右栏导航"] button[data-tab="files"]` | `background-color` | `var(--accent-soft)` | 颜色令牌 | 768、1180、1600（`[aria-current="page"]`） | 选中后与 #EEEEFC 一致 | 0 |
| `nav[aria-label="右栏导航"] button[data-tab="files"]` | `color` | `var(--accent)` | 颜色令牌 | 768、1180、1600（`[aria-current="page"]`） | 选中后与 #3D3DE0 一致 | 0 |
| `nav[aria-label="右栏导航"] button[data-tab="files"]` | `outline-width` | 2 | px | 768、1180、1600（`:focus-visible`） | 键盘聚焦后取计算样式 | 0 px |
| `nav[aria-label="右栏导航"] button[data-tab="files"]` | `outline-offset` | 2 | px | 768、1180、1600（`:focus-visible`） | 键盘聚焦后取计算样式 | 0 px |
| `[role="group"][aria-label="文件类型筛选"]` | `min-height` | 40 | px | 768、1180、1600 | 取 rect.height | 0 px |
| `[role="group"][aria-label="文件类型筛选"]` | `padding-inline` | `var(--space-14)` | px | 768、1180、1600 | 取计算样式 | 0 px |
| `[role="group"][aria-label="文件类型筛选"]` | `margin-inline` | calc(`var(--space-14)` * -1) | px | 768、1180、1600 | 取计算样式 | 0 px |
| `[role="group"][aria-label="文件类型筛选"]` | `border-bottom-width` | 1 | px | 768、1180、1600 | 取计算样式 | 0 px |
| `[role="group"][aria-label="文件类型筛选"]` | `column-gap` | `var(--sp-4)` | px | 768、1180、1600 | 取计算样式 | 0 px |
| `[role="group"][aria-label="文件类型筛选"] button` | `min-height` | `var(--size-24)` | px | 768、1180、1600 | 取 rect.height | 0 px |
| `[role="group"][aria-label="文件类型筛选"] button` | `min-height` | 44 | px | 768、1180、1600（`pointer: coarse`） | 触屏模拟后取 rect.height | 0 px |
| `[role="group"][aria-label="文件类型筛选"] button` | `padding-inline` | `var(--sp-8)` | px | 768、1180、1600 | 取计算样式 | 0 px |
| `[role="group"][aria-label="文件类型筛选"] button` | `border-radius` | `var(--r-6)` | px | 768、1180、1600 | 取计算样式 | 0 px |
| `[role="group"][aria-label="文件类型筛选"] button` | `font-size` | `var(--font-10)` | px | 768、1180、1600 | 取计算样式 | 0 px |
| `[role="group"][aria-label="文件类型筛选"] button` | `background-color` | `var(--surface-2)` | 颜色令牌 | 768、1180、1600 | 与 #F4F3EF 一致 | 0 |
| `[role="group"][aria-label="文件类型筛选"] button` | `color` | `var(--muted)` | 颜色令牌 | 768、1180、1600 | 与 #686B73 一致 | 0 |
| `[role="group"][aria-label="文件类型筛选"] button` | `background-color` | `var(--surface-3)` | 颜色令牌 | 768、1180、1600（`:hover`） | 悬停后与 #EFEDE8 一致 | 0 |
| `[role="group"][aria-label="文件类型筛选"] button` | `background-color` | `var(--accent-soft)` | 颜色令牌 | 768、1180、1600（`[aria-pressed="true"]`） | 选中后与 #EEEEFC 一致 | 0 |
| `[role="group"][aria-label="文件类型筛选"] button` | `color` | `var(--accent)` | 颜色令牌 | 768、1180、1600（`[aria-pressed="true"]`） | 选中后与 #3D3DE0 一致 | 0 |
| `[role="region"][aria-label="文件"] li[data-file-id]` | `min-height` | 44 | px | 768、1180、1600 | 取 rect.height | 0 px |
| `[role="region"][aria-label="文件"] li[data-file-id]` | `padding-block` | `var(--sp-8)` | px | 768、1180、1600 | 取计算样式 | 0 px |
| `[role="region"][aria-label="文件"] li[data-file-id]` | `column-gap` | `var(--sp-8)` | px | 768、1180、1600 | 取计算样式 | 0 px |
| `[role="region"][aria-label="文件"] li[data-file-id]` | `border-bottom-width` | 1 | px | 768、1180、1600 | 取计算样式 | 0 px |
| `[role="region"][aria-label="文件"] li[data-file-id]` | `border-bottom-color` | `var(--line-soft)` | 颜色令牌 | 768、1180、1600 | 与 #EFEDE8 一致 | 0 |
| `[data-file-kind]` | `width` | 34 | px | 768、1180、1600 | 取 rect.width | 0 px |
| `[data-file-kind]` | `height` | 18 | px | 768、1180、1600 | 取 rect.height | 0 px |
| `[data-file-kind]` | `border-radius` | `var(--r-4)` | px | 768、1180、1600 | 取计算样式 | 0 px |
| `[data-file-kind]` | `font-size` | `var(--font-10)` | px | 768、1180、1600 | 取计算样式 | 0 px |
| `[data-file-kind]` | `background-color` | `var(--surface-2)` | 颜色令牌 | 768、1180、1600 | 与 #F4F3EF 一致 | 0 |
| `[data-file-kind]` | `color` | `var(--muted)` | 颜色令牌 | 768、1180、1600 | 与 #686B73 一致 | 0 |
| `[data-file-name]` | `font-size` | `var(--font-12)` | px | 768、1180、1600 | 取计算样式 | 0 px |
| `[data-file-name]` | `color` | `var(--ink-2)` | 颜色令牌 | 768、1180、1600 | 与 #3A3C43 一致 | 0 |
| `[data-file-name]` | `text-overflow` | `ellipsis` | — | 768、1180、1600 | 构造超长文件名，看行尾省略号 | 末尾出现省略号 |
| `[data-file-meta]` | `font-size` | `var(--font-10)` | px | 768、1180、1600 | 取计算样式 | 0 px |
| `[data-file-meta]` | `color` | `var(--muted)` | 颜色令牌 | 768、1180、1600 | 与 #686B73 一致 | 0 |
| `[data-file-time]` | `font-family` | `var(--mono)` | 字体令牌 | 768、1180、1600 | 取计算样式 | 与 Consolas 字体栈一致 |
| `[data-files-state]` | `min-height` | `var(--size-96)` | px | 768、1180、1600 | 取 rect.height | 0 px |
| `[data-files-state]` | `padding` | `var(--sp-16)` | px | 768、1180、1600 | 取计算样式 | 0 px |
| `[data-files-state]` | `border` | 1px dashed `var(--line)` | px | 768、1180、1600 | 取计算样式 | 0 px |
| `[data-files-state]` | `border-radius` | `var(--r-8)` | px | 768、1180、1600 | 取计算样式 | 0 px |
| `[data-files-state]` | `row-gap` | `var(--space-6)` | px | 768、1180、1600 | 取计算样式 | 0 px |
| `[data-state-title]` | `font-size` | `var(--font-12)` | px | 768、1180、1600 | 取计算样式 | 0 px |
| `[data-files-state="empty"] [data-state-title]` | `color` | `var(--ink-2)` | 颜色令牌 | 768、1180、1600 | 与 #3A3C43 一致 | 0 |
| `[data-files-state="error"] [data-state-title]`, `[data-files-state="not-found"] [data-state-title]`, `[data-files-state="no-permission"] [data-state-title]` | `color` | `var(--danger)` | 颜色令牌 | 768、1180、1600 | 与 #C43D49 一致 | 0 |
| `[data-state-desc]` | `font-size` | `var(--font-11)` | px | 768、1180、1600 | 取计算样式 | 0 px |
| `[data-state-desc]` | `color` | `var(--muted)` | 颜色令牌 | 768、1180、1600 | 与 #686B73 一致 | 0 |
| `[data-state-action]` | `min-height` | `var(--size-28)` | px | 768、1180、1600 | 取 rect.height | 0 px |
| `[data-state-action]` | `min-height` | 44 | px | 768、1180、1600（`pointer: coarse`） | 触屏模拟后取 rect.height | 0 px |
| `[data-state-action]` | `font-size` | `var(--font-10)` | px | 768、1180、1600 | 取计算样式 | 0 px |
| `[data-files-state="loading"] [data-skeleton-row]` | `min-height` | 44 | px | 768、1180、1600 | 取 rect.height | 0 px |
| `[data-files-state="loading"] [data-skeleton-row]` | `border-radius` | `var(--r-6)` | px | 768、1180、1600 | 取计算样式 | 0 px |
| `[data-files-state="loading"] [data-skeleton-row]` | `background-color` | `var(--surface-2)` | 颜色令牌 | 768、1180、1600 | 与 #F4F3EF 一致 | 0 |
| `[data-files-state="loading"]` | `row-gap` | `var(--sp-8)` | px | 768、1180、1600 | 取计算样式 | 0 px |

可访问性按七项检查逐项给结论与证据落点，未产出的证据标「待验证」。

| 项 | WCAG 2.2 | 设计结论 | 证据落点 |
|---|---|---|---|
| 键盘操作 | 2.1.1、2.1.2、2.4.3 | 主路径只需 Tab、Shift+Tab、Enter、Space、Esc：Tab 依次经过四个标签按钮、收起按钮、四个筛选项与状态块按钮，抽屉档还经过关闭按钮；Enter 或 Space 激活按钮；抽屉档 Esc 关闭右栏，焦点留在触发标签，焦点不困在浮层内。运行时焦点序列尚未产出。 | 待验证：`frontend/review/CHG-FILE-154/focus-sequence.txt` |
| 焦点可见 | 2.4.7、2.4.11 | 轮廓 2px `--accent`、偏移 2px，对 `--surface` 对比 7.14:1；滚动容器设 `scroll-padding-top:48px`，保证状态块按钮获得焦点时不被 sticky 筛选条遮挡，可见面积不小于 90%。运行时截图尚未产出。 | 计算值见 `.tmp/CHG-FILE-154/design-selfcheck.log`；截图待验证 |
| 可访问名称 | 4.1.2 | 文件标签 `aria-label="文件"`；筛选容器 `aria-label="文件类型筛选"`，四个筛选项以可见文本为名称；区域标签为「文件」；每个交互元素名称非空。无障碍树快照尚未产出。 | 待验证：`frontend/review/CHG-FILE-154/a11y-files.json` |
| 对比度 | 1.4.3、1.4.11 | 文件名 `--ink-2` 对 `--surface` 11.01:1；元信息与说明 `--muted` 对 `--surface` 5.33:1；筛选项默认 4.80:1、悬停 4.56:1；选中项 6.21:1；错误标题 5.11:1；焦点轮廓 7.14:1。正文与图标阈值分别为 4.5:1 与 3:1。 | `.tmp/CHG-FILE-154/design-selfcheck.log`（脚本真跑，见文末「自证」） |
| 错误识别 | 3.3.1、3.3.3 | 错误态写原因与下一步，`role="alert"`，同时用文字标题与说明，不只靠颜色；重试后仍失败保持同一提示并保留筛选。错误路径截图尚未产出。 | 待验证：`frontend/review/CHG-FILE-154/files-error.png` |
| 减少动效 | 2.3.3 | 文件页不新增动画与过渡，骨架静态；右栏宽度沿用既有 `transition:none`；`prefers-reduced-motion: reduce` 下非必要动画时长为 0s。计算样式尚未测量。 | 待验证：实现后计算样式记录 |
| 目标尺寸 | 2.5.8 | 标签按钮 28×28、粗指针 44×44；筛选项高 24、粗指针 44；状态块按钮高 28、粗指针 44；均不小于 24×24，主操作与触控目标不小于 44×44。四档实测尚未产出。 | 待验证：`frontend/review/CHG-FILE-154/target-size-{375,768,1180,1600}.png` |

文本放大 200% 时标题、说明与按钮允许换行，行与状态块用 `min-height`，右栏只竖向滚动；该结论的运行时证据待验证。

### 设计约束

- 组件体系：只用右栏既有壳体与 `components.css` 的 `insp-*`、`task-*` 尺寸，不引入第三方 UI 库（来源：`DESIGN.md` 第 1 节）。
- 品牌规范：暖纸底、墨色文字、靛蓝只用于选中、焦点与进行中；不用渐变、发光与玻璃拟态（来源：`DESIGN.md` 第 2 节与第 7 节）。
- 令牌：不新增、不改值、不改作用域；新增几何值以本文规则表为准，不写进 `tokens.css`。
- 断点：沿用 375、768、1180、1600 四档；375 档右栏整块不渲染是既有规则（`components.css:416-418`），文件入口在该档不可达。
- 字号：10、11、12、14px 在 768、1180、1600 三档不变化，断点只改宽度与粗指针下的触控尺寸。
- 粗指针：竖条按钮与筛选项按 44×44 放大，右栏竖条宽沿用既有 `--insp-rail-w` 从 40px 到 48px 的规则（`components.css:1131`），本变更不改壳体宽度。
- 视觉基线：竖条按钮默认色由 `--faint` 改为 `--muted`，并新增 hover 底色，四个标签同时变化；既有概览、任务、交付物三标签的外观随之改变，四档截图基线需重采。
- 全局区域：不改 `.insp-foot` 的「任务 N · 交付物 M」文案，文件数只在文件页头部显示；不改三个既有标签的选中、收起与抽屉逻辑，只扩展按钮外观。
- 分页：文件页不分页、不虚拟滚动，只渲染一次响应里的 `files` 数组；`total` 只用于头部计数与空态判定，分页交互不在本次范围。
- 文案：「会话不存在」在页面显示；「kind 只支持 artifact|upload|workspace」只在接口错误体里出现，界面不展示，因为界面请求不带 `kind` 参数，筛选在客户端完成。
- 可访问性：不新增自定义快捷键；焦点、对比度、目标尺寸与减少动效按第七节七项结论执行。
- 文本放大：200% 字号下不截断、不重叠、不出现页面横向滚动；行与状态块用 `min-height`，允许文字换行。

## 二、设计点与页面、交互说明

### 设计点承接表

| 需求点编号 | 设计点 | 页面或组件 | 交互说明 | 依赖 |
|---|---|---|---|---|
| `REQ-F04-001` | 右栏第四个「文件」标签与文件页入口 | `RightPanel`、`FilesTab` | 点标签切到文件页并请求一次；再点收起；其它标签切走再切回时保留旧行并重新请求；768 档从竖条打开抽屉；375 档右栏不渲染 | `AC-FILE-001-01`；`FP-F01-009` 的三标签壳体 |
| `REQ-F04-001` | 类型筛选四值 | `FileFilterBar` | 产物、上传、工作区、全部四项，默认全部，选中项 `aria-pressed=true`；切换不发请求；界面不出现第五个值 | `AC-FILE-001-05`；`product.md` 第二部分的类型约束 |
| `REQ-F04-001` | 文件行九字段展示 | `FileRow` | 两行布局：徽标与文件名一行，大小与时间一行；大小保留 1 位小数、时间格式固定；其余五字段以 data 属性落位 | `AC-FILE-001-02`；大小与时间格式规则 |
| `REQ-F04-001` | 空态 | `FilesTab` | 首次为空显示说明与「刷新」，不显示总数；筛选为空显示「没有符合条件的文件」与「查看全部」 | `AC-FILE-001-03` |
| `REQ-F04-001` | 加载失败与重试 | `FilesTab` | 500 或网络失败进入错误态，点「重试」回到加载并发起第二次请求，请求计数由 1 变 2 | `AC-FILE-001-04`；请求去重规则 |
| `REQ-F04-001` | 会话不存在与无权限 | `FilesTab` | 404 显示「会话不存在」与返回入口，不渲染空态；401 或 403 显示联系入口与返回入口 | `AC-FILE-001-06`；产品未定义权限态，按防御规则 |
| `REQ-F04-001` | 非法 kind 的界面侧约束 | `FileFilterBar` | 界面请求不带 `kind` 参数，筛选在客户端完成，因此请求不会带 `docx`；接口 400 的固定文案由 `tech.md` 定义，界面不展示 | `AC-FILE-001-05`；架构接口契约 |

### 交给架构的输入

- 数据依赖：文件页消费 `GET /api/sessions/{id}/files` 的 `ok`、`total`、`files[]`，`files[]` 每项九字段；响应形状、错误码与状态码由 `tech.md` 定义，设计只约定消费方式。
- 错误语义：404 必须带 `error.message="会话不存在"`，前端据此进入不可恢复态；非法 `kind` 必须返回 400 且 `error.message` 逐字为「kind 只支持 artifact|upload|workspace」；两者在 `tech.md` 固定，前端不改文案。
- 请求次数：进入文件标签发一次请求，同一会话同一进行中的请求复用；重试与刷新强制发新请求；切换筛选不发请求。`AC-FILE-001-04` 的 1 变 2 依赖这条约定。
- 数据状态：文件页数据放在会话级状态（与 `app.tsx` 的 `tabDeliverables*` 同级），切换标签只卸载视图不丢数据，切回时先显示旧行再请求；收起右栏不触发请求。
- 面板头部：头部计数按活动标签分支，文件标签显示「共 N 个文件」、`n / {total}` 或「加载中」，空态与错误态置空。
- 标签扩展：`RightTab` 联合类型追加 `'files'`，`RIGHT_TABS` 末尾追加 `{ key: 'files', label: '文件', icon: '▦' }`；`selectTab`、收起记忆、抽屉与 Esc 逻辑不改。
- 组件与样式落点：新增 `FilesTab`、`FileFilterBar`、`FileRow` 与 `data-files-state` 局部样式；竖条按钮扩为四标签并新增 `tab-files` 变体的默认色与 hover；不改 `.insp-foot`。
- 可访问性落点：`[role="region"]` 的 `aria-label` 随活动标签取「概览」「任务」「交付物」「文件」；筛选容器 `role="group" aria-label="文件类型筛选"`；加载与空态用 `role="status"`，错误态用 `role="alert"`；滚动容器设 `scroll-padding-top:48px`。

## 三、回写长期 spec 方案

### 回写目标章节

- `specs/contract/design/F04-文件与交付物/INDEX.md`：把「功能点清单」中 `FP-F04-001` 的「本角色材料」由 `N/A：无现有设计材料，批准人：用户` 改为指向本文件；新增「功能点概要」小节 `### FP-F04-001 会话文件页`，写设计目标、关键交互与来源，组织方式照同角色树 `F01` 分类 INDEX 的写法。
- 同文件「本层范围」由「6 个功能点全部 N/A」改为「6 个功能点，`FP-F04-001` 已有设计材料，其余 5 个 N/A」；首部版本由 `v1.0` 改为 `v1.1`，最近变更号改为 `CHG-FILE-154`，更新时间写回写当天，「变更历史」追加一行。
- `specs/contract/design/INDEX.md`：分类清单 `F04` 行的「本角色材料」同步为「6 个功能点，`FP-F04-001` 已有设计材料」；首部版本由 `v1.0` 改为 `v1.1`，最近变更号与更新时间同步，「变更历史」追加一行。
- `specs/contract/design/F01-会话与消息/INDEX.md`：功能点清单 `FP-F01-009` 的摘要由「右栏三标签」改为「右栏四标签」，功能点概要 `### FP-F01-009` 补第四个文件标签与竖条按钮默认色由 `--faint` 改为 `--muted`、新增 hover 底色的结论；首部版本由 `v1.0` 改为 `v1.1`，最近变更号与更新时间同步，「变更历史」追加一行。

### 待验证的设计决策

- 375 档入口不可达：产品只要求右栏固定提供「文件」标签，既有规则（`components.css:416-418`）在该档整块隐藏右栏，移动端入口是否补由产品决定；验证方式是 375 视口走查确认右栏不渲染、768 视口确认抽屉内文件页可达；确认前按既有规则处理，不影响桌面档的 `AC-FILE-001-01`。确认人：产品 owner（是否补移动端入口）与设计 owner（断点规则沿用 `FP-F01-008`）。验证结果落地：`specs/changes/CHG-FILE-154/product.md` 的「范围与非目标」一节（产品裁定结论）、`specs/contract/design/F01-会话与消息/INDEX.md` 的 `FP-F01-008` 功能点概要断点条与本文「页面与流程」的 375 档条目；走查截图落 `frontend/review/CHG-FILE-154/entry-375.png`。
- 401 或 403 无权限态：产品未定义权限分级与文案；验证方式是架构在 `tech.md` 的「接口与错误契约」一节确认鉴权错误码与响应体，若接口不会返回 401 或 403，该状态改为通用可重试错误态；确认前按防御规则保留联系与返回入口。确认人：架构 owner（错误码与鉴权语义）。验证结果落地：`specs/changes/CHG-FILE-154/tech.md` 的「接口与错误契约」一节与 `specs/changes/CHG-FILE-154/frontend.md` 的「状态与异常」一节；若改判，本文「空态、加载、错误与权限」表与状态转移表的权限行同步改。
- 竖条按钮外观扩展：默认色由 `--faint` 改为 `--muted`，并新增 hover 底色，会让概览、任务、交付物三个既有标签的外观随本次变化；验证方式是四档截图评审确认接受，并重采三项既有标签的视觉基线。确认人：产品 owner（既有界面外观变化的接受度）与验收 owner（截图评审签字）。验证结果落地：`docs/testing/ACCEPT-CHG-FILE-154-<YYYYMMDD>.md` 的「2 测试结果」一节、`frontend/review/CHG-FILE-154/rail-tabs-{768,1180,1600}.png` 与 `specs/contract/design/F01-会话与消息/INDEX.md` 的 `FP-F01-009` 功能点概要。
- 文件行两行 44px 与交付物行 30px 的密度差异：验证方式是 768 与 1180 两档同屏截图对照，确认右栏列表密度与可读性可接受；不接受时回退为单行 30px 并在文件名后追加类型徽标。确认人：设计 owner（密度口径）与验收 owner（对照截图评审）。验证结果落地：`frontend/review/CHG-FILE-154/density-{768,1180}.png`、`docs/testing/ACCEPT-CHG-FILE-154-<YYYYMMDD>.md` 的「2 测试结果」一节与 `specs/contract/design/F04-文件与交付物/INDEX.md` 的 `FP-F04-001` 功能点概要。
- 客户端筛选：验证方式是架构确认接口 `kind` 参数保留且前端筛选不违反分页语义；若架构要求服务端筛选，切换筛选项改为发请求，并补切换期间的加载态与请求计数说明。确认人：架构 owner（接口参数与分页语义）与前端 owner（请求位置实现）。验证结果落地：`specs/changes/CHG-FILE-154/tech.md` 的「接口与错误契约」一节、`specs/changes/CHG-FILE-154/frontend.md` 的「接口与数据」一节与 `specs/changes/CHG-FILE-154/test.md` 的「测试点与用例表」。
- 单页上限与总数一致：文件页不分页，接口若返回 `total` 大于 `files.length`，头部总数会与可见行数不一致；验证方式是架构在 `tech.md` 定单页上限并在响应里保证 `total` 与 `files` 语义一致，必要时由后续变更补分页。确认人：架构 owner（页大小与 `total` 语义）。验证结果落地：`specs/changes/CHG-FILE-154/tech.md` 的「接口与错误契约」与「状态与流程」两节、`specs/changes/CHG-FILE-154/test.md` 的「测试点与用例表」的计数用例。

### 回写验收

- `F04` 分类 INDEX 中 `FP-F04-001` 的「本角色材料」不再为 N/A，新增的功能点概要含入口、四值筛选、九字段、页面四态与 375 档边界；首部版本为 `v1.1`、最近变更号为 `CHG-FILE-154`、更新时间与回写当天一致。
- `F01` 分类 INDEX 的 `FP-F01-009` 不再出现「右栏三标签」旧表述（变更历史旧行除外），功能点概要含文件标签与竖条按钮状态扩展；首部版本与变更号同步。
- 设计角色树入口 INDEX 的 `F04` 行不再写「全部 N/A」，版本、变更号与更新时间与两份分类 INDEX 同日一致。
- 三份 INDEX 的「变更历史」各含本次一行，内容与本文结论一致；证据位置为 `specs/changes/CHG-FILE-154/design.md` 与回写后的三份 INDEX。

## 自证

本步按五步自证执行：识别命令、本次真跑、读完整输出、逐条核对断言、把命令与结果留档。自证只保留一份日志 `.tmp/CHG-FILE-154/design-selfcheck.log`，UTF-8 无 BOM；自证脚本 `design-selfcheck.mjs` 与 `design-contrast.mjs` 与日志同放 `.tmp/CHG-FILE-154/`，草稿不进变更目录，`.out` 下不留本任务文件。返工时原 `.out` 下 CHG-FILE-154 目录的 5 个文件（2 个脚本、2 份 UTF-16LE BOM 日志与 1 份草稿）已整体移入 `E:\dsh_home\trash\pending-delete\` 下保留原路径结构的隔离目录，`.tmp/contrast-tmp.cjs` 也已移入同一隔离目录，未删除。下列命令在工作区根 `E:\dsh_home\workspaces\agent` 用 PowerShell 执行，Node 解释器取 `E:\dsh_home\dsh-runtimes\dsh-primary-runtime\dependencies\node\bin\node.exe`（本机 PATH 未注册 `node`）；日志用 `[System.IO.File]::WriteAllText` 配 `UTF8Encoding($false)` 写出，保证 UTF-8 无 BOM。

结构与产物范围核对命令：

```powershell
$root = 'E:\dsh_home\workspaces\agent'
$node = 'E:\dsh_home\dsh-runtimes\dsh-primary-runtime\dependencies\node\bin\node.exe'
$doc = 'specs/changes/CHG-FILE-154/design.md'
$log = Join-Path $root '.tmp\CHG-FILE-154\design-selfcheck.log'
$out = (& $node (Join-Path $root '.tmp\CHG-FILE-154\design-selfcheck.mjs') $doc 2>&1) -join "`n"
$code = $LASTEXITCODE
$head = "# CHG-FILE-154 设计自证 · 结构与产物范围核对`n# 命令：$node .tmp/CHG-FILE-154/design-selfcheck.mjs $doc`n# 退出码：$code`n"
[System.IO.File]::WriteAllText($log, $head + $out + "`n", (New-Object System.Text.UTF8Encoding($false)))
if ($code -ne 0) { throw "structure selfcheck exit $code" }
```

实际输出摘要：

```
[01] header           PASS  fields=5
[02] sha256           PASS  775f43a2… 与 product.md 一致
[03] sections         PASS  16/16
[04] ac-coverage      PASS  6/6
[05] wcag             PASS  12/12
[06] geometry-table   PASS  columns=7 rows=70
[07] eight-states     PASS  components=3 rows=24 states=8
[08] page-states      PASS  4/4
[09] token-mirror     PASS  31/31
[10] token-change     PASS  N/A=1
[11] a11y-evidence    PASS  待验证=是 通过=0
[12] wording          PASS  evidence=tmp outRefs=0 banned=0
[13] decisions        PASS  items=6 confirmers=6 landings=6 files=6
[14] evidence-path    PASS  tmpRefs>=3 outRefs=0
[15] scope            PASS  changeDir=3 outDir=absent
RESULT PASS 15/15
```

退出码：0。

对比度计算命令（追加写入同一份日志）：

```powershell
$root = 'E:\dsh_home\workspaces\agent'
$node = 'E:\dsh_home\dsh-runtimes\dsh-primary-runtime\dependencies\node\bin\node.exe'
$doc = 'specs/changes/CHG-FILE-154/design.md'
$log = Join-Path $root '.tmp\CHG-FILE-154\design-selfcheck.log'
$old = [System.IO.File]::ReadAllText($log)
$out = (& $node (Join-Path $root '.tmp\CHG-FILE-154\design-contrast.mjs') $doc 2>&1) -join "`n"
$code = $LASTEXITCODE
$head = "# 对比度核对`n# 命令：$node .tmp/CHG-FILE-154/design-contrast.mjs $doc`n# 退出码：$code`n"
[System.IO.File]::WriteAllText($log, $old + $head + $out + "`n", (New-Object System.Text.UTF8Encoding($false)))
if ($code -ne 0) { throw "contrast selfcheck exit $code" }
```

实际输出摘要：

```
PASS 17.91:1 (>=4.5:1) --ink on --surface（正文与标题）
PASS 11.01:1 (>=4.5:1) --ink-2 on --surface（文件名）
PASS 5.33:1 (>=4.5:1) --muted on --surface（元信息与说明）
PASS 4.80:1 (>=4.5:1) --muted on --surface-2（筛选项默认）
PASS 4.56:1 (>=4.5:1) --muted on --surface-3（筛选项悬停）
PASS 6.21:1 (>=4.5:1) --accent on --accent-soft（选中筛选项）
PASS 7.14:1 (>=3:1) --accent on --surface（焦点轮廓）
PASS 5.11:1 (>=4.5:1) --danger on --surface（错误标题）
RESULT PASS 8/8
```

退出码：0。

日志编码核验命令：

```powershell
$log = 'E:\dsh_home\workspaces\agent\.tmp\CHG-FILE-154\design-selfcheck.log'
$bytes = [System.IO.File]::ReadAllBytes($log)
$bom = ($bytes.Length -ge 3 -and $bytes[0] -eq 0xEF -and $bytes[1] -eq 0xBB -and $bytes[2] -eq 0xBF) -or ($bytes.Length -ge 2 -and $bytes[0] -eq 0xFF -and $bytes[1] -eq 0xFE)
if ($bom) { throw 'log has BOM' }
$text = [System.IO.File]::ReadAllText($log)
"LOG $log bytes=$($bytes.Length) first=0x$($bytes[0].ToString('X2')) bom=$bom structure=$($text.Contains('RESULT PASS 15/15')) contrast=$($text.Contains('RESULT PASS 8/8'))"
```

实际输出：

```
LOG E:\dsh_home\workspaces\agent\.tmp\CHG-FILE-154\design-selfcheck.log bytes=1665 first=0x23 bom=False structure=True contrast=True
```

退出码：0。证据落点：`.tmp/CHG-FILE-154/design-selfcheck.log`，结构与产物范围核对、对比度计算两段输出与各自退出码都在同一份日志里。

未产出的证据：四档截图、焦点序列、200% 放大实测与运行时计算样式在阶段一尚未产出，按「待验证」处理。
