# 变更设计 spec · CHG-FILE-150

| 字段 | 取值 |
|---|---|
| 变更号 | `CHG-FILE-150` |
| 文件类型 | `design` |
| owner 角色 | 设计 |
| 输入文件 | `specs/changes/CHG-FILE-150/product.md`（SHA256 `35389A98AB7037ADA0B21E55205571D601CB36844493BEF96AC8C2114461B203`）、设计角色树入口 `specs/contract/design/INDEX.md` |
| 更新时间 | `2026-12-11` |

## 一、总体方案

### 设计依据

- 产品结论取 `specs/changes/CHG-FILE-150/product.md` 的 REQ-F04-001 与 AC-FILE-001-01 至 AC-FILE-001-06；入口固定、三类文件口径、九字段与两类拒绝结果见该文件「约束与依赖」。
- 长期设计结论取 `specs/contract/design/F01-会话与消息/INDEX.md` 的 FP-F01-008（右栏由 40 像素图标条与 280 像素内容区组成）与 FP-F01-009（右栏标签共用 280 加 40 壳）；`specs/contract/design/F04-文件与交付物/INDEX.md` 的 FP-F04-001 目前登记为 N/A，本次补齐。
- 工程细则取 `docs/framework/domains/product-design.md` 第 5 节设计契约、第 6 节可访问性与设计准则、第 7 节界面与交互细则。
- 令牌唯一来源是 `frontend/src/styles/tokens.css`；组件清单取 `frontend/src/components/manifest.json`，该清单只登记名称、变体与状态，没有编号字段。
- 产品「待确认」为空，本设计不引入产品未定的功能。

### 设计目标与原则

- 目标：用户点击右栏「文件」标签后，文件页一次请求列出该会话的产物、上传与工作区文件，行数等于列表数据条数，每行可见文件名、大小、类型与时间（AC-FILE-001-01、AC-FILE-001-02）。
- 目标：文件页同一时刻只呈现加载、列表、空态、错误、会话不存在五种页面状态之一，空态与会话不存在都不显示总数（AC-FILE-001-03、AC-FILE-001-06）。
- 目标：类型筛选只提供产物、上传、工作区三个选项，筛选在客户端完成且不发请求，因此不改变 AC-FILE-001-04 的请求计数口径（AC-FILE-001-05）。
- 目标：读取失败给出原因与下一步，重试入口可再次发送同一请求，重试中与二次失败各有可见反馈（AC-FILE-001-04）。
- 原则：先复用现有右栏壳与状态组件，不能复用时扩展变体，最后才新建；新建组件只落在右栏面板内容层。
- 原则：不新增、不改值、不改作用域、不废弃任何设计令牌，界面只引用 `tokens.css` 现有令牌。
- 原则：状态不只靠颜色表达，用文字、字形与 `aria` 属性形成冗余；列表行只读，不承载打开、预览与下载入口。

### 页面与流程

- 页面：会话右栏「文件」面板，位于现有右栏 320 像素壳内（内容区 280 像素、竖条 40 像素），不新增独立页面；路由由架构在 `frontend.md` 决定，入口只保留右栏标签一个。
- 入口：右栏竖条第 4 个图标按钮，字形 `▥`，可访问名称「文件」；鼠标点击、键盘 Enter 与 Space 均可激活。
- 主流程：用户打开会话并点击「文件」标签，文件页发出首次请求并显示 3 条骨架行；请求成功后显示列表与「共 N 个文件」，列表按创建时间倒序排列。
- 分支：会话文件为空时显示空态与「返回对话」；勾选一个或多个类型时列表在客户端收窄，未勾选任何类型时显示全部三类；勾选组合无结果时显示「当前筛选没有文件」与「清除筛选」。
- 分支：读取返回 500、网络失败或超过 10 秒时显示错误块与「重试」；重试再次失败时追加「仍未成功，请稍后再试。」；返回 404 时显示「会话不存在」与「返回会话列表」，不显示空态与重试。
- 退出：点击其它右栏标签、收起右栏或切换会话即离开文件页；抽屉档（760 至 1023 像素）按 Esc 关闭抽屉，焦点回到「文件」标签。
- 中断：加载中切换标签不中止请求，返回该标签时呈现已到达的结果且不重发；切换会话时丢弃在途结果，回到原会话重新请求。
- 断点：375 像素档右栏整栏不渲染，文件页没有入口，本次不改该策略；768 像素档为抽屉，1180 与 1600 像素档为展开右栏，三个可渲染档位的面板内容宽度都是 280 像素。

### 组件与状态

组件选型按复用、扩展、新建的顺序判定，结果如下。

**组件选型与登记**

| 组件名 | 编号 | 变体 | 层级 | 截图路径 |
|---|---|---|---|---|
| RightPanel | 不适用：组件清单无编号字段 | `files` | 应用壳右栏 | 待验证：阶段二按 375、768、1180、1600 四档补，落点 `.tmp/CHG-FILE-150-design/shots/` |
| FilesTab | 不适用：组件清单无编号字段 | `default` | 右栏面板内容层 | 待验证：阶段二按四档补，落点同上 |
| FileFilterBar | 不适用：组件清单无编号字段 | `default` | 右栏面板内容层 | 待验证：阶段二按四档补，落点同上 |
| FileItem | 不适用：组件清单无编号字段 | `default` | 右栏面板内容层 | 待验证：阶段二按四档补，落点同上 |
| ErrorState | 不适用：组件清单无编号字段 | `file` | 组件库通用状态块 | 待验证：阶段二按四档补，落点同上 |
| EmptyState | 不适用：组件清单无编号字段 | `file` | 组件库通用状态块 | 待验证：阶段二按四档补，落点同上 |

