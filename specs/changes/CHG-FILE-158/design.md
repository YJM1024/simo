# 变更设计 spec · CHG-FILE-158

| 字段 | 取值 |
|---|---|
| 变更号 | `CHG-FILE-158` |
| 文件类型 | `design` |
| owner 角色 | 设计 |
| 输入文件 | `specs/changes/CHG-FILE-158/product.md`（SHA256 `227D917224FC1113FF5F39DAA9E2AAA191738724FB1C617DF5DA8102845FE19A`）、设计角色树入口 `specs/contract/design/INDEX.md`、设计分类 `specs/contract/design/F04-文件与交付物/INDEX.md`、变更模板 `moxian-framework/docs/framework/templates/change/design.md`、工程细则 `moxian-framework/docs/framework/domains/product-design.md`、令牌模板 `moxian-framework/docs/framework/templates/engineering/token-change.md` |
| 更新时间 | `2026-12-11` |

## 一、总体方案

### 设计依据

- 产品依据是 `specs/changes/CHG-FILE-158/product.md` 的「用户可见行为与结果」「约束与依赖」与 `REQ-F04-001`；六条验收标准 `AC-FILE-001-01` 至 `AC-FILE-001-06` 已经写明入口、条数、四字段、空态、重试、非法 kind 与会话不存在六件事的可观察结果，本设计逐条承接，不改写这些结果。
- 长期设计依据是 `specs/contract/design/F01-会话与消息/INDEX.md` 的 `FP-F01-008` 与 `FP-F01-009`：右栏由 40 宽图标条与 280 内容区组成，既有三个标签共用这套壳。本变更在这套壳上追加第 4 个标签项，既有三项的位置与样式不动。
- `specs/contract/design/F04-文件与交付物/INDEX.md` 的 `FP-F04-001` 当前登记为 N/A；本设计补齐该功能点的入口、页面、交互与视觉材料，阶段三按「回写长期 spec 方案」合并进设计角色树。
- 产品文件「待确认」为空，本设计不需要向产品补问。设计新增的交互取舍集中在第三节的「待验证的设计决策」，每条写明确认人与验证结果落地位置。
- 术语说明：产品文件里的「抽屉」在本 spec 统一落为「文件页」。桌面档（1180 及以上）文件页是右栏常驻内容区，768 至 1179 档以 320 宽覆盖抽屉呈现，两档共用同一 DOM 契约与 `[data-file-page]` 选择器，验收脚本不按档位分支。

### 设计目标与原则

- 入口唯一且位置固定：文件页只从会话右栏图标条的第 4 个标签项「文件」进入，既有三项不改位置与样式，也不新增第二个文件入口。375 至 767 档的入口缺口单独登记为待验证决策 D-01。
- 行数即条数：页面渲染的 `[data-file-row]` 数量等于响应 `files` 数组长度，页面任何状态都不渲染文件总数，避免行数与总数两个计数口径。
- 只读展示：页面不提供上传、删除、重命名、预览与下载操作，产品「范围与非目标」里的四项都不进界面。
- 状态可判：七种 `data-state` 各有固定触发条件、固定文案与固定 DOM 标记，验收脚本按选择器与文案断言即可复现。
- 复用优先：标签项、类别筛选、按钮、骨架与状态块底座尽量复用既有组件，只新建文件页容器、文件行与状态块三个组件。
- 文字承担信息：文件类别用中文徽标文字表达，颜色只做辅助，任何状态不只靠颜色区分。

### 页面与流程

- 页面构成：文件页位于会话右栏 280 内容区，自上而下是 48 高头部与可滚动内容区。头部放标题「文件」、可见标签「类别」与四选项下拉；内容区在同一时刻只显示列表、加载骨架、空态块或错误块之一，四者互斥。
- 入口：图标条第 4 个标签项，32×32，可访问名称「文件」。激活后 `[data-file-page]` 获得 `role="tabpanel"`，`aria-labelledby` 指向该标签，标签 `aria-selected="true"`，面板 `data-state` 进入 `loading`。
- 主流程：激活标签后发一次 `GET /api/sessions/{id}/files`，默认不带 `kind` 参数。响应成功且 `files.length` 大于 0 进入就绪，行序与响应顺序一致；`files.length` 等于 0 且类别为「全部」进入首次为空；类别为单项时进入筛选为空。
- 筛选流程：在「全部、产物、上传、工作区」之间切换时中止旧请求并发一次新请求。选中「全部」不带参数，选中单项带 `kind` 参数，只渲染最新请求序号的响应；接口返回的顺序原样保留，前端不分组、不重排。
- 错误分支：HTTP 500 与网络失败进入可恢复错误，10 秒未返回进入超时错误，HTTP 404 进入会话不存在，HTTP 403 进入无权限兜底，HTTP 400 进入类别参数不合法。五类错误都清空文件行、禁用类别筛选，并在错误块内给出恢复入口。
- 退出：切到右栏其它标签、关闭抽屉、切换会话、点击「返回会话列表」都会离开文件页。离开时中止在途请求并丢弃迟到响应，下次进入重新请求一次，类别筛选重置为「全部」。
- 中断：加载中再次点击已激活的「文件」标签、重试进行中再次点击「重试」、加载中切换到当前类别，都不产生新请求也不改变内容；重复事件按「保持原状态」处理。
- 断点：1180 及以上常驻右栏，右栏总宽 320（280 内容区加 40 图标条）；768 至 1179 图标条常驻，文件页以 320 宽覆盖抽屉打开，遮罩点击与 Esc 都能关闭，关闭后焦点回到第 4 个标签项；375 至 767 右栏不渲染，文件页无入口，该缺口与 200% 缩放的后果一并登记为待验证决策 D-01；1600 与 1180 及以上同形。
- 路由与页面名由架构在 `frontend.md` 定；本设计只规定文件页挂在会话页右栏内，不新增路由。

### 组件与状态

组件编号在本变更内按顺序编，阶段三回写时沿用同一编号。`frontend/src/components/manifest.json` 没有数字编号字段，manifest 按组件名称登记，数字编号只在本设计与长期设计树内引用。

| 组件编号 | 组件名 | 选型 | 层级 | 说明 |
|---|---|---|---|---|
| `COMP-F04-001` | 文件标签项 | 复用并扩展 | 右栏 40 宽图标条第 4 项 | 复用既有竖条标签的尺寸与交互，只追加第 4 项实例；既有三项不改 |
| `COMP-F04-002` | 文件页容器 | 新建 | 右栏 280 内容区 | 持有头部、筛选、列表与四种内容状态；`data-state` 取 `loading`、`ready`、`empty`、`empty-filtered`、`error`、`not-found`、`denied` 七个值 |
| `COMP-F04-003` | 文件行 | 新建 | 文件页列表内 | 两行式只读行，承载名称、类别徽标、大小、类型与创建时间 |
| `COMP-F04-004` | 类别筛选 | 复用并扩展 | 文件页头部 | 复用原生 `select` 与 `Input` 组件的 `select` 变体，新增 96×32 尺寸变体与四个固定选项 |
| `COMP-F04-005` | 文件状态块 | 新建 | 文件页内容区 | 五个变体：首次为空、筛选为空、可恢复错误、会话不存在、无权限 |
| `COMP-F04-006` | 状态块按钮 | 复用并扩展 | 状态块内 | 复用 `Button` 组件，新增块内 44 高、100% 宽尺寸变体；`primary` 用于重试，`secondary` 用于刷新、返回与复制 |
| `COMP-F04-007` | 加载骨架 | 复用并扩展 | 文件页内容区 | 复用 `Skeleton` 的块形态，新增静态 3 行、行高 64 的变体，不加动画 |

组件八态矩阵按组件逐行写，每态写明触发条件、可见结果与断言。八态描述组件，页面状态描述整页，两处用同一套词，不另起名。