选型理由：RightPanel 已有概览、任务、交付物三个标签，文件标签复用面板头、收起与抽屉行为；FilesTab 与 TasksTab、DeliverablesTab 同级，负责请求状态与筛选；FileFilterBar 需要三值多选与清除语义，任务筛选条是单选且带计数，扩展它会改动任务侧公开行为；FileItem 只读且字段为四项，交付物行可点击打开，不满足复用条件；ErrorState 与 EmptyState 的现有说明文字为 10 像素淡色且错误块没有行动位，文件页需要可读说明与返回入口，因此各加一个变体；Skeleton 的 `line` 变体与 Button 的 `primary`、`secondary` 变体直接复用。

**组件状态矩阵**

| 组件 | 状态 | 触发条件 | 可见结果 |
|---|---|---|---|
| RightPanel(files) | 默认 | 文件标签未选中 | 28×28 按钮，字形 14 像素，颜色 `--muted`，透明底，无 `aria-current` |
| RightPanel(files) | 悬停 | 指针悬停标签 | 底 `--surface-2`，字形 `--ink` |
| RightPanel(files) | 聚焦 | 键盘 Tab 到达标签 | outline 2 像素 `--accent`，偏移 2 像素，字形 `--ink` |
| RightPanel(files) | 按下 | 鼠标按下或 Space 按住 | 底 `--surface-3`，字形 `--ink` |
| RightPanel(files) | 禁用 | 不适用 | 文件读取失败时标签仍可点，用户需要进入面板看原因并重试，不禁用 |
| RightPanel(files) | 加载 | 不适用 | 标签是导航，不显示转圈；加载在面板内容区用骨架表达 |
| RightPanel(files) | 空 | 不适用 | 空态在面板内容区呈现，标签不变 |
| RightPanel(files) | 错误 | 不适用 | 错误在面板内容区呈现，标签不变 |
| FileFilterBar | 默认 | 未勾选任何类型 | 条高 40 像素，chip 高 24 像素，chip 底 `--surface-2`，字 `--muted` |
| FileFilterBar | 悬停 | 指针悬停 chip | chip 底 `--surface-3`，字 `--ink-2` |
| FileFilterBar | 聚焦 | 键盘 Tab 到达 chip | outline 2 像素 `--accent`，偏移 2 像素 |
| FileFilterBar | 按下 | 鼠标按下或 Space 按住 | chip 底 `--surface-3`，字 `--ink-2` |
| FileFilterBar | 禁用 | 不适用 | 筛选是纯客户端操作，任何页面状态下都不禁用；筛选条只在就绪且 total 大于 0 时渲染 |
| FileFilterBar | 加载 | 不适用 | 加载态不渲染筛选条 |
| FileFilterBar | 空 | 不适用 | 首次为空时不渲染筛选条 |
| FileFilterBar | 错误 | 不适用 | 错误态不渲染筛选条 |
| FileItem | 默认 | 行渲染 | 最小高 56 像素，两行，底部 1 像素 `--line-soft`；名字 12.5 像素 `--ink`，大小 12 像素 `--muted`，类型与时间 11 像素 `--muted` |
| FileItem | 悬停 | 不适用 | 行只读不可点，不做悬停反馈，避免暗示可打开 |
| FileItem | 聚焦 | 不适用 | 行不进焦点序列 |
| FileItem | 按下 | 不适用 | 行没有操作 |
| FileItem | 禁用 | 不适用 | 行没有可禁用操作 |
| FileItem | 加载 | 不适用 | 加载用骨架行占位，不渲染 FileItem |
| FileItem | 空 | 不适用 | 页面级空态接管 |
| FileItem | 错误 | 不适用 | 页面级错误接管 |
| FilesTab | 默认 | 就绪且 total 大于 0 | 筛选条、列表与面板头计数同时出现，行数等于 files 数组长度 |
| FilesTab | 悬停 | 不适用 | 状态区无悬停；内部 chip 与按钮各自有悬停态 |
| FilesTab | 聚焦 | 不适用 | 状态区不接收焦点；可聚焦元素是标签、chip 与按钮 |
| FilesTab | 按下 | 不适用 | 状态区无按下态 |
| FilesTab | 禁用 | 不适用 | 状态区没有禁用态；禁用只出现在重试按钮的 `aria-disabled` |
| FilesTab | 加载 | 首次请求或重试请求在途 | 3 条骨架行，筛选条与计数不渲染，区域 `aria-busy="true"` |
| FilesTab | 空 | total 等于 0 | EmptyState(file) 显示「这个会话还没有文件」与「返回对话」，计数与筛选条不渲染 |
| FilesTab | 错误 | 500、网络失败、超时或 404 | ErrorState(file) 给原因与行动，行数 0，计数与筛选条不渲染；404 不显示重试与空态 |

**补充状态**

| 组件 | 补充状态 | 触发条件 | 可见结果 |
|---|---|---|---|
| RightPanel(files) | 选中 | `aria-current="page"` | 底 `--accent-soft`，字形 `--accent`，面板头标题「文件」 |
| FileFilterBar | 选中 | `aria-pressed="true"` | 底 `--accent-soft`，字 `--accent`，1 像素 `--accent-line` 边框，600 字重，前置勾号，与未选中形成形状与文字双重差异 |
| FilesTab | 筛选为空 | 就绪且过滤后 0 行 | 筛选条保留，面板头计数保留，内容区显示「当前筛选没有文件」与「清除筛选」 |
| FilesTab | 重试中 | 点击错误块的「重试」 | 按钮保持可聚焦，`aria-disabled="true"` 与 `aria-busy="true"`，文案「正在重试…」 |

**文件页状态机**

| 事件 | 前置状态 | 目标状态 | 副作用 |
|---|---|---|---|
| 点击文件标签（首次） | 未加载 | 加载中 | 发出 1 次请求；计数与筛选条不渲染；焦点留在标签 |
| 再次点击当前文件标签 | 任一已加载状态 | 保持原状态 | 沿用现有行为收起右栏面板；不重发请求，列表与筛选保持 |
| 请求成功且 total 大于 0 | 加载中 | 就绪-列表 | 渲染 files 行；显示「共 N 个文件」与筛选条 |
| 请求成功且 total 等于 0 | 加载中 | 就绪-空 | 渲染空态；不显示计数与筛选条 |
| 请求失败（500 或网络） | 加载中 | 错误-可重试 | 渲染错误块与「重试」；行数 0 |
| 请求超时（10 秒） | 加载中 | 错误-可重试 | 标题改「加载超时」；行数 0 |
| 请求返回 404 | 加载中 | 错误-不存在 | 渲染「会话不存在」与「返回会话列表」；无重试与空态 |
| 点击重试 | 错误-可重试 | 加载中 | 同一请求发送次数加一；按钮 `aria-busy` 与文案「正在重试…」 |
| 重试成功 | 加载中 | 就绪-列表或就绪-空 | 按 total 分支渲染 |
| 重试再次失败 | 加载中 | 错误-可重试 | 说明追加「仍未成功，请稍后再试。」 |
| 勾选或取消类型 | 就绪-列表 | 就绪-列表或筛选为空 | 客户端过滤，不发请求；面板头计数保留 |
| 点击清除筛选 | 筛选为空 | 就绪-列表 | 三个 chip 回到未勾选；恢复全部行 |
| 切换到其它标签再返回 | 任一已加载状态 | 保持原状态 | 面板隐藏再显示；不发请求；筛选与滚动位置保留 |
| 切换会话 | 任一状态 | 未加载 | 丢弃在途结果；新会话首次进入重新请求 |
| 点击 404 的返回会话列表 | 错误-不存在 | 离开文件页 | 焦点移到左栏会话树当前行；行数不变 |
| 加载中点击重试（未定义事件） | 加载中 | 保持加载中 | 重试按钮不在 DOM，点击无响应；证明非法事件不改变状态 |

### 空态、加载、错误与权限

- 空态（首次为空）：触发条件是请求成功且 total 等于 0；显示 `[data-file-empty]` 的 first-empty 变体，标题「这个会话还没有文件」，说明「任务产出的文件与上传的附件会显示在这里。」，行动「返回对话」；文件行数为 0，`[data-file-meta]` 不渲染，筛选条不渲染。
- 空态（筛选为空）：触发条件是就绪且 total 大于 0、勾选组合过滤后为 0 行；显示 `[data-file-empty]` 的 filter-empty 变体，标题「当前筛选没有文件」，说明「换一个类型或清除筛选。」，行动「清除筛选」；筛选条保留，`[data-file-meta]` 保留。
- 加载：触发条件是首次请求或重试请求在途；显示 3 条骨架行，每行最小高 56 像素，占位条高 12 与 10 像素，颜色 `--surface-3`，无动画；`[data-file-meta]` 与筛选条不渲染；区域设 `aria-busy="true"`，读屏文本「正在加载文件列表…」；超过 10 秒转超时错误。
- 错误（可恢复）：触发条件是 500、网络失败或超时；显示 `[data-file-error]` 的 retryable 变体，500 与网络失败用标题「文件列表加载失败」与说明「请检查网络后重试。」，超时用标题「加载超时」与说明「请稍后重试。」，主按钮「重试」；错误期间行数为 0，计数与筛选条不渲染。
- 错误（重试中）：触发条件是点击「重试」；同一请求的发送次数每次点击加一，按钮在请求期间设 `aria-disabled="true"` 与 `aria-busy="true"`，文案「正在重试…」，焦点留在按钮上。
- 错误（二次失败）：触发条件是重试请求再次失败；说明追加「仍未成功，请稍后再试。」，按钮恢复「重试」。
- 错误（不可恢复）：触发条件是 404；显示 `[data-file-error]` 的 notfound 变体，标题「会话不存在」，说明「该会话可能已被删除。」，按钮「返回会话列表」；不显示空态、不显示重试，行数为 0，计数与筛选条不渲染。
- 非法类型：不进入界面。类型筛选在客户端完成，界面不会发出带 kind 参数的请求；400 的状态码与固定文案由后端契约呈现，界面不显示该文案，也不提供 docx 等第四个选项。
- 权限：本次不涉及。后端没有文件级 403 契约，会话不存在按 404 处理；重新评估条件是后端新增 403 或文件级权限模型。
- 状态优先级：同一时刻只渲染一个状态区，顺序为加载中、错误、空态、列表；筛选为空是就绪列表内的子状态，不覆盖筛选条。

### 令牌与可访问性

令牌来源为 `frontend/src/styles/tokens.css`。本次新增 0 个、改值 0 个、改作用域 0 个、废弃 0 个，四项均不成立。按 `docs/framework/templates/engineering/token-change.md` 第 1 节的使用条件，四项都不成立时要在变更目录写 `N/A：<理由>` 与批准人，本节结论为 `N/A：界面只引用 tokens.css 现有令牌，没有令牌新增、改值、改作用域或废弃，因此没有需要评审的令牌变更`，批准人为设计 owner，批准形式为授权设计决定，令牌口径按同模板第 7 节由设计 owner 自证。据此不产出 `token-change.md`，判定记录在本节。