| 组件 | 状态 | 触发条件 | 可见结果与视觉差异 | 断言 |
|---|---|---|---|---|
| `COMP-F04-001` 文件标签项 | 默认 | 文件页未激活或其它标签选中 | 32×32 透明底，图标 20，颜色 `--muted` | 框测 32×32；图标计算色 `rgb(104, 107, 115)` |
| `COMP-F04-001` 文件标签项 | 悬停 | 指针移入且未选中 | 底 `--surface-3`，图标 `--ink-2` | 背景计算值 `rgb(239, 237, 232)` |
| `COMP-F04-001` 文件标签项 | 聚焦 | 键盘 Tab 或方向键进入 | 2px `--accent` 轮廓、偏移 2px，可见面积 100% | `outline-width` 2px、`outline-offset` 2px、对比 6.43:1 |
| `COMP-F04-001` 文件标签项 | 按下 | 指针按下未释放 | 底 `--accent-line`，图标 `--accent` | 背景计算值 `rgb(214, 214, 250)` |
| `COMP-F04-001` 文件标签项 | 禁用 | 不适用：标签永不禁用，空态与错误态也必须能进入 | 无禁用样式 | 标签节点没有 `disabled` 属性 |
| `COMP-F04-001` 文件标签项 | 加载 | 不适用：标签自身不发请求，加载在容器表达 | 标签外观不变 | 激活后标签立即 `aria-selected="true"` |
| `COMP-F04-001` 文件标签项 | 空 | 不适用：空态在容器内表达 | 标签外观不变 | 空态节点出现在容器内 |
| `COMP-F04-001` 文件标签项 | 错误 | 不适用：错误在容器内表达 | 标签外观不变 | 错误节点出现在容器内 |
| `COMP-F04-002` 文件页容器 | 默认 | 响应成功且 `files.length` 大于 0 | 头部 48 高、列表可见、筛选可用、`data-state="ready"` | 行数等于 `files.length` |
| `COMP-F04-002` 文件页容器 | 悬停 | 不适用：容器不接收指针态 | 无悬停样式 | 容器没有 hover 规则 |
| `COMP-F04-002` 文件页容器 | 聚焦 | 不适用：容器不进 Tab 序列，焦点落在内部控件 | 无容器焦点环 | 容器没有 `tabindex` 属性 |
| `COMP-F04-002` 文件页容器 | 按下 | 不适用：容器不可点击 | 无按下样式 | 容器没有 click 处理器 |
| `COMP-F04-002` 文件页容器 | 禁用 | 不适用：整页不禁用，错误用状态块替换内容 | 无禁用样式 | 筛选与按钮在错误态按各自规则禁用 |
| `COMP-F04-002` 文件页容器 | 加载 | 请求发出至返回、点击重试、切换类别 | 3 行骨架、列表不渲染、筛选禁用、`data-state="loading"`、容器 `aria-busy="true"` | 行节点 0，骨架节点 3 |
| `COMP-F04-002` 文件页容器 | 空 | `files.length` 等于 0 | 状态块可见、列表不渲染、行 0、`data-state` 取 `empty` 或 `empty-filtered`、页面不出现「共 N 个」 | 空态节点存在，行 0，页面不出现总数文本 |
| `COMP-F04-002` 文件页容器 | 错误 | 5xx、网络、超时、400、404、403 | 错误块可见、列表不渲染、行 0、`data-state` 取 `error`、`not-found` 或 `denied`、筛选禁用 | 行 0，错误块 `role="alert"` |
| `COMP-F04-003` 文件行 | 默认 | 就绪态每个文件一行 | 两行式：名称 14/20，元信息 12/18，顶部 1px `--line-soft`，最小高 64 | 行数等于 `files.length`，每行文本含名称、大小、类型、时间 |
| `COMP-F04-003` 文件行 | 悬停 | 不适用：只读行，不做可点击暗示 | 无悬停变化 | 行没有 hover 规则 |
| `COMP-F04-003` 文件行 | 聚焦 | 不适用：行不进 Tab 序列 | 无焦点环 | 行没有 `tabindex` |
| `COMP-F04-003` 文件行 | 按下 | 不适用：行不可点击 | 无按下变化 | 行没有 click 处理器 |
| `COMP-F04-003` 文件行 | 禁用 | 不适用：行不单独禁用 | 无禁用样式 | 行没有 `aria-disabled` |
| `COMP-F04-003` 文件行 | 加载 | 不适用：加载时行不渲染，由骨架替代 | 行节点 0 | 加载态行节点 0 |
| `COMP-F04-003` 文件行 | 空 | 不适用：空态行数为 0 | 行节点 0 | 空态行节点 0 |
| `COMP-F04-003` 文件行 | 错误 | 不适用：错误态行数为 0 | 行节点 0 | 错误态行节点 0 |
| `COMP-F04-004` 类别筛选 | 默认 | 就绪态或空态 | 96×32，1px `--muted` 边框，圆角 6，文字 12 `--ink`，值「全部」 | 框测 96×32，边框色 `rgb(104, 107, 115)` |
| `COMP-F04-004` 类别筛选 | 悬停 | 指针移入且可用 | 边框 `--ink-2` | 边框色 `rgb(58, 60, 67)` |
| `COMP-F04-004` 类别筛选 | 聚焦 | 键盘聚焦 | 2px `--accent` 轮廓、偏移 2px，边框 `--accent` | `outline` 2px，对比 7.14:1 |
| `COMP-F04-004` 类别筛选 | 按下 | 展开下拉 | 底 `--surface-2`，其余不变 | 背景计算值 `rgb(244, 243, 239)` |
| `COMP-F04-004` 类别筛选 | 禁用 | 加载、错误、会话不存在、无权限四态 | 底 `--surface-2`、边框 `--line`、文字 `--faint`、光标 `not-allowed` | `disabled` 属性存在 |
| `COMP-F04-004` 类别筛选 | 加载 | 与禁用合并：等待期禁用筛选，不叠加转圈 | 同一套禁用视觉 | 筛选内没有 spinner 节点 |
| `COMP-F04-004` 类别筛选 | 空 | 不适用：选项固定四项，不随数据变化 | 四个选项始终存在 | `option` 数量为 4 |
| `COMP-F04-004` 类别筛选 | 错误 | 不适用：错误由容器表达，筛选禁用 | 同禁用视觉 | 错误态筛选 `disabled` |
| `COMP-F04-005` 文件状态块 | 默认 | 不适用：块只在空态或错误态渲染 | 无默认形态 | 就绪态没有状态块节点 |
| `COMP-F04-005` 文件状态块 | 悬停 | 不适用：块不可交互，内部按钮另有状态 | 无悬停变化 | 块没有 hover 规则 |
| `COMP-F04-005` 文件状态块 | 聚焦 | 不适用：块不获焦，焦点落在按钮 | 无块焦点环 | 块没有 `tabindex` |
| `COMP-F04-005` 文件状态块 | 按下 | 不适用：块不可点击 | 无按下变化 | 块没有 click 处理器 |
| `COMP-F04-005` 文件状态块 | 禁用 | 不适用：块没有禁用形态 | 无禁用样式 | 块没有 `aria-disabled` |
| `COMP-F04-005` 文件状态块 | 加载 | 不适用：加载由骨架表达 | 加载态没有状态块节点 | 加载态状态块节点 0 |
| `COMP-F04-005` 文件状态块 | 空 | `files.length` 等于 0 | 空态变体：图标 24、标题 13/18 600 `--ink`、说明 12/18 `--muted`、一个主行动；首次为空用「刷新」，筛选为空用「查看全部」 | 空态节点存在，按钮可访问名称匹配文案表 |
| `COMP-F04-005` 文件状态块 | 错误 | 5xx、网络、超时、400、404、403 | 错误变体：`--danger-soft` 底、1px `--danger` 边框、标题 13/18 600 `--ink`、说明 12/18 `--ink-2`、一至两个行动；`role="alert"` | 错误节点存在，`role="alert"`，行 0 |
| `COMP-F04-006` 状态块按钮 | 默认 | 空态或错误态 | 100% 宽（最小 88）、44 高、圆角 8；`primary` 底 `--accent` 白字，`secondary` 底 `--surface`、1px `--muted` 边框、字 `--ink-2` | 框测高度 44 |
| `COMP-F04-006` 状态块按钮 | 悬停 | 指针移入 | `primary` 亮度 1.08；`secondary` 底 `--surface-2`、边框 `--ink-2` | 计算样式 `filter: brightness(1.08)`；背景 `rgb(244, 243, 239)` |
| `COMP-F04-006` 状态块按钮 | 聚焦 | 键盘聚焦 | 2px `--accent` 轮廓、偏移 2px | `outline` 2px，对比 7.14:1 |
| `COMP-F04-006` 状态块按钮 | 按下 | 指针按下 | `primary` 亮度 0.92 并下移 1px；`secondary` 底 `--surface-3` 并下移 1px | `transform` 矩阵含 1px 位移 |
| `COMP-F04-006` 状态块按钮 | 禁用 | 不适用：按钮只在可操作时渲染，忙碌用加载态表达 | 无禁用渲染 | 错误态与空态按钮没有 `disabled` 属性 |
| `COMP-F04-006` 状态块按钮 | 加载 | 重试请求进行中 | `primary` 文案「重试中…」、`aria-busy="true"`、底 `--accent-soft`、字 `--accent`、不可重复点击 | 请求计数不增加；按钮文案匹配 |
| `COMP-F04-006` 状态块按钮 | 空 | 不适用：按钮不承载数据 | 无形态 | 空态按钮存在且可点 |
| `COMP-F04-006` 状态块按钮 | 错误 | 不适用：按钮是恢复入口，不进入错误态 | 无形态 | 错误态按钮存在且可点 |
| `COMP-F04-007` 加载骨架 | 默认 | 不适用：骨架只在加载态渲染 | 就绪态没有骨架节点 | 就绪态骨架节点 0 |
| `COMP-F04-007` 加载骨架 | 悬停 | 不适用：骨架不可交互 | 无悬停变化 | 骨架没有 hover 规则 |
| `COMP-F04-007` 加载骨架 | 聚焦 | 不适用：骨架不获焦 | 无焦点环 | 骨架没有 `tabindex` |
| `COMP-F04-007` 加载骨架 | 按下 | 不适用：骨架不可点击 | 无按下变化 | 骨架没有 click 处理器 |
| `COMP-F04-007` 加载骨架 | 禁用 | 不适用：骨架没有禁用形态 | 无禁用样式 | 骨架没有 `aria-disabled` |
| `COMP-F04-007` 加载骨架 | 加载 | `data-state="loading"` | 3 行，每行 64 高、顶部 1px `--line-soft`，行内两条 `--surface-2` 占位条（14 高 40% 宽、12 高 70% 宽），静态无动画，容器 `role="status"`、`aria-label="文件加载中…"` | 骨架行 3，文件行 0，`animation` 为 `none` |
| `COMP-F04-007` 加载骨架 | 空 | 不适用：空态不渲染骨架 | 空态骨架节点 0 | 空态骨架节点 0 |
| `COMP-F04-007` 加载骨架 | 错误 | 不适用：错误态不渲染骨架 | 错误态骨架节点 0 | 错误态骨架节点 0 |

事件到状态的转移关系逐行写，未定义的事件按「保持原状态」处理，E-16 给出一个非法事件不改变状态的断言。