**令牌镜像**

| 令牌名 | `$type` | `$value` |
|---|---|---|
| `--surface` | `color` | `#FFFFFF` |
| `--surface-2` | `color` | `#F4F3EF` |
| `--surface-3` | `color` | `#EFEDE8` |
| `--line` | `color` | `#E6E4DE` |
| `--line-soft` | `color` | `#EFEDE8` |
| `--ink` | `color` | `#16171B` |
| `--ink-2` | `color` | `#3A3C43` |
| `--muted` | `color` | `#686B73` |
| `--accent` | `color` | `#3D3DE0` |
| `--accent-soft` | `color` | `#EEEEFC` |
| `--accent-line` | `color` | `#D6D6FA` |
| `--danger` | `color` | `#C43D49` |
| `--danger-soft` | `color` | `#FBEEEF` |
| `--rail-task-panel` | `dimension` | `280px` |
| `--font-10` | `dimension` | `10px` |
| `--font-11` | `dimension` | `11px` |
| `--font-12` | `dimension` | `12px` |
| `--font-12-5` | `dimension` | `12.5px` |
| `--font-14` | `dimension` | `14px` |
| `--size-24` | `dimension` | `24px` |
| `--size-28` | `dimension` | `28px` |
| `--size-40` | `dimension` | `40px` |
| `--size-56` | `dimension` | `56px` |
| `--sp-2` | `dimension` | `2px` |
| `--sp-4` | `dimension` | `4px` |
| `--sp-8` | `dimension` | `8px` |
| `--sp-12` | `dimension` | `12px` |
| `--sp-16` | `dimension` | `16px` |
| `--sp-24` | `dimension` | `24px` |
| `--r-4` | `dimension` | `4px` |
| `--r-6` | `dimension` | `6px` |
| `--r-8` | `dimension` | `8px` |
| `--sans` | `fontFamily` | `"Segoe UI Variable", "Segoe UI", "PingFang SC", "Microsoft YaHei", sans-serif` |

**视觉规则**

下表每条规则七项齐全，选择器只写 `data-*` 属性与 `:focus-visible` 伪类，断点取 375、768、1180、1600 四档与 coarse 指针。字号在 768、1180、1600 三档不变化，375 档整栏不渲染；断点之间只做流式收缩，不新增临时档位。

| 选择器 | 属性 | 数值 | 单位 | 断点 | 采样点 | 容差 |
|---|---|---|---|---|---|---|
| `[data-file-panel]` | width | 280 | 像素 | 768、1180、1600 | 文件页面板外框 | ±1 像素 |
| `[data-file-panel]` | font-family | "Segoe UI Variable", "Segoe UI", "PingFang SC", "Microsoft YaHei", sans-serif | 无 | 768、1180、1600 | 面板全部文本 | 0 |
| `[data-file-panel]` | transition | none | 无 | 768、1180、1600 | 面板显隐 | 0 |
| `[data-file-empty] [data-file-mark]` | border | 1px dashed #E6E4DE | 像素 | 768、1180、1600 | 空态占位标记外框 | ±1 像素 |
| `[data-rail-tab="files"]` | width、height | 28、28 | 像素 | 768、1180、1600 | 右栏竖条第 4 个按钮外框 | ±1 像素 |
| `[data-rail-tab="files"]` | width、height | 44、44 | 像素 | pointer coarse | 右栏竖条第 4 个按钮外框 | ±1 像素 |
| `[data-rail-tab="files"]` | display | none | 无 | 375 | 右栏整栏 | 0 |
| `[data-rail-tab="files"]` | color | #686B73 | 色值 | 768、1180、1600 | 按钮字形 | ΔE00 ≤ 2 |
| `[data-rail-tab="files"]` | font-size | 14 | 像素 | 768、1180、1600 | 按钮字形 | ±1 像素 |
| `[data-rail-tab="files"][aria-current="page"]` | background-color | #EEEEFC | 色值 | 768、1180、1600 | 选中标签底色 | ΔE00 ≤ 2 |
| `[data-rail-tab="files"][aria-current="page"]` | color | #3D3DE0 | 色值 | 768、1180、1600 | 选中标签字形 | ΔE00 ≤ 2 |
| `[data-file-meta]` | font-size | 10 | 像素 | 768、1180、1600 | 面板头计数文本 | ±1 像素 |
| `[data-file-meta]` | color | #686B73 | 色值 | 768、1180、1600 | 面板头计数文本 | ΔE00 ≤ 2 |
| `[data-file-filter]` | height | 40 | 像素 | 768、1180、1600 | 筛选条容器外框 | ±1 像素 |
| `[data-file-filter]` | border-bottom | 1px solid #EFEDE8 | 像素 | 768、1180、1600 | 筛选条下边线 | ±1 像素 |
| `[data-file-filter]` | gap | 4 | 像素 | 768、1180、1600 | 相邻 chip 间距 | ±1 像素 |
| `[data-file-filter-chip]` | height | 24 | 像素 | 768、1180、1600 | 第一个筛选 chip 外框 | ±1 像素 |
| `[data-file-filter-chip]` | padding | 0 8 | 像素 | 768、1180、1600 | 第一个筛选 chip 内边距 | ±1 像素 |
| `[data-file-filter-chip]` | border-radius | 6 | 像素 | 768、1180、1600 | 第一个筛选 chip 圆角 | ±1 像素 |
| `[data-file-filter-chip]` | font-size | 11 | 像素 | 768、1180、1600 | 第一个筛选 chip 文本 | ±1 像素 |
| `[data-file-filter-chip]` | gap | 2 | 像素 | 768、1180、1600 | 勾号与标签间距 | ±1 像素 |
| `[data-file-filter-chip]` | background-color | #F4F3EF | 色值 | 768、1180、1600 | 未选中 chip 底色 | ΔE00 ≤ 2 |
| `[data-file-filter-chip]` | color | #686B73 | 色值 | 768、1180、1600 | 未选中 chip 文本 | ΔE00 ≤ 2 |
| `[data-file-filter-chip][aria-pressed="true"]` | background-color | #EEEEFC | 色值 | 768、1180、1600 | 选中 chip 底色 | ΔE00 ≤ 2 |
| `[data-file-filter-chip][aria-pressed="true"]` | color | #3D3DE0 | 色值 | 768、1180、1600 | 选中 chip 文本与勾号 | ΔE00 ≤ 2 |
| `[data-file-filter-chip][aria-pressed="true"]` | border | 1px solid #D6D6FA | 像素 | 768、1180、1600 | 选中 chip 边框 | ±1 像素 |
| `[data-file-filter-chip][aria-pressed="true"]` | font-weight | 600 | 无 | 768、1180、1600 | 选中 chip 文本 | 0 |
| `[data-file-row]` | min-height | 56 | 像素 | 768、1180、1600 | 文件列表首行外框 | ±1 像素 |
| `[data-file-row]` | padding | 8 12 | 像素 | 768、1180、1600 | 文件列表首行内边距 | ±1 像素 |
| `[data-file-row]` | border-bottom | 1px solid #EFEDE8 | 像素 | 768、1180、1600 | 文件列表首行下边线 | ±1 像素 |
| `[data-file-cell="name"]` | font-size | 12.5 | 像素 | 768、1180、1600 | 首行文件名文本 | ±1 像素 |
| `[data-file-cell="name"]` | line-height | 20 | 像素 | 768、1180、1600 | 首行文件名文本 | ±1 像素 |
| `[data-file-cell="name"]` | color | #16171B | 色值 | 768、1180、1600 | 首行文件名文本 | ΔE00 ≤ 2 |
| `[data-file-cell="size"]` | font-size | 12 | 像素 | 768、1180、1600 | 首行右端大小文本 | ±1 像素 |
| `[data-file-cell="size"]` | color | #686B73 | 色值 | 768、1180、1600 | 首行右端大小文本 | ΔE00 ≤ 2 |
| `[data-file-cell="kind"], [data-file-cell="time"]` | font-size | 11 | 像素 | 768、1180、1600 | 第二行类型与时间文本 | ±1 像素 |
| `[data-file-cell="kind"], [data-file-cell="time"]` | color | #686B73 | 色值 | 768、1180、1600 | 第二行类型与时间文本 | ΔE00 ≤ 2 |
| `[data-file-skeleton]` | min-height | 56 | 像素 | 768、1180、1600 | 加载态第一条骨架行 | ±1 像素 |
| `[data-file-skeleton-bar]` | height | 12、10 | 像素 | 768、1180、1600 | 骨架行两条占位条 | ±1 像素 |
| `[data-file-skeleton-bar]` | border-radius | 4 | 像素 | 768、1180、1600 | 骨架占位条圆角 | ±1 像素 |
| `[data-file-skeleton-bar]` | animation | none | 无 | 768、1180、1600 | 骨架行 | 0 |
| `[data-file-empty]` | min-height | 160 | 像素 | 768、1180、1600 | 空态区块外框 | ±1 像素 |
| `[data-file-error]` | min-height | 160 | 像素 | 768、1180、1600 | 错误态区块外框 | ±1 像素 |
| `[data-file-empty], [data-file-error]` | padding | 24 8 | 像素 | 768、1180、1600 | 空态与错误区块内边距 | ±1 像素 |
| `[data-file-empty], [data-file-error]` | border-radius | 8 | 像素 | 768、1180、1600 | 空态与错误区块圆角 | ±1 像素 |
| `[data-file-retry], [data-file-back], [data-file-action]` | min-width、min-height | 44、44 | 像素 | 768、1180、1600 | 主操作按钮外框 | ±1 像素 |
| `[data-file-retry], [data-file-back], [data-file-action]` | padding | 0 16 | 像素 | 768、1180、1600 | 主操作按钮内边距 | ±1 像素 |
| `[data-rail-tab="files"]:focus-visible, [data-file-filter-chip]:focus-visible, [data-file-retry]:focus-visible, [data-file-back]:focus-visible, [data-file-action]:focus-visible` | outline | 2px solid #3D3DE0 | 像素 | 768、1180、1600 | 焦点环外缘 | ±1 像素 |
| `[data-rail-tab="files"]:focus-visible, [data-file-filter-chip]:focus-visible, [data-file-retry]:focus-visible, [data-file-back]:focus-visible, [data-file-action]:focus-visible` | outline-offset | 2 | 像素 | 768、1180、1600 | 焦点环与控件间距 | ±1 像素 |
| `[data-file-sr]` | width、height | 1、1 | 像素 | 768、1180、1600 | 读屏隐藏标签 | ±1 像素 |
| `[data-file-sr]` | clip-path | inset(50%) | 无 | 768、1180、1600 | 读屏隐藏标签 | 0 |

**对比度计算**

对比度按 WCAG 2.2 相对亮度公式计算，取值来自上表令牌；证据是对应日志行。