| 编号 | 事件 | 前置状态 | 目标状态 | 副作用与断言 |
|---|---|---|---|---|
| E-01 | 激活「文件」标签（首次进入或重新进入） | 未加载 | `loading` | 发 1 次 GET，默认不带 `kind`；记录请求序号；清空旧行；筛选禁用 |
| E-02 | 响应成功且 `files.length` 大于 0 | `loading` | `ready` | 按响应顺序渲染 N 行，行数等于 `files.length`；筛选可用 |
| E-03 | 响应成功、`files.length` 等于 0、类别为「全部」 | `loading` | `empty` | 行 0；显示首次为空；不渲染总数；筛选可用 |
| E-04 | 响应成功、`files.length` 等于 0、类别为单项 | `loading` | `empty-filtered` | 行 0；显示筛选为空与「查看全部」；筛选可用 |
| E-05 | HTTP 5xx 或网络失败 | `loading` | `error` | 行 0；显示可恢复错误与「重试」；筛选禁用；文案 C-12 与 C-13 |
| E-06 | 请求 10 秒未返回 | `loading` | `error` | 中止请求；显示超时错误 C-15；「重试」可点；筛选禁用 |
| E-07 | HTTP 404 | `loading` | `not-found` | 行 0；标题「会话不存在」；不渲染空态节点；「返回会话列表」与「复制诊断信息」可点 |
| E-08 | HTTP 403 | `loading` | `denied` | 行 0；显示无权限文案与联系指引；不渲染空态节点 |
| E-09 | HTTP 400 | `loading` | `error` | 行 0；显示「类别参数不合法」；「重置为全部」可点；筛选禁用 |
| E-10 | 点击「重试」 | `error` | `loading`（按钮 busy） | 请求计数加 1；按钮文案「重试中…」、`aria-busy="true"`；不重复点击 |
| E-11 | 重试成功或再次失败 | `loading`（按钮 busy） | `ready`、`empty`、`empty-filtered` 或 `error` | 成功按 E-02 至 E-04；失败保持 `error` 并把说明换成 C-14 |
| E-12 | 切换类别 | `ready`、`empty`、`empty-filtered` 或 `error` | `loading` | 中止旧请求；发新请求，选中「全部」不带参、单项带 `kind`；只渲染最新序号响应 |
| E-13 | 点击「查看全部」（筛选为空） | `empty-filtered` | `loading` | 类别重置为「全部」；发一次不带参请求 |
| E-14 | 切换右栏标签、关闭抽屉、切换会话 | 任意 | 未加载 | 中止在途请求；丢弃迟到响应；下次进入重新请求；类别重置为「全部」 |
| E-15 | 迟到响应（序号不等于当前序号） | 任意 | 保持原状态 | 丢弃响应，不写 UI、不改文案、不移动焦点 |
| E-16 | 点击已激活的「文件」标签、重试进行中再次点击「重试」、加载中切换到当前类别 | 任意 | 保持原状态 | 不新增请求；不出现错误提示；请求计数不变 |
| E-17 | 点击「复制诊断信息」 | `not-found` 或 `denied` | 保持原状态 | 按钮文案变「已复制」并在 2 秒后恢复；`role="status"` 区播报「诊断信息已复制」 |

组件登记按新增组件、新增变体两项命中。新增组件 3 个，新增变体 3 个，改动组件公开 API 0 个，视觉规范变更 0 个。截图路径在阶段二实现后由前端按 375、768、1180、1600 四档采集并回填，本阶段未产出，缺口列在「自证」的未验证项。

| 组件编号 | 组件名 | 变体 | 截图路径 | 命中情形 |
|---|---|---|---|---|
| `COMP-F04-001` | 文件标签项 | 图标条第 4 项实例 | 待阶段二采集：1180、1600 常驻档，768 抽屉档；375 不渲染 | 新增实例 |
| `COMP-F04-002` | 文件页容器 | 默认 | 待阶段二采集：375、768、1180、1600 四档 | 新增组件 |
| `COMP-F04-003` | 文件行 | 默认 | 待阶段二采集：四档 | 新增组件 |
| `COMP-F04-004` | 类别筛选 | 96×32 尺寸变体 | 待阶段二采集：四档 | 新增变体 |
| `COMP-F04-005` | 文件状态块 | 首次为空、筛选为空、可恢复错误、会话不存在、无权限 | 待阶段二采集：四档 | 新增组件 |
| `COMP-F04-006` | 状态块按钮 | 块内 44 高、100% 宽 | 待阶段二采集：四档 | 新增变体 |
| `COMP-F04-007` | 加载骨架 | 静态 3 行 | 待阶段二采集：四档 | 新增变体 |

### 空态、加载、错误与权限

四类页面状态按触发条件与界面表现逐条写，固定文案按下方文案表编号引用。四类状态与组件八态的关系是：八态描述单个组件的外观，四类状态描述整页的内容替换，两处用同一套词，不另起名。

| 页面状态 | 触发条件 | 界面表现 | 固定文案 | 行动与入口 |
|---|---|---|---|---|
| 空（首次） | `files.length` 等于 0 且类别为「全部」 | `data-state="empty"`；状态块居中；列表不渲染；行 0；不出现文件总数 | C-06、C-07 | 主行动「刷新」（C-08）重发一次请求 |
| 空（筛选） | `files.length` 等于 0 且类别为单项 | `data-state="empty-filtered"`；状态块居中；行 0 | C-09、C-10 | 主行动「查看全部」（C-11）把类别重置为「全部」并重发请求 |
| 加载 | 激活标签、点击重试、切换类别，请求在途 | `data-state="loading"`；3 行静态骨架；列表不渲染；筛选禁用；容器 `aria-busy="true"`；容器内有 `role="status"` 的加载播报 | C-05 | 无额外行动；10 秒未返回转超时错误 |
| 错误（可恢复） | HTTP 500、网络失败、10 秒超时 | `data-state="error"`；错误块 `role="alert"`；行 0；筛选禁用 | C-12、C-13、C-14、C-15、C-16 | 主行动「重试」重新发起同一请求，请求计数加 1 |
| 错误（参数不合法） | HTTP 400 | `data-state="error"`；错误块 `role="alert"`；行 0；筛选禁用 | C-17 | 主行动「重置为全部」把类别重置为「全部」并重发请求 |
| 错误（会话不存在） | HTTP 404 | `data-state="not-found"`；错误块 `role="alert"`；行 0；不渲染空态节点 | C-18 | 主行动「返回会话列表」退出文件页；次行动「复制诊断信息」（C-21）复制会话 id、类别、时间与状态码 |
| 权限（无权限） | HTTP 403 | `data-state="denied"`；错误块 `role="alert"`；行 0；不渲染空态节点 | C-19 | 次行动「复制诊断信息」把诊断信息交给管理员申请访问，主行动「返回会话列表」退出文件页 |

固定文案表供前端与测试逐字引用，界面不改写、不拆分句子。文案术语沿用产品原文「产物、上传、工作区、会话不存在、kind」，本次只有中文界面，没有中英译法分歧；文案裁定人是本变更设计 owner，术语修改需产品 owner 确认。

无权限不按空态处理，按权限错误态处理，理由是无权限与无文件是两件事，用同一条空态会把访问失败伪装成没有数据。

| 编号 | 位置 | 文案 |
|---|---|---|
| C-01 | 文件页标题 | 文件 |
| C-02 | 第 4 个标签项可访问名称 | 文件 |
| C-03 | 类别筛选可见标签 | 类别 |
| C-04 | 类别筛选选项 | 全部、产物、上传、工作区 |
| C-05 | 加载播报 | 文件加载中… |
| C-06 | 首次为空标题 | 本会话还没有文件 |
| C-07 | 首次为空说明 | 助手生成的产物、上传的附件与工作区文件会显示在这里。 |
| C-08 | 首次为空行动 | 刷新 |
| C-09 | 筛选为空标题 | 当前类别下没有文件 |
| C-10 | 筛选为空说明 | 切换到「全部」查看本会话的全部文件。 |
| C-11 | 筛选为空行动 | 查看全部 |
| C-12 | 可恢复错误标题 | 文件列表加载失败 |
| C-13 | 可恢复错误说明 | 服务暂时不可用，请稍后重试。 |
| C-14 | 重试仍失败说明 | 重试仍未成功，请检查网络后再次重试。 |
| C-15 | 超时错误标题与说明 | 加载超时；文件列表在 10 秒内没有返回，请检查网络后重试。 |
| C-16 | 网络错误标题与说明 | 网络连接中断；请检查网络后重试。 |
| C-17 | 参数不合法错误标题、说明与行动 | 类别参数不合法；kind 只支持 artifact\|upload\|workspace。；重置为全部 |
| C-18 | 会话不存在标题与说明 | 会话不存在；该会话可能已被删除或链接有误。 |
| C-19 | 无权限标题与说明 | 无权查看该会话文件；请联系会话所有者或管理员申请访问。 |
| C-20 | 重试按钮文案 | 重试；重试中… |
| C-21 | 复制诊断信息按钮文案 | 复制诊断信息；已复制 |
| C-22 | 复制结果播报 | 诊断信息已复制 |

### 令牌与可访问性

令牌来源是 `frontend/src/styles/tokens.css`，本次不新增、不改值、不改作用域、不废弃任何令牌，四项均不成立，因此不产出 `token-change.md`。判定为 `N/A：界面全部沿用 tokens.css 现有令牌，没有令牌新增、改值、改作用域或废弃，没有需要评审的令牌变更`，批准人是本变更设计 owner。影响面三句：受影响组件为 `COMP-F04-001` 至 `COMP-F04-007`，全部引用现有令牌，引用关系不变；受影响页面为会话右栏文件页 1 个，不新增路由；视觉基线不因令牌取值变化重采，文件页自身的四档截图由阶段二采集。