| 组合 | 前景 | 背景 | 计算值 | 阈值 | WCAG 条目 | 证据 |
|---|---|---|---|---|---|---|
| 正文文件名 | #16171B | #FFFFFF | 17.91:1 | 4.5:1 | 1.4.3 | 日志第 1 行 |
| 辅助文字 | #686B73 | #FFFFFF | 5.33:1 | 4.5:1 | 1.4.3 | 日志第 2 行 |
| 筛选 chip 默认 | #686B73 | #F4F3EF | 4.80:1 | 4.5:1 | 1.4.3 | 日志第 3 行 |
| 筛选 chip 悬停与按下 | #3A3C43 | #EFEDE8 | 9.41:1 | 4.5:1 | 1.4.3 | 日志第 4 行 |
| 筛选 chip 选中 | #3D3DE0 | #EEEEFC | 6.21:1 | 4.5:1 | 1.4.3 | 日志第 5 行 |
| 焦点框 | #3D3DE0 | #FFFFFF | 7.14:1 | 3:1 | 1.4.11 | 日志第 6 行 |
| 错误标题 | #16171B | #FBEEEF | 15.84:1 | 4.5:1 | 1.4.3 | 日志第 7 行 |
| 错误说明 | #3A3C43 | #FBEEEF | 9.74:1 | 4.5:1 | 1.4.3 | 日志第 8 行 |
| 错误图标 | #C43D49 | #FBEEEF | 4.52:1 | 3:1 | 1.4.11 | 日志第 9 行 |
| 空态说明 | #3A3C43 | #FFFFFF | 11.01:1 | 4.5:1 | 1.4.3 | 日志第 10 行 |
| 主按钮白字 | #FFFFFF | #16171B | 17.91:1 | 4.5:1 | 1.4.3 | 日志第 11 行 |
| 次按钮文字 | #3A3C43 | #FFFFFF | 11.01:1 | 4.5:1 | 1.4.3 | 日志第 12 行 |
| 行分割线 | #EFEDE8 | #FFFFFF | 1.17:1 | 仅装饰 | 1.4.11 不适用 | 日志第 13 行 |
| 空态标记边框 | #E6E4DE | #FFFFFF | 1.27:1 | 仅装饰 | 1.4.11 不适用 | 日志第 14 行 |

**可访问性七项**

七项按 `docs/framework/domains/product-design.md` 第 6 节的定义逐项给结论；未产生的证据标「待验证」，不写「通过」。

| 项 | 结论 | 证据落点 | WCAG |
|---|---|---|---|
| 键盘操作 | 主路径只用 Tab、Shift+Tab、Enter、Space、Esc 完成；文件标签、三个筛选 chip、重试与返回按钮进入焦点序列，行不进序列；抽屉档 Esc 关闭后焦点回到文件标签 | 阶段二焦点序列日志（待验证） | 2.1.1、2.1.2、2.4.3 |
| 焦点可见 | outline 2 像素 `--accent`、偏移 2 像素、对比 7.14:1，可见面积 100%；筛选条 40 像素高容纳 24 像素 chip 与上下各 4 像素偏移，焦点环不被裁；抽屉遮罩在面板之外，不遮挡面板内焦点 | 对比度日志第 6 行；阶段二焦点截图（待验证） | 2.4.7、2.4.11 |
| 可访问名称 | 文件标签名「文件」；筛选组名「按类型筛选」，三个 chip 名「产物」「上传」「工作区」；按钮用可见文本命名；行内大小、类型、时间有读屏隐藏标签 | 阶段二无障碍树快照（待验证） | 4.1.2 |
| 对比度 | 14 组计算全部达到阈值，文本最小 4.80:1，非文本最小 4.52:1，焦点框 7.14:1；装饰线不承担识别功能 | `.tmp/CHG-FILE-150-design/verify-contrast.log` 全文 | 1.4.3、1.4.11 |
| 错误识别 | 错误块 `role="alert"`，标题写原因、说明写下一步，重试再失败追加「仍未成功，请稍后再试。」；不显示错误码原文；错误用文字、图标与背景共同表达 | 阶段二错误路径截图与读屏播报（待验证） | 3.3.1、3.3.3 |
| 减少动效 | 文件页不使用过渡与动画，骨架静态，抽屉沿用现有即时显隐；减少动效偏好下非必要动画为 0s | 阶段二计算样式（待验证） | 2.3.3 |
| 目标尺寸 | 文件标签 28×28 像素，coarse 指针 44×44 像素；筛选 chip 高 24 像素；重试、返回与返回对话按钮最小 44×44 像素；行不可交互 | 阶段二四档测量（待验证） | 2.5.8 |

### 设计约束

- 右栏壳沿用 FP-F01-008 与现有实现：宽度 320 像素由面板 280 像素加竖条 40 像素组成，760 至 1023 像素为抽屉，小于 760 像素整栏不渲染；本次不改断点与壳宽，文件页在 375 像素档没有入口。
- 组件选型遵守复用、扩展、新建的顺序，新建组件只放在右栏面板内容层，不新建图标库，不改现有概览、任务、交付物三个标签的视觉。
- 只引用 `tokens.css` 现有令牌，不新增颜色、字体、间距与动效令牌；文件页不使用过渡与动画，全部切换即时生效。
- 列表行只读，不提供打开、预览、下载、重命名、删除与排序入口，与产品非目标一致。
- 一次请求返回该会话全部文件，本次不做分页与虚拟滚动；若后端分页或截断，架构需先改契约，再回设计重定行数与总数口径。
- 错误文案不显示错误码原文；404 固定显示「会话不存在」，不显示空态。
- 列表在 280 像素内容区内排布，文本放大时行高随内容增长，不出现横向滚动；面板在窄档隐藏属于既有断点策略。
- 文案术语沿用产品：产物、上传、工作区、会话、文件；界面不新增同义词。

## 二、设计点与页面、交互说明

### 设计点承接表