令牌镜像按 DTCG 的 `$type` 与 `$value` 登记，名称去掉 CSS 变量的两个连字符，取值与 tokens.css 同名同值。

| CSS 变量 | `$type` | `$value` | 用途 | 本次变化 |
|---|---|---|---|---|
| `--surface` | `color` | `#FFFFFF` | 面板与行底、主按钮文字 | 沿用 |
| `--surface-2` | `color` | `#F4F3EF` | 图标条底、徽标底、禁用底、骨架条、悬停底 | 沿用 |
| `--surface-3` | `color` | `#EFEDE8` | 标签悬停底、按钮按下底 | 沿用 |
| `--line` | `color` | `#E6E4DE` | 禁用边框 | 沿用 |
| `--line-soft` | `color` | `#EFEDE8` | 行分隔线与骨架分隔线 | 沿用 |
| `--ink` | `color` | `#16171B` | 主文本、标题、主按钮文字对照 | 沿用 |
| `--ink-2` | `color` | `#3A3C43` | 次文本、徽标文字、次按钮文字 | 沿用 |
| `--muted` | `color` | `#686B73` | 元信息、未选中图标、说明文字、筛选边框 | 沿用 |
| `--faint` | `color` | `#9A9CA4` | 禁用文字、空态装饰图标 | 沿用 |
| `--accent` | `color` | `#3D3DE0` | 主按钮底、焦点轮廓、选中图标、错误恢复入口 | 沿用 |
| `--accent-soft` | `color` | `#EEEEFC` | 标签选中底、按钮忙碌底 | 沿用 |
| `--accent-line` | `color` | `#D6D6FA` | 标签按下底 | 沿用 |
| `--danger` | `color` | `#C43D49` | 错误边框与错误图标 | 沿用 |
| `--danger-soft` | `color` | `#FBEEEF` | 错误块底 | 沿用 |
| `--overlay-scrim` | `color` | `rgba(22, 23, 27, 0.34)` | 768 至 1179 档抽屉遮罩 | 沿用 |
| `--rail` | `dimension` | `320px` | 右栏总宽与抽屉宽 | 沿用 |
| `--rail-task-panel` | `dimension` | `280px` | 文件页内容区宽 | 沿用 |
| `--rail-strip` | `dimension` | `40px` | 图标条宽 | 沿用 |
| `--sp-4` | `dimension` | `4px` | 标签外边距、元信息间距 | 沿用 |
| `--sp-8` | `dimension` | `8px` | 图标项间距、头部间距、行动间距 | 沿用 |
| `--sp-12` | `dimension` | `12px` | 行上下内边距、骨架上下内边距 | 沿用 |
| `--sp-16` | `dimension` | `16px` | 左右内边距、行动上边距 | 沿用 |
| `--sp-24` | `dimension` | `24px` | 错误块上下内边距 | 沿用 |
| `--sp-32` | `dimension` | `32px` | 空态上下内边距 | 沿用 |
| `--sp-48` | `dimension` | `48px` | 头部高 | 沿用 |
| `--sp-64` | `dimension` | `64px` | 行最小高、骨架行高 | 沿用 |
| `--space-6` | `dimension` | `6px` | 徽标左右内边距 | 沿用 |
| `--r-4` | `dimension` | `4px` | 徽标圆角、骨架条圆角 | 沿用 |
| `--r-6` | `dimension` | `6px` | 标签项圆角、筛选圆角 | 沿用 |
| `--r-8` | `dimension` | `8px` | 按钮圆角、错误块圆角 | 沿用 |
| `--size-20` | `dimension` | `20px` | 徽标高、标题行高 | 沿用 |
| `--size-32` | `dimension` | `32px` | 标签项尺寸、筛选高 | 沿用 |
| `--icon-20` | `dimension` | `20px` | 标签项图标 | 沿用 |
| `--icon-24` | `dimension` | `24px` | 状态块装饰图标 | 沿用 |
| `--font-11` | `dimension` | `11px` | 徽标字号 | 沿用 |
| `--font-12` | `dimension` | `12px` | 元信息、筛选、说明文字字号 | 沿用 |
| `--font-13` | `dimension` | `13px` | 状态标题、按钮字号 | 沿用 |
| `--font-14` | `dimension` | `14px` | 文件名、页面标题字号 | 沿用 |
| `--sans` | `fontFamily` | `"Segoe UI Variable", "Segoe UI", "PingFang SC", "Microsoft YaHei", sans-serif` | 全部界面文字字体族 | 沿用 |

断点与字号变化值逐档写，四档之间字号不变，变化只在右栏形态。

| 断点 | 右栏形态 | 文件页形态 | 名称字号 | 元信息字号 | 徽标字号 | 标题字号 | 筛选字号 |
|---|---|---|---|---|---|---|---|
| 375 | 不渲染 | 无入口（待验证决策 D-01） | 不适用 | 不适用 | 不适用 | 不适用 | 不适用 |
| 768 | 40 图标条加 320 覆盖抽屉 | 抽屉内 280 内容区 | 14px | 12px | 11px | 14px | 12px |
| 1180 | 320 常驻 | 280 内容区 | 14px | 12px | 11px | 14px | 12px |
| 1600 | 320 常驻 | 280 内容区 | 14px | 12px | 11px | 14px | 12px |

对比度按 WCAG 相对亮度公式用 tokens.css 取值计算，正文与控件全部达标，禁用态与装饰线单独登记。

| 用途 | 前景 | 背景 | 计算值 | 阈值 | WCAG | 判定 |
|---|---|---|---|---|---|---|
| 文件名 | `#16171B` | `#FFFFFF` | 17.91:1 | ≥4.5:1 | 1.4.3 | 通过 |
| 元信息与说明 | `#686B73` | `#FFFFFF` | 5.33:1 | ≥4.5:1 | 1.4.3 | 通过 |
| 徽标文字 | `#3A3C43` | `#F4F3EF` | 9.92:1 | ≥4.5:1 | 1.4.3 | 通过 |
| 未选中标签图标 | `#686B73` | `#F4F3EF` | 4.80:1 | ≥3:1 | 1.4.11 | 通过 |
| 选中标签图标 | `#3D3DE0` | `#EEEEFC` | 6.21:1 | ≥3:1 | 1.4.11 | 通过 |
| 筛选文字 | `#16171B` | `#FFFFFF` | 17.91:1 | ≥4.5:1 | 1.4.3 | 通过 |
| 筛选边框 | `#686B73` | `#FFFFFF` | 5.33:1 | ≥3:1 | 1.4.11 | 通过 |
| 焦点轮廓（面板内） | `#3D3DE0` | `#FFFFFF` | 7.14:1 | ≥3:1 | 1.4.11 | 通过 |
| 焦点轮廓（图标条） | `#3D3DE0` | `#F4F3EF` | 6.43:1 | ≥3:1 | 1.4.11 | 通过 |
| 主按钮文字 | `#FFFFFF` | `#3D3DE0` | 7.14:1 | ≥4.5:1 | 1.4.3 | 通过 |
| 次按钮文字 | `#3A3C43` | `#FFFFFF` | 11.01:1 | ≥4.5:1 | 1.4.3 | 通过 |
| 次按钮边框 | `#686B73` | `#FFFFFF` | 5.33:1 | ≥3:1 | 1.4.11 | 通过 |
| 错误标题 | `#16171B` | `#FBEEEF` | 15.84:1 | ≥4.5:1 | 1.4.3 | 通过 |
| 错误正文 | `#3A3C43` | `#FBEEEF` | 9.74:1 | ≥4.5:1 | 1.4.3 | 通过 |
| 错误边框与图标 | `#C43D49` | `#FBEEEF` | 4.52:1 | ≥3:1 | 1.4.11 | 通过 |
| 空态说明 | `#686B73` | `#FFFFFF` | 5.33:1 | ≥4.5:1 | 1.4.3 | 通过 |
| 禁用文字 | `#9A9CA4` | `#EFEDE8` | 2.34:1 | 不适用 | 1.4.3 例外 | 禁用态豁免，单独登记 |
| 行分隔线 | `#EFEDE8` | `#FFFFFF` | 1.17:1 | 不适用 | 1.4.11 例外 | 装饰性分隔，不承担信息 |

可访问性按 `domains/product-design.md` 的七项逐项给结论与证据落点，未产出的证据标「待验证」，不写「通过」。

| 项 | 结论与数值 | 证据落点 | WCAG 条目 | 状态 |
|---|---|---|---|---|
| 键盘操作 | 主路径只用 Tab、Shift+Tab、Enter、Space、Esc 与 ↑、↓、Home、End 完成；标签组手动激活，方向键移动焦点、Enter 或 Space 激活；面板内 Tab 顺序为类别筛选与状态块按钮，文件行不进入 Tab 序列；768 至 1179 抽屉按 Esc 关闭并把焦点还给第 4 项；没有键盘陷阱 | 阶段二焦点序列脚本与焦点截图 | 2.1.1、2.1.2、2.4.3 | 待验证 |
| 焦点可见 | 可聚焦元素轮廓 2px、偏移 2px；轮廓与相邻底色对比在面板内 7.14:1、在图标条 6.43:1；聚焦元素可见面积不低于 90%，滚动容器设 `scroll-margin-block-start: 56px`，44 高按钮完整可见时可见比例为 1.0，最不利情形不低于 90% | 计算样式读取与聚焦截图；对比度见本文件对比度表 | 2.4.7、2.4.11 | 对比度已计算，遮挡比例待验证 |
| 可访问名称 | 第 4 项名称「文件」；类别筛选可见标签「类别」并通过 `aria-labelledby` 关联；重试、刷新、查看全部、返回会话列表、复制诊断信息按钮文本即名称；文件行可访问文本含名称与元信息；装饰图标对辅助技术隐藏 | 阶段二无障碍树快照 | 4.1.2 | 待验证 |
| 对比度 | 18 组前景与背景的比值见对比度表，16 组达标，禁用文字与行分隔线按例外登记；正文最低 5.33:1，非文本最低 4.52:1 | `.tmp/CHG-FILE-158/design-selfcheck.log` 的对比度计算输出 | 1.4.3、1.4.11 | 已计算 |
| 错误识别 | 五类错误各有原因与改法；错误块 `role="alert"`；重试失败后说明换成 C-14；错误不只靠颜色；400 写出三个合法值；404 与 403 的返回或联系入口在错误块内可聚焦 | 阶段二错误态截图与文案断言 | 3.3.1、3.3.3 | 待验证 |
| 减少动效 | 只有背景色、文字色与边框色过渡 120ms；按下位移 1px 为瞬时状态；`prefers-reduced-motion: reduce` 下过渡 0s、骨架无动画、无位移动画 | 阶段二计算样式与媒体查询模拟 | 2.3.3 | 待验证 |
| 目标尺寸 | 第 4 项 32×32、筛选 96×32，满足 24×24，未达 44×44 触控档并按例外登记；四个按钮高 44、最小宽 88，满足主操作 44×44；文件行不可交互 | 阶段二 `getBoundingClientRect` 测量与例外批准记录 | 2.5.8 | 待验证 |

目标尺寸例外逐条写确认人与验证结果落地。

| 元素 | 实际尺寸 | 阈值 | WCAG | 判定 | 例外登记 |
|---|---|---|---|---|---|
| 第 4 个标签项 | 32×32 | ≥24×24 | 2.5.8 | 通过 24 档，44 触控档未达 | D-02 |
| 类别筛选 | 96×32 | ≥24×24 | 2.5.8 | 通过 24 档，44 触控档未达 | D-03 |
| 刷新按钮 | 最小 88×44 | ≥44×44 | 2.5.8 | 通过 | 无 |
| 重试按钮 | 100%×44 | ≥44×44 | 2.5.8 | 通过 | 无 |
| 返回会话列表按钮 | 100%×44 | ≥44×44 | 2.5.8 | 通过 | 无 |
| 复制诊断信息按钮 | 100%×44 | ≥44×44 | 2.5.8 | 通过 | 无 |
| 文件行 | 不可交互 | 不适用 | 2.5.8 | 不适用 | 无 |
| 类别徽标 | 不可交互 | 不适用 | 2.5.8 | 不适用 | 无 |

目标尺寸例外两条：第 4 个标签项 32×32 与类别筛选 96×32 未达 44×44 触控档。确认人：用户。验证结果落地：本 spec 的「设计约束」节与「待验证的设计决策」D-02、D-03。

文件页的 ARIA 契约如下，前端按此实现，测试按此断言。

| 元素 | 角色 | 属性 |
|---|---|---|
| 图标条 | `tablist` | `aria-orientation="vertical"`、`aria-label="右栏标签"` |
| 第 4 个标签项 | `tab` | `aria-selected`、`aria-controls="file-panel"`、`id="rail-tab-files"`、未选中 `tabindex="-1"` |
| 文件页容器 | `tabpanel` | `id="file-panel"`、`aria-labelledby="rail-tab-files"`、`aria-busy` 在加载态为 `true` |
| 文件列表 | `list` | 无额外属性 |
| 文件行 | `listitem` | 无额外属性；文本含名称与元信息 |
| 加载骨架 | 容器内状态区 | `role="status"`、`aria-label="文件加载中…"` |
| 错误块 | `alert` | 标题与说明为块内文本，按钮为块内可聚焦元素 |
| 复制结果播报 | `status` | `aria-live="polite"`，文本 C-22 |
| 类别筛选 | 原生 `select` | 可见标签「类别」通过 `for` 与 `id` 关联 |

200% 缩放与文本放大按以下约束执行：文件名与元信息允许按任意字符折行，行高由内容决定，不设固定高度、不设行数截断，面板内不出现横向滚动；状态块标题与说明同样折行；按钮文本放大后按钮高度保持 44 不小于法定目标，宽度按内容撑开。

### 设计约束

界面几何与视觉规则逐条写，七项齐全。采样点写测量方式，容差写允许偏差。