| 需求点编号 | 设计点 | 页面或组件 | 交互说明 | 依赖 |
|---|---|---|---|---|
| REQ-F04-001 | 右栏第四个「文件」标签与文件页五态；三选多选类型筛选；四字段两行只读列表；总数只在就绪非空时显示；重试与返回入口 | RightPanel(files)、FilesTab、FileFilterBar、FileItem、EmptyState(file)、ErrorState(file)、Skeleton、Button | 点击标签首次请求并切到文件面板；行只读；筛选纯客户端且不发请求；失败可重试，404 返回会话列表；切换标签不重发，切换会话重新请求 | product.md 的九字段响应与 400、404 拒绝；架构定路由、请求与缓存；前端实现组件与四档布局 |

### 交给架构的输入

- 入口与组件：右栏导航由三项扩为四项，键名 `files`，标签「文件」；面板头标题「文件」，计数只在就绪且非空时出现；不新增独立页面，文件页在右栏面板内渲染；若架构定义路由，入口仍只保留右栏标签一个。
- 数据与请求：文件页一次请求读取当前会话全部文件，响应至少包含 total 与 files 数组，每项含 id、kind、name、mime、size、createdAt、source、previewUrl、downloadUrl 九个字段；请求次数为首次 1 次，每次点击重试再加 1 次；切换标签不重发；切换会话丢弃在途结果。
- 状态与拒绝：需要 200 有文件、200 无文件、400 非法 kind、404 会话不存在、500 与网络失败；404 文案固定「会话不存在」；超时阈值 10 秒由设计定义，架构实现中止与超时判定。
- 客户端筛选：三个类型多选，未勾选表示不限制，勾选后按 kind 过滤；不发请求；界面不出现 docx 等第四个选项。
- 展示规则：按 createdAt 倒序，同时间按产物、上传、工作区顺序，再按文件名升序；大小保留一位小数并带 B、KB、MB 之一，大于等于 1024 字节按 1024 进制换算，超过 MB 上限仍以 MB 显示；时间按当日、同年、跨年三种格式；总数取 total，行数取 files 数组长度，本变更假设两者一致。
- 选择器与状态属性：`[data-rail-tab="files"]`、`[data-file-panel]`、`[data-file-meta]`、`[data-file-filter]`、`[data-file-filter-chip]`、`[data-file-list]`、`[data-file-row]`、`[data-file-cell]`、`[data-file-skeleton]`、`[data-file-skeleton-bar]`、`[data-file-empty]`、`[data-file-mark]`、`[data-file-error]`、`[data-file-retry]`、`[data-file-back]`、`[data-file-action]`、`[data-file-sr]`；状态用 `aria-current`、`aria-pressed`、`aria-busy`、`aria-disabled`、`role="alert"` 与 `role="status"` 表达。
- 令牌与几何：见「令牌与可访问性」的令牌镜像与视觉规则，本次零新增令牌。
- 可访问性：焦点顺序、可访问名称、错误播报与目标尺寸按第七项结论实现；抽屉档 Esc 关闭后焦点回到文件标签。
- 待架构决定：文件页的路由形态、请求实现与缓存位置、后端是否分页或截断、会话不存在时整页路由与右栏的配合。

## 三、回写长期 spec 方案

### 回写目标章节

- `specs/contract/design/F04-文件与交付物/INDEX.md`：功能点清单的 FP-F04-001 行由「N/A：无现有设计材料」改为「有设计材料，见 FP-F04-001 文件」；本层范围句由「6 个功能点全部 N/A」改为「FP-F04-001 有材料、其余 5 个 N/A」；首部版本改为 v1.1、最近变更号 CHG-FILE-150、更新时间取回写当天；变更历史追加一行。
- 新增 `specs/contract/design/F04-文件与交付物/FP-F04-001-会话文件聚合与列表.md`，照 `docs/framework/templates/long-term/FP-design.md` 的章节写入页面与流程、组件与状态、令牌与可访问性、设计约束；内容取本次 `design.md` 的结论，不抄过程。
- `specs/contract/design/F01-会话与消息/INDEX.md`：FP-F01-009 的概要由「右栏三标签」改为「右栏四标签（概览、任务、交付物、文件）」，关键交互补一句文件标签复用同一 280 加 40 壳；首部版本改为 v1.1、最近变更号 CHG-FILE-150、更新时间取回写当天；变更历史追加一行。
- `specs/contract/design/INDEX.md`：分类清单的 F04 行由「6 个功能点，全部 N/A」改为「6 个功能点，FP-F04-001 有材料，其余 5 个 N/A」；首部版本改为 v1.1、最近变更号 CHG-FILE-150、更新时间取回写当天；变更历史追加一行。
- 回写只改上述四处，未覆盖的长期内容保持原样。

### 待验证的设计决策

- 375 像素档没有文件页入口：沿用 FP-F01-008 既有断点策略，本次不做移动端入口；验证方式是 375 视口走查确认无入口，并在 768 视口确认抽屉档入口可用；影响是移动端用户看不到文件页，需要时由产品另开需求。确认人：产品 owner，断点策略以 `specs/contract/design/F01-会话与消息/INDEX.md` 的 FP-F01-008 为准。验证结果落地：375 视口走查截图 `docs/testing/accept-file150-entry-375.png` 与 768 抽屉档入口截图 `docs/testing/accept-file150-drawer-768.png`，结论并入 `specs/contract/design/F04-文件与交付物/FP-F04-001-会话文件聚合与列表.md` 的「页面与流程」断点条目。
- 200% 文本放大下的行高与截断：行高按字号约 1.6 倍预留，文件名省略号截断；验证方式是浏览器 200% 字号查看行高、换行与横向滚动；影响是极端长文件名只能看到省略号，全名保留在 DOM 与 title。确认人：前端 owner 负责测量与实现，设计 owner 负责行高与截断口径。验证结果落地：200% 字号实测记录 `docs/testing/accept-file150-zoom200.json` 与截图 `docs/testing/accept-file150-zoom200.png`，结论并入 `specs/contract/design/F04-文件与交付物/FP-F04-001-会话文件聚合与列表.md` 的「设计约束」。
- 超时阈值 10 秒：设计取值，产品未定义；验证方式是慢网或接口延迟模拟，10 秒后出现超时错误与重试；影响是阈值偏短会误报，偏长会让用户等待。确认人：架构 owner 负责超时与中止实现，设计 owner 负责阈值取值。验证结果落地：超时判定写入 `specs/changes/CHG-FILE-150/tech.md`，超时用例写入 `specs/changes/CHG-FILE-150/test.md`，慢网模拟输出 `docs/testing/accept-file150-timeout.json`。
- 会话内缓存且切换标签不重发：验证方式是切换标签再返回时请求计数不变；影响是文件在会话期间新增时列表不自动刷新，需要重试或重新进入才更新。确认人：架构 owner，缓存位置以 `specs/changes/CHG-FILE-150/tech.md` 的请求与缓存结论为准。验证结果落地：切换标签的请求计数用例写入 `specs/changes/CHG-FILE-150/test.md`，计数输出 `docs/testing/accept-file150-request-count.json`，结论并入 `specs/contract/design/F04-文件与交付物/FP-F04-001-会话文件聚合与列表.md` 的「页面与流程」中断条目。
- 筛选为空与清除筛选文案：产品未定义该子状态，设计补充；验证方式是只勾选无数据的类型时出现「当前筛选没有文件」，清除后恢复全部；影响是新增一段验收标准之外的界面文案。确认人：产品 owner 负责范围裁定，设计 owner 负责文案与动作取值。验证结果落地：筛选子状态用例写入 `specs/changes/CHG-FILE-150/test.md`，走查截图 `docs/testing/accept-file150-filter-empty.png`，文案并入 `specs/contract/design/F04-文件与交付物/FP-F04-001-会话文件聚合与列表.md` 的空态条目。
- 组件截图与四档布局：阶段二前端实现后补 375、768、1180、1600 截图；影响是视觉基线尚未建立，阶段二完成前该项记待验证。确认人：设计 owner 负责视觉基线与四档口径，前端 owner 负责实现后截图。验证结果落地：四档截图落在 `.tmp/CHG-FILE-150-design/shots/`（每档一张，文件名含档位），布局实测记录 `docs/testing/accept-file150-layout-metrics.json`，视觉基线结论并入 `specs/contract/design/F04-文件与交付物/FP-F04-001-会话文件聚合与列表.md` 的「组件与状态」。

### 回写验收

- 核对 F04 INDEX 的 FP-F04-001 行不再出现 N/A，且指向新增功能点文件。
- 核对新增功能点文件的页面与流程、组件与状态、令牌与可访问性与本次 `design.md` 的结论一致，没有两套入口、两条状态口径或两组令牌值。
- 核对 F01 INDEX 的 FP-F01-009 已写右栏四标签，入口 INDEX 的 F04 行不再写「全部 N/A」。
- 核对四份长期 spec 的首部版本 v1.1、最近变更号 CHG-FILE-150、更新时间与变更历史行齐全。
- 证据位置：回写后的四份文件对应章节，以及 `git diff -- specs/contract/design` 的输出。

## 自证

- 结构核对：命令 `E:\dsh_home\dsh-runtimes\dsh-primary-runtime\dependencies\node\bin\node.exe .tmp\CHG-FILE-150-design\check-design.mjs specs\changes\CHG-FILE-150\design.md`；输出摘要为 67 项断言全部通过，脚本汇总行 `SUMMARY | 67/67 通过`，其中模板章节 12 项、首部五字段 5 项、`product.md` 的 SHA256 与首部登记值一致 1 项、令牌零变更的 `N/A` 理由与批准人 1 项、六条待验证决策的确认人与验证结果落地 3 项、视觉规则 51 行七项齐全、组件状态矩阵 32 行、令牌镜像 33 行、对比度表 14 行、可访问性表 7 行、WCAG 条款 12 项齐全；退出码 0；证据 `.tmp\CHG-FILE-150-design\verify-structure.log`。
- 输入哈希核对：命令 `(Get-FileHash -LiteralPath specs\changes\CHG-FILE-150\product.md -Algorithm SHA256).Hash`；输出 `35389A98AB7037ADA0B21E55205571D601CB36844493BEF96AC8C2114461B203`，与首部登记值及核对给出的期望值逐字一致，退出码 0；证据 `.tmp\CHG-FILE-150-design\verify-hash.log`。
- 对比度计算：命令 `E:\dsh_home\dsh-runtimes\dsh-primary-runtime\dependencies\node\bin\node.exe .tmp\CHG-FILE-150-design\contrast.mjs`；输出摘要为 14 组全部达到阈值，文本最小 4.80:1，非文本最小 4.52:1，焦点框 7.14:1，退出码 0；证据 `.tmp\CHG-FILE-150-design\verify-contrast.log`。
- 五步自证在 2026-12-11 执行：识别本次要跑的结构、哈希与对比度三条命令，真跑并读取完整输出，逐条核对断言，把命令、结果与证据路径留档到上述三个日志。
- 未验证项：焦点序列、无障碍树、四档截图、200% 字号与慢网超时属于阶段二取证，标「待验证」，不写「通过」。