| 编号 | 选择器 | 属性 | 数值 | 单位 | 断点 | 采样点 | 容差 | 令牌 |
|---|---|---|---|---|---|---|---|---|
| VR-01 | `[data-rail-tabs]` | width | 40 | px | 375/768/1180/1600 | `getBoundingClientRect` | 0px | `--rail-strip` |
| VR-02 | `[data-rail-tabs]` | background-color | var(--surface-2) | 令牌 | 375/768/1180/1600 | 截图 2× 取色 | 色值完全相等 | `--surface-2` |
| VR-03 | `[data-rail-tabs]` | gap | 8 | px | 375/768/1180/1600 | `getComputedStyle` | 0px | `--sp-8` |
| VR-04 | `[data-rail-tab="files"]` | width | 32 | px | 375/768/1180/1600 | `getBoundingClientRect` | 0px | `--size-32` |
| VR-05 | `[data-rail-tab="files"]` | height | 32 | px | 375/768/1180/1600 | `getBoundingClientRect` | 0px | `--size-32` |
| VR-06 | `[data-rail-tab="files"]` | margin | 4px auto | px | 375/768/1180/1600 | `getComputedStyle` | 0px | `--sp-4` |
| VR-07 | `[data-rail-tab="files"]` | border-radius | 6 | px | 375/768/1180/1600 | `getComputedStyle` | 0px | `--r-6` |
| VR-08 | `[data-rail-tab="files"] [data-icon]` | width | 20 | px | 375/768/1180/1600 | `getBoundingClientRect` | 0px | `--icon-20` |
| VR-09 | `[data-rail-tab="files"]` | color | var(--muted) | 令牌 | 375/768/1180/1600 | `getComputedStyle` | 色值完全相等 | `--muted` |
| VR-10 | `[data-rail-tab="files"]:hover` | background-color | var(--surface-3) | 令牌 | 375/768/1180/1600 | 悬停后取计算值 | 色值完全相等 | `--surface-3` |
| VR-11 | `[data-rail-tab="files"]:hover` | color | var(--ink-2) | 令牌 | 375/768/1180/1600 | 悬停后取计算值 | 色值完全相等 | `--ink-2` |
| VR-12 | `[data-rail-tab="files"][aria-selected="true"]` | background-color | var(--accent-soft) | 令牌 | 375/768/1180/1600 | 激活后取计算值 | 色值完全相等 | `--accent-soft` |
| VR-13 | `[data-rail-tab="files"][aria-selected="true"]` | color | var(--accent) | 令牌 | 375/768/1180/1600 | 激活后取计算值 | 色值完全相等 | `--accent` |
| VR-14 | `[data-rail-tab="files"]:active` | background-color | var(--accent-line) | 令牌 | 375/768/1180/1600 | 按下时取计算值 | 色值完全相等 | `--accent-line` |
| VR-15 | `[data-rail-tab="files"]:active` | color | var(--accent) | 令牌 | 375/768/1180/1600 | 按下时取计算值 | 色值完全相等 | `--accent` |
| VR-16 | `[data-file-page] :focus-visible` | outline | 2px solid var(--accent) | px | 375/768/1180/1600 | 键盘聚焦后取计算值 | 0px | `--accent` |
| VR-17 | `[data-file-page] :focus-visible` | outline-offset | 2 | px | 375/768/1180/1600 | 键盘聚焦后取计算值 | 0px | 无 |
| VR-18 | `[data-file-page]` | width | 280 | px | 768/1180/1600 | `getBoundingClientRect` | 0px | `--rail-task-panel` |
| VR-19 | `[data-file-page]` | width | 0 | px | 375 | DOM 查询节点数 | 0px | 无 |
| VR-20 | `[data-file-page]` | height | 100 | % | 768/1180/1600 | `getBoundingClientRect` | 0px | 无 |
| VR-21 | `[data-file-page]` | background-color | var(--surface) | 令牌 | 768/1180/1600 | 截图 2× 取色 | 色值完全相等 | `--surface` |
| VR-22 | `[data-file-page]` | flex-flow | column nowrap | 关键字 | 768/1180/1600 | `getComputedStyle` | 文本完全相等 | 无 |
| VR-23 | `[data-file-body]` | overflow-y | auto | 关键字 | 768/1180/1600 | `getComputedStyle` | 文本完全相等 | 无 |
| VR-24 | `[data-file-body]` | overscroll-behavior | contain | 关键字 | 768/1180/1600 | `getComputedStyle` | 文本完全相等 | 无 |
| VR-25 | `[data-file-header]` | height | 48 | px | 768/1180/1600 | `getBoundingClientRect` | 0px | `--sp-48` |
| VR-26 | `[data-file-header]` | padding | 0 16px | px | 768/1180/1600 | `getComputedStyle` | 0px | `--sp-16` |
| VR-27 | `[data-file-header]` | gap | 8 | px | 768/1180/1600 | `getComputedStyle` | 0px | `--sp-8` |
| VR-28 | `[data-file-title]` | font | 600 14px/20px var(--sans) | px | 768/1180/1600 | `getComputedStyle` | 0px | `--font-14`、`--size-20`、`--sans` |
| VR-29 | `[data-file-title]` | color | var(--ink) | 令牌 | 768/1180/1600 | `getComputedStyle` | 色值完全相等 | `--ink` |
| VR-30 | `[data-file-filter-label]` | font | 400 12px/16px var(--sans) | px | 768/1180/1600 | `getComputedStyle` | 0px | `--font-12`、`--sans` |
| VR-31 | `[data-file-filter-label]` | color | var(--muted) | 令牌 | 768/1180/1600 | `getComputedStyle` | 色值完全相等 | `--muted` |
| VR-32 | `select[data-file-kind]` | width | 96 | px | 768/1180/1600 | `getBoundingClientRect` | 0px | 无 |
| VR-33 | `select[data-file-kind]` | height | 32 | px | 768/1180/1600 | `getBoundingClientRect` | 0px | `--size-32` |
| VR-34 | `select[data-file-kind]` | border | 1px solid var(--muted) | px | 768/1180/1600 | `getComputedStyle` | 0px | `--muted` |
| VR-35 | `select[data-file-kind]` | border-radius | 6 | px | 768/1180/1600 | `getComputedStyle` | 0px | `--r-6` |
| VR-36 | `select[data-file-kind]` | font | 400 12px/16px var(--sans) | px | 768/1180/1600 | `getComputedStyle` | 0px | `--font-12`、`--sans` |
| VR-37 | `select[data-file-kind]` | padding | 0 8px | px | 768/1180/1600 | `getComputedStyle` | 0px | `--sp-8` |
| VR-38 | `select[data-file-kind]` | background-color | var(--surface) | 令牌 | 768/1180/1600 | `getComputedStyle` | 色值完全相等 | `--surface` |
| VR-39 | `select[data-file-kind]` | color | var(--ink) | 令牌 | 768/1180/1600 | `getComputedStyle` | 色值完全相等 | `--ink` |
| VR-40 | `select[data-file-kind]:disabled` | background-color | var(--surface-2) | 令牌 | 768/1180/1600 | 禁用态取计算值 | 色值完全相等 | `--surface-2` |
| VR-41 | `select[data-file-kind]:disabled` | color | var(--faint) | 令牌 | 768/1180/1600 | 禁用态取计算值 | 色值完全相等 | `--faint` |
| VR-42 | `[data-file-row]` | min-height | 64 | px | 768/1180/1600 | `getBoundingClientRect` | 0px | `--sp-64` |
| VR-43 | `[data-file-row]` | padding | 12px 16px | px | 768/1180/1600 | `getComputedStyle` | 0px | `--sp-12`、`--sp-16` |
| VR-44 | `[data-file-row]` | border-top | 1px solid var(--line-soft) | px | 768/1180/1600 | `getComputedStyle` | 0px | `--line-soft` |
| VR-45 | `[data-file-name]` | font | 500 14px/20px var(--sans) | px | 768/1180/1600 | `getComputedStyle` | 0px | `--font-14`、`--size-20`、`--sans` |
| VR-46 | `[data-file-name]` | color | var(--ink) | 令牌 | 768/1180/1600 | `getComputedStyle` | 色值完全相等 | `--ink` |
| VR-47 | `[data-file-name]` | overflow-wrap | anywhere | 关键字 | 768/1180/1600 | `getComputedStyle` | 文本完全相等 | 无 |
| VR-48 | `[data-file-meta]` | display | flex | 关键字 | 768/1180/1600 | `getComputedStyle` | 文本完全相等 | 无 |
| VR-49 | `[data-file-meta]` | flex-wrap | wrap | 关键字 | 768/1180/1600 | `getComputedStyle` | 文本完全相等 | 无 |
| VR-50 | `[data-file-meta]` | gap | 4 | px | 768/1180/1600 | `getComputedStyle` | 0px | `--sp-4` |
| VR-51 | `[data-file-meta]` | margin-top | 4 | px | 768/1180/1600 | `getComputedStyle` | 0px | `--sp-4` |
| VR-52 | `[data-file-kind-badge]` | height | 20 | px | 768/1180/1600 | `getBoundingClientRect` | 0px | `--size-20` |
| VR-53 | `[data-file-kind-badge]` | padding | 0 6px | px | 768/1180/1600 | `getComputedStyle` | 0px | `--space-6` |
| VR-54 | `[data-file-kind-badge]` | border-radius | 4 | px | 768/1180/1600 | `getComputedStyle` | 0px | `--r-4` |
| VR-55 | `[data-file-kind-badge]` | background-color | var(--surface-2) | 令牌 | 768/1180/1600 | 截图 2× 取色 | 色值完全相等 | `--surface-2` |
| VR-56 | `[data-file-kind-badge]` | color | var(--ink-2) | 令牌 | 768/1180/1600 | `getComputedStyle` | 色值完全相等 | `--ink-2` |
| VR-57 | `[data-file-kind-badge]` | font | 400 11px/20px var(--sans) | px | 768/1180/1600 | `getComputedStyle` | 0px | `--font-11`、`--sans` |
| VR-58 | `[data-file-size], [data-file-mime], [data-file-created]` | font | 400 12px/18px var(--sans) | px | 768/1180/1600 | `getComputedStyle` | 0px | `--font-12`、`--sans` |
| VR-59 | `[data-file-size], [data-file-mime], [data-file-created]` | color | var(--muted) | 令牌 | 768/1180/1600 | `getComputedStyle` | 色值完全相等 | `--muted` |
| VR-60 | `[data-file-skeleton]` | height | 64 | px | 768/1180/1600 | `getBoundingClientRect` | 0px | `--sp-64` |
| VR-61 | `[data-file-skeleton]` | padding | 12px 16px | px | 768/1180/1600 | `getComputedStyle` | 0px | `--sp-12`、`--sp-16` |
| VR-62 | `[data-file-skeleton]` | border-top | 1px solid var(--line-soft) | px | 768/1180/1600 | `getComputedStyle` | 0px | `--line-soft` |
| VR-63 | `[data-file-skeleton] [data-skeleton-bar]` | background-color | var(--surface-2) | 令牌 | 768/1180/1600 | 截图 2× 取色 | 色值完全相等 | `--surface-2` |
| VR-64 | `[data-file-skeleton] [data-skeleton-bar]` | border-radius | 4 | px | 768/1180/1600 | `getComputedStyle` | 0px | `--r-4` |
| VR-65 | `[data-file-empty]` | padding | 32px 16px | px | 768/1180/1600 | `getComputedStyle` | 0px | `--sp-32`、`--sp-16` |
| VR-66 | `[data-file-empty]` | text-align | center | 关键字 | 768/1180/1600 | `getComputedStyle` | 文本完全相等 | 无 |
| VR-67 | `[data-file-error]` | padding | 24px 16px | px | 768/1180/1600 | `getComputedStyle` | 0px | `--sp-24`、`--sp-16` |
| VR-68 | `[data-file-error]` | background-color | var(--danger-soft) | 令牌 | 768/1180/1600 | 截图 2× 取色 | 色值完全相等 | `--danger-soft` |
| VR-69 | `[data-file-error]` | border | 1px solid var(--danger) | px | 768/1180/1600 | `getComputedStyle` | 0px | `--danger` |
| VR-70 | `[data-file-error]` | border-radius | 8 | px | 768/1180/1600 | `getComputedStyle` | 0px | `--r-8` |
| VR-71 | `[data-file-block-title]` | font | 600 13px/18px var(--sans) | px | 768/1180/1600 | `getComputedStyle` | 0px | `--font-13`、`--sans` |
| VR-72 | `[data-file-block-title]` | color | var(--ink) | 令牌 | 768/1180/1600 | `getComputedStyle` | 色值完全相等 | `--ink` |
| VR-73 | `[data-file-empty] [data-file-block-text]` | color | var(--muted) | 令牌 | 768/1180/1600 | `getComputedStyle` | 色值完全相等 | `--muted` |
| VR-74 | `[data-file-error] [data-file-block-text]` | color | var(--ink-2) | 令牌 | 768/1180/1600 | `getComputedStyle` | 色值完全相等 | `--ink-2` |
| VR-75 | `[data-file-block-text]` | font | 400 12px/18px var(--sans) | px | 768/1180/1600 | `getComputedStyle` | 0px | `--font-12`、`--sans` |
| VR-76 | `[data-file-block-actions]` | display | flex | 关键字 | 768/1180/1600 | `getComputedStyle` | 文本完全相等 | 无 |
| VR-77 | `[data-file-block-actions]` | flex-direction | column | 关键字 | 768/1180/1600 | `getComputedStyle` | 文本完全相等 | 无 |
| VR-78 | `[data-file-block-actions]` | gap | 8 | px | 768/1180/1600 | `getComputedStyle` | 0px | `--sp-8` |
| VR-79 | `[data-file-block-actions]` | margin-top | 16 | px | 768/1180/1600 | `getComputedStyle` | 0px | `--sp-16` |
| VR-80 | `[data-file-retry], [data-file-back], [data-file-copy-diag]` | width | 100 | % | 768/1180/1600 | `getBoundingClientRect` | 0px | 无 |
| VR-81 | `[data-file-retry], [data-file-back], [data-file-copy-diag], [data-file-empty-action]` | height | 44 | px | 768/1180/1600 | `getBoundingClientRect` | 0px | 无 |
| VR-82 | `[data-file-empty-action]` | min-width | 88 | px | 768/1180/1600 | `getBoundingClientRect` | 0px | 无 |
| VR-83 | `[data-file-retry]` | background-color | var(--accent) | 令牌 | 768/1180/1600 | 截图 2× 取色 | 色值完全相等 | `--accent` |
| VR-84 | `[data-file-retry]` | color | var(--surface) | 令牌 | 768/1180/1600 | `getComputedStyle` | 色值完全相等 | `--surface` |
| VR-85 | `[data-file-retry], [data-file-back], [data-file-copy-diag], [data-file-empty-action]` | border-radius | 8 | px | 768/1180/1600 | `getComputedStyle` | 0px | `--r-8` |
| VR-86 | `[data-file-back], [data-file-copy-diag], [data-file-empty-action]` | background-color | var(--surface) | 令牌 | 768/1180/1600 | 截图 2× 取色 | 色值完全相等 | `--surface` |
| VR-87 | `[data-file-back], [data-file-copy-diag], [data-file-empty-action]` | border | 1px solid var(--muted) | px | 768/1180/1600 | `getComputedStyle` | 0px | `--muted` |
| VR-88 | `[data-file-back], [data-file-copy-diag], [data-file-empty-action]` | color | var(--ink-2) | 令牌 | 768/1180/1600 | `getComputedStyle` | 色值完全相等 | `--ink-2` |
| VR-89 | `[data-file-retry], [data-file-back], [data-file-copy-diag]` | font | 500 13px/18px var(--sans) | px | 768/1180/1600 | `getComputedStyle` | 0px | `--font-13`、`--sans` |
| VR-90 | `[data-file-empty-action]` | font | 400 13px/18px var(--sans) | px | 768/1180/1600 | `getComputedStyle` | 0px | `--font-13`、`--sans` |
| VR-91 | `[data-rail-tab="files"], [data-file-kind], [data-file-retry], [data-file-back], [data-file-copy-diag], [data-file-empty-action]` | transition | background-color 120ms, color 120ms, border-color 120ms | ms | 768/1180/1600 | `getComputedStyle` | ±10ms | 无 |
| VR-92 | `[data-rail-tab="files"], [data-file-kind], [data-file-retry], [data-file-back], [data-file-copy-diag], [data-file-empty-action]` | transition-duration | 0 | s | 768/1180/1600 | 模拟减少动效后取计算值 | 0s | 无 |
| VR-93 | `[data-file-page] :focus-visible` | scroll-margin-block-start | 56 | px | 768/1180/1600 | 键盘聚焦后 `getBoundingClientRect` | 0px | 无 |
| VR-94 | `[data-file-row]` | height | auto | 关键字 | 768/1180/1600 | `getComputedStyle` 与 200% 缩放复测 | 文本完全相等 | 无 |
| VR-95 | `[data-rail-drawer]` | width | 320 | px | 768 | `getBoundingClientRect` | 0px | `--rail` |
| VR-96 | `[data-rail-scrim]` | background-color | var(--overlay-scrim) | 令牌 | 768 | 截图 2× 取色 | 色值完全相等 | `--overlay-scrim` |
| VR-97 | `[data-file-page]` | overflow-x | hidden | 关键字 | 375/768/1180/1600 | 200% 缩放后 `getComputedStyle` | 文本完全相等 | 无 |

设计约束的边界与来源如下。

- 不新增路由，文件页挂在会话页右栏内，页面与路由名由架构在 `frontend.md` 定，来源是 `domains/product-design.md` 第五节「页面与流程」。
- 不改右栏壳宽度、既有三项标签、顶栏与左栏，来源是 `specs/contract/design/F01-会话与消息/INDEX.md` 的 `FP-F01-008` 与 `FP-F01-009`。
- 不新增或修改令牌，所有颜色与间距取自 `frontend/src/styles/tokens.css`；确需新令牌时按 `docs/framework/templates/engineering/token-change.md` 另立记录，不在本文件新增。
- 组件放 `frontend/src/components/`，manifest 由前端 owner 维护，本文件只登记编号、名称、变体与层级，来源是 `domains/product-design.md` 第五节「组件与状态」。
- 请求在激活时发一次，不轮询、不预取；不做虚拟滚动，产品非目标不含分页。数据量导致卡顿时另开变更评估。
- 200% 缩放与文本放大时内容不截断、不重叠、不出现面板内横向滚动，来源是 `domains/product-design.md` 第七节「界面与交互细则」的排版与缩放要求。
- 界面文案按 C-01 至 C-22 固定，前端不改写、不拆分、不拼接句子，来源是 `domains/product-design.md` 第七节的本地化与文案要求。
- 768 至 1179 档覆盖抽屉的遮罩、Esc 关闭与焦点归还按 `domains/product-design.md` 第六节的键盘与焦点要求执行。
- 图标使用登记：第 4 项图标语义为「文件」，尺寸 20px，风格沿用现有线性图标，可访问名称由按钮的「文件」承担；空态与错误块图标为装饰，尺寸 24px，对辅助技术隐藏；本次不新增图标资源，来源是 `domains/product-design.md` 第七节的图标登记要求。
- RTL：不适用，理由是本次只有中文界面且产品没有进入 RTL 市场；重新评估条件是目标语言含阿拉伯语或希伯来语、合作方要求 RTL 界面、用户测试出现方向混淆，任一成立即重评。
- 打印与导出：不适用，理由是产品非目标不含导出与纸质交付；重新评估条件是合同要求纸质交付、监管要求导出、用户需要离线留档，任一成立即重评。
- 数据可视化与主题切换：不适用，理由是文件页是只读列表、不含图表，主题由全局令牌统一提供；重新评估条件是文件页新增统计或用户可切换主题。
- 触控手势：不适用，理由是文件页只使用点击与键盘操作，不注册滑动手势；重新评估条件是新增滑动手势，届时补可见替代入口。

## 二、设计点与页面、交互说明

### 设计点承接表

六条验收标准逐条一行，设计点与页面或组件一一对应。

| 需求点编号 | 设计点 | 页面或组件 | 交互说明 | 依赖 |
|---|---|---|---|---|
| `REQ-F04-001` / `AC-FILE-001-01` | DP-01 入口与条数 | `COMP-F04-001` 文件标签项、`COMP-F04-002` 文件页容器 | 激活第 4 项发一次请求；就绪后 `[data-file-row]` 数量等于 `files.length`；不分组、不重排、不渲染总数 | 右栏壳 `FP-F01-008`、`FP-F01-009` 与聚合接口 |
| `REQ-F04-001` / `AC-FILE-001-02` | DP-02 四字段与格式化 | `COMP-F04-003` 文件行 | 两行式；第一行文件名，第二行类别徽标、大小、类型与创建时间；大小按 1024 进制保留 1 位小数，时间按 `YYYY-MM-DD HH:mm` 输出，类型显示 `mime` 原值 | 接口九字段中消费 `id`、`kind`、`name`、`mime`、`size`、`createdAt` |
| `REQ-F04-001` / `AC-FILE-001-03` | DP-03 空态 | `COMP-F04-005` 文件状态块、`COMP-F04-006` 状态块按钮 | `files.length` 等于 0 且类别为「全部」时进入首次为空，行 0，不渲染总数；主行动「刷新」重发请求 | 接口 `total` 与 `files`；空态判定以 `files.length` 为准 |
| `REQ-F04-001` / `AC-FILE-001-04` | DP-04 错误与重试 | `COMP-F04-005`、`COMP-F04-006`、`COMP-F04-007` 加载骨架 | 500、网络失败与 10 秒超时进入可恢复错误，行 0，筛选禁用；点击「重试」请求计数加 1；重试仍失败时说明换成 C-14 | 错误码到状态的映射与请求计数 |
| `REQ-F04-001` / `AC-FILE-001-05` | DP-05 类别筛选与非法 kind | `COMP-F04-004` 类别筛选 | 选项固定四项，默认「全部」不带参数；界面无法产生非法值；接口 400 时进入错误态并用「重置为全部」恢复，不展示非法选项 | 接口 400 与文案 C-17 |
| `REQ-F04-001` / `AC-FILE-001-06` | DP-06 会话不存在 | `COMP-F04-005`、`COMP-F04-006` | 404 进入 `not-found`，标题「会话不存在」，不渲染空态节点，行 0；提供「返回会话列表」与「复制诊断信息」 | 接口 404 与文案 C-18 |

### 交给架构的输入

- 组件树与编号：`COMP-F04-001` 至 `COMP-F04-007`，层级关系写在「组件与状态」的组件表；`frontend.md` 按此定义组件目录与文件，manifest 由前端增加 3 个组件条目与 3 个变体条目，并给右栏壳增加 `files` 面板变体。
- 选择器契约：本文件「设计约束」几何表的「选择器」列即 `data-*` 契约，前端按列中属性实现，测试按同一列断言。新增的 `data-*` 包括 `data-file-page`、`data-file-body`、`data-file-header`、`data-file-title`、`data-file-filter-label`、`data-file-kind`、`data-file-list`、`data-file-row`、`data-file-name`、`data-file-meta`、`data-file-kind-badge`、`data-file-size`、`data-file-mime`、`data-file-created`、`data-file-loading`、`data-file-skeleton`、`data-skeleton-bar`、`data-file-empty`、`data-file-empty-action`、`data-file-error`、`data-file-block-title`、`data-file-block-text`、`data-file-block-actions`、`data-file-retry`、`data-file-back`、`data-file-copy-diag`、`data-file-copy-status`、`data-rail-drawer`、`data-rail-scrim`。
- 状态契约：`data-state` 取 `loading`、`ready`、`empty`、`empty-filtered`、`error`、`not-found`、`denied` 七值；状态转移按 E-01 至 E-17 实现，未列事件按保持原状态处理。
- 请求语义：激活文件页发 1 次请求；点击重试加 1 次；切换类别中止旧请求并发 1 次新请求；响应按请求序号丢弃过期结果；同一激活周期内不重复发请求；不缓存跨标签结果，离开即中止。10 秒未返回按超时处理，超时后中止请求。
- 错误映射：HTTP 400 对应类别参数不合法，403 对应无权限，404 对应会话不存在，5xx 与网络失败对应可恢复错误，超时对应 C-15；前端不展示服务端原始错误码与堆栈。
- 格式化契约：大小按 1024 进制分档，小于 1024 用 B，小于 1048576 用 KB，其余用 MB，一律保留 1 位小数并四舍五入，0 显示 `0.0 B`；时间按 `YYYY-MM-DD HH:mm` 输出本地时间；`mime` 显示原值；`kind` 映射为产物、上传、工作区，未知值显示原值；字段缺失或非法显示「—」，不隐藏行。
- 可访问性契约：ARIA 角色与属性按「令牌与可访问性」的 ARIA 表实现；键盘按同节键盘结论实现；加载态与复制结果用 `role="status"` 播报，错误用 `role="alert"` 播报。
- 断点契约：1180 及以上常驻，768 至 1179 覆盖抽屉，375 至 767 不渲染；抽屉行为见「页面与流程」与 D-01；`frontend.md` 的断点实现按此三档。
- 接口与后端：本设计不改 `GET /api/sessions/{id}/files` 的聚合口径、九字段结构与错误码，后端无需改动；403 属前端兜底，是否由后端返回 403 由产品确认（D-05）。
- 令牌：本设计只引用 `frontend/src/styles/tokens.css` 现有 39 个令牌，不新增、不改值，前端不新增令牌文件。

## 三、回写长期 spec 方案

### 回写目标章节

- 新建 `specs/contract/design/F04-文件与交付物/FP-F04-001.md`，照 `docs/framework/templates/long-term/FP-design.md` 的章节写本次结论：设计目标、页面与流程、组件与状态（`COMP-F04-001` 至 `COMP-F04-007`、八态摘要、E-01 至 E-17 转移摘要）、令牌与可访问性（39 个令牌与七项结论）、设计约束与界面几何摘要，来源写 `CHG-FILE-158`。
- 更新 `specs/contract/design/F04-文件与交付物/INDEX.md`：首部版本由 `v1.0` 改为 `v1.1`，最近变更号改为 `CHG-FILE-158`，更新时间改为回写当天；功能点清单的 `FP-F04-001` 行由 N/A 改为指向新建的 `FP-F04-001.md`，其余五个功能点保持 N/A；变更历史追加本次一行。
- 更新 `specs/contract/design/INDEX.md`：首部版本由 `v1.0` 改为 `v1.1`，最近变更号改为 `CHG-FILE-158`，更新时间改为回写当天；分类清单 F04 行由「6 个功能点，全部 N/A（无现有设计材料）」改为「6 个功能点，1 个有设计材料（`FP-F04-001`）」；变更历史追加本次一行。
- 更新 `specs/contract/design/F01-会话与消息/INDEX.md`：`FP-F01-009` 的概要由「概览、任务、交付物三标签」改为含「文件」的四标签；`FP-F01-008` 的概要补右栏展开阈值 1180 与 768 至 1179 覆盖抽屉的当前结论；首部版本、最近变更号、更新时间与变更历史同步。
- 需要新增或合并的条目：新增 `FP-F04-001` 一份；`COMP-F04-001` 至 `COMP-F04-007` 第一次进入长期设计树，阶段三沿用本文编号登记；不新增分类，F04 功能点数保持 6 个。

### 待验证的设计决策

- `D-01` 375 至 767 档文件页无入口，200% 缩放后落入该档时同样不可达。影响是窄视口主路径不可完成；若产品要求补入口，需要另开变更修改右栏窄屏策略。确认人：产品 owner、用户。验证结果落地：`specs/changes/CHG-FILE-158/design.md` 的「页面与流程」节，确认后同结论写入 `specs/contract/design/F04-文件与交付物/FP-F04-001.md`。
- `D-02` 第 4 个标签项 32×32，未达 44×44 触控档，满足 WCAG 2.5.8 的 24×24。影响是触屏上目标偏小；沿既有图标条尺寸避免四项观感分裂。确认人：用户。验证结果落地：`specs/changes/CHG-FILE-158/design.md` 的「设计约束」节与「令牌与可访问性」的目标尺寸例外段，确认后写入 `specs/contract/design/F04-文件与交付物/FP-F04-001.md`。
- `D-03` 类别筛选 96×32，未达 44×44 触控档，满足 24×24。影响与 D-02 相同。确认人：用户。验证结果落地：`specs/changes/CHG-FILE-158/design.md` 的「设计约束」节与「令牌与可访问性」的目标尺寸例外段。
- `D-04` 加载超时阈值取 10 秒，超过转超时错误并中止请求。影响是慢网下等待与重试时机的体验。确认人：产品 owner、用户。验证结果落地：`specs/changes/CHG-FILE-158/design.md` 的「空态、加载、错误与权限」节与「页面与流程」节。
- `D-05` 403 无权限属前端兜底，接口契约没有定义 403；联系渠道设计为「复制诊断信息」按钮加文案指引，具体渠道需要产品确认。确认人：产品 owner、用户。验证结果落地：`specs/changes/CHG-FILE-158/design.md` 的「空态、加载、错误与权限」节。
- `D-06` 右栏展开阈值取 1180，768 至 1179 折叠为图标条与覆盖抽屉。F01 曾把 760 至 1024 折叠列为待裁，本设计按 375、768、1180、1600 四档统一。确认人：用户、前端 owner。验证结果落地：`specs/changes/CHG-FILE-158/design.md` 的「页面与流程」节，回写时同步改 `specs/contract/design/F01-会话与消息/INDEX.md` 的「FP-F01-009 会话内任务与编排」与「FP-F01-008 右栏会话投影」两节。
- `D-07` 页面任何状态都不显示文件总数，行数是唯一计数口径。产品只规定空态不显示总数，本设计把口径统一为全程不显示。确认人：产品 owner。验证结果落地：`specs/changes/CHG-FILE-158/design.md` 的「空态、加载、错误与权限」节。
- `D-08` 文件名不截断、按任意字符折行，与既有列表的单行省略不同。影响是长文件名会让行高变大，收益是 200% 缩放时不截断。确认人：用户。验证结果落地：`specs/changes/CHG-FILE-158/design.md` 的「设计约束」节与「令牌与可访问性」的 200% 缩放段。

### 回写验收

- `FP-F04-001.md` 按 `FP-design.md` 模板章节齐全，组件编号 `COMP-F04-001` 至 `COMP-F04-007` 与本文件一致，七种 `data-state` 与 E-01 至 E-17 的摘要与本文件一致，六条 AC 的设计点映射逐条保留。
- 令牌镜像 39 个令牌的名称与取值与 `frontend/src/styles/tokens.css` 同名同值；长期树不出现本文件之外的令牌，也不出现令牌新增、改值与废弃。
- F04 分类 INDEX 与设计角色 INDEX 的版本、最近变更号 `CHG-FILE-158`、更新时间三项一致；F04 功能点数仍为 6，`FP-F04-001` 不再是 N/A。
- F01 分类 INDEX 的标签数与本文四标签一致，`FP-F01-008` 的折叠阈值与本文 1180 一致，`FP-F01-009` 的标签集合含「文件」。
- 验证证据位置：`specs/contract/design/F04-文件与交付物/INDEX.md`、`specs/contract/design/F04-文件与交付物/FP-F04-001.md`、`specs/contract/design/INDEX.md`、`specs/contract/design/F01-会话与消息/INDEX.md`。

## 自证

本节按角色完成标准追加，不属于模板三部分。自证只产出一份日志，路径为 `.tmp/CHG-FILE-158/design-selfcheck.log`，编码 UTF-8 无 BOM；自证脚本与草稿只放在 `.tmp/CHG-FILE-158/`，不使用 `.out/`。

- 结构核对与对比度计算命令：`powershell -NoProfile -ExecutionPolicy Bypass -File .tmp/CHG-FILE-158/design-selfcheck.ps1`。实际输出摘要：逐项核对 102 项，通过 102 项、不通过 0 项，退出码 0；完整逐项输出写入 `.tmp/CHG-FILE-158/design-selfcheck.log`。
- 对比度计算：同一命令的计算段按 WCAG 相对亮度公式从 `frontend/src/styles/tokens.css` 取值复算 18 组前景与背景，16 组达标、2 组按例外登记，正文最低 5.33:1，非文本最低 4.52:1，计算值与表内数值逐组一致。
- SHA256 实测：`Get-FileHash -Algorithm SHA256 -LiteralPath specs/changes/CHG-FILE-158/product.md` 输出 `227D917224FC1113FF5F39DAA9E2AAA191738724FB1C617DF5DA8102845FE19A`，与首部「输入文件」登记值一致。
- 结构核对覆盖：首部五字段、模板三部分与全部子节、承接表 6 行、组件 7 个、组件八态矩阵 56 行、状态转移 17 行、几何规则 97 行、令牌镜像 39 个、对比度 18 组、可访问性七项与 WCAG 编号、固定文案 22 条、待验证决策 8 条各带确认人与验证结果落地、禁用词检查。
- 未验证项：四档截图与视觉基线、焦点序列、无障碍树快照、200% 缩放实测、目标尺寸实测、403 联系渠道与目标尺寸例外的用户确认，均标「待验证」，由阶段二前端与用户确认后补；本阶段产出的是计算值与结构核对。
- 编码与落点：日志按 UTF-8 无 BOM 写入，路径 `.tmp/CHG-FILE-158/design-selfcheck.log`；本文件为变更目录内唯一设计交付物，未写 `token-change.md`（四项令牌变更均不成立）。
