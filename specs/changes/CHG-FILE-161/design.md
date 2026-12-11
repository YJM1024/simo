# 变更设计 spec · CHG-FILE-161

| 字段 | 取值 |
|---|---|
| 变更号 | `CHG-FILE-161` |
| 文件类型 | `design` |
| owner 角色 | 设计 |
| 输入文件 | `specs/changes/CHG-FILE-161/product.md`（SHA256 `F78F5E72217C0ACC2C031173FC451C376868A0DB22A09B62D335D36064D019DE`）、设计角色树入口 `specs/contract/design/INDEX.md`、`specs/contract/design/F04-文件与交付物/INDEX.md`、`docs/framework/templates/change/design.md`、`docs/framework/domains/product-design.md` |
| 更新时间 | `2026-12-11` |

## 一、总体方案

### 设计依据
- 产品 spec `specs/changes/CHG-FILE-161/product.md` 第 17 至 24 行的六条用户可见行为与 §二 的六条验收标准 AC-FILE-001-01 至 06 是本次设计的全部输入，设计不补需求，也不改产品定的验收标准。
- 范围与非目标取自产品 spec §一：文件上传、预览与下载、工作台交付物列表、工作区目录隔离与文件生成不在本次范围，设计不引入这些功能的入口与占位。
- 长期设计结论沿用 `specs/contract/design/F01-会话与消息/INDEX.md` 的 FP-F01-008 与 FP-F01-009：右栏由 40 宽图标条与 280 内容区组成，多个标签共用同一壳，760 至 1024 折叠为图标条，375 档右栏不渲染；本次把「文件」作为第四个标签，几何与断点沿用，不另立一套。
- 设计角色树 `specs/contract/design/INDEX.md` v1.0 与 `specs/contract/design/F04-文件与交付物/INDEX.md` v1.0 把 FP-F04-001「会话文件聚合与列表」登记为 `N/A：无现有设计材料`，本次是该功能点的首份设计材料，阶段三按本文件回写。
- 待确认项：无。产品 spec §一「待确认」为「无」，设计没有新增开放问题；§三 的待验证决策是待实现与评审确认的结论，不是上游缺口。

### 设计目标与原则
- 目标：用户点击右栏「文件」标签后一次看到该会话的全部文件，行数等于接口返回的 `files.length`，首屏不截断、不合并、不重排，对应 AC-FILE-001-01。
- 目标：每行在 280px 面板内表达文件名、大小、类型与时间四类信息，大小按 B、KB、MB 展示并保留一位小数，对应 AC-FILE-001-02。
- 目标：空态、加载、接口失败与会话不存在四种结果各有独立可见面，用户不用从行数推断结果，对应 AC-FILE-001-03、AC-FILE-001-04 与 AC-FILE-001-06。
- 目标：kind 只允许三类取值，界面下拉不提供第四类，接口拒绝时提示可读，对应 AC-FILE-001-05。
- 原则：所有数字来自接口，前端不补行、不截断、不把两类文件合成一行，接口返回几行就渲染几行。
- 原则：可恢复错误给「重试」，不可恢复错误给「返回会话列表」，两类不共用同一屏，也不把错误码原文当主文案。
- 原则：文件行不点开，不引入预览、下载与上传的假入口，页面没有点击后无反应的行。
- 原则：视觉差异只用现有令牌表达，不新增色值、字号与尺寸令牌；需要新视觉时先登记变体，不在页面里写定制样式。

### 页面与流程
1. 页面：会话页右栏内容区的「文件」标签页，不新增路由与页面文件；1180 与 1600 档为右栏内联面板，768 档为同内容的覆盖抽屉。
2. 入口：右栏标签条在现有三个标签之后追加「文件」，选中后内容区渲染文件面板；会话不存在时入口仍可点，进入后显示 404 错误态，避免入口消失导致用户无路可走。
3. 主流程：用户点「文件」后立即发起一次请求，列表区先显示 3 条骨架，成功后按接口顺序渲染文件行，行数等于 `files.length`，总数文本「共 N 个文件」与渲染行数同源。
4. 退出：切到其它标签、收起右栏或按 Esc（768 档）离开文件页；离开时取消进行中的请求，不弹提示；再次进入重新发起请求。
5. 分支：结果为空显示空态；接口 500 或网络失败显示可恢复错误；404、400 与 403 显示不可恢复错误；切换类型筛选时带所选 kind 重新请求，加载期间保留筛选控件与列表区骨架。
6. 中断：加载中切走、关闭面板或切换会话时中止请求，返回结果被丢弃；加载期间重试、刷新与筛选控件禁用，同一时刻只允许一条在途请求。

### 组件与状态
组件选型按复用、扩展、新建的顺序判断，结果见下表；新建组件只允许放在组件库的原子层，不在页面里写定制结构。

| 组件名 | 编号 | 选型 | 变体 | 说明 |
|---|---|---|---|---|
| `Tabs` | `COMP-tabs` | 复用 | `sm` | 在现有标签条追加第四个标签项，组件的 props 与状态不变 |
| `RightPanel` | `COMP-right-panel` | 扩展 | `file` | 在现有右栏壳内新增文件内容变体，宽度与断点沿用 320 与 280 |
| `List` | `COMP-list` | 扩展 | `file` | 新增文件列表变体，行距与分隔线沿用既有 1px 线 |
| `FileRow` | `COMP-file-row` | 新建 | `default` | 新建原子组件；交付物条目 `DeliverableItem` 是卡片式对象，字段与业务语义都不同，扩展会把两个业务对象混在一个组件里，所以新建 |
| `EmptyState` | `COMP-empty-state` | 扩展 | `file` | 新增文件空态文案、图标与刷新按钮槽位 |
| `ErrorState` | `COMP-error-state` | 扩展 | `file` | 新增文件错误变体，承载标题、原因与主次按钮三个槽位 |
| `LoadingState` | `COMP-loading-state` | 复用 | `default` | 作为骨架的状态播报容器，不改 API |
| `Skeleton` | `COMP-skeleton` | 复用 | `line` | 骨架行，行高与文件行一致 |
| `Button` | `COMP-button` | 复用 | `secondary` | 重试、刷新与返回三个按钮 |
| `Input` | `COMP-input` | 扩展 | `filter` | 新增筛选变体，高 32、1px `--muted` 边界、聚焦 2px `--accent` 轮廓 |
| `Badge` | `COMP-badge` | 复用 | `default` | 行内类型徽标，底 `--surface-2`、文字 `--ink-2` |

新增组件与新增变体按四项登记：组件名、编号、变体与截图路径。截图路径是前端实现后的目标落点，未产出前按 missing 计，不计入本次设计完成。

- `RightPanel`，编号 `COMP-right-panel`，变体 `file`，截图 `frontend/review/file-page-panel-1600.png`。
- `List`，编号 `COMP-list`，变体 `file`，截图 `frontend/review/file-page-list-1180.png`。
- `FileRow`，编号 `COMP-file-row`，变体 `default`，截图 `frontend/review/file-page-row-1600.png`。
- `EmptyState`，编号 `COMP-empty-state`，变体 `file`，截图 `frontend/review/file-page-empty-1180.png`。
- `ErrorState`，编号 `COMP-error-state`，变体 `file`，截图 `frontend/review/file-page-error-1180.png`。
- `Input`，编号 `COMP-input`，变体 `filter`，截图 `frontend/review/file-page-filter-1600.png`。

组件状态矩阵覆盖默认、悬停、聚焦、按下、禁用、加载、空、错误八态；无状态展示组件（`Skeleton`、`EmptyState`、`ErrorState`、`Badge`）不建独立矩阵，它们没有内部状态与交互事件，八态由承载它们的文件面板、行组件与按钮行覆盖。

| 组件 | 状态 | 触发条件 | 可见结果 | 断言 |
|---|---|---|---|---|
| Tabs 标签项 | 默认 | 面板挂载，标签处于未选中或选中 | 未选中：文字 `--muted` 12px、无底色、底边 2px 透明；选中：文字 `--ink` 13px 字重 600、底边 2px `--accent` | 选中标签底边色为 rgb(61,61,224)，未选中为透明 |
| Tabs 标签项 | 悬停 | 指针进入标签可点区 | 底色 `--surface-2`，文字 `--ink-2` | 悬停期间背景为 rgb(244,243,239) |
| Tabs 标签项 | 聚焦 | 键盘 Tab 到达 | 轮廓 2px `--accent`、偏移 2px，叠加 `--focus` 阴影 | outlineWidth=2px，outlineOffset=2px |
| Tabs 标签项 | 按下 | pointerdown 或按住 Space | 底色 `--surface-3`，文字 `--ink` | 按下期间背景为 rgb(239,237,232) |
| Tabs 标签项 | 禁用 | 不适用（标签不设禁用态，会话不存在时仍可进入并看到错误态） | 无 | 不适用 |
| Tabs 标签项 | 加载 | 不适用（加载在文件面板内，标签不显示进度） | 无 | 不适用 |
| Tabs 标签项 | 空 | 不适用（标签名称固定为「文件」） | 无 | 不适用 |
| Tabs 标签项 | 错误 | 不适用（错误在文件面板内） | 无 | 不适用 |
| FileRow 文件行 | 默认 | 面板就绪且该行有数据 | 两行结构：文件名 13/20 `--ink` 单行省略；第二行类型徽标（`data-kind-badge`，`--surface-2` 底、`--ink-2` 字 11px）与大小、时间 11/16 `--muted`；内边距上下 8、左右 12，底边 1px `--line-soft`，最小高 56 | 行高 56±0.5，文件名字号 13px |
| FileRow 文件行 | 悬停 | 不适用（行不可点，不设悬停反馈） | 无 | 不适用 |
| FileRow 文件行 | 聚焦 | 不适用（行不可聚焦，焦点只落在标签、筛选与按钮） | 无 | 不适用 |
| FileRow 文件行 | 按下 | 不适用（行没有按下行为） | 无 | 不适用 |
| FileRow 文件行 | 禁用 | 不适用（行不提供操作，禁用概念不成立） | 无 | 不适用 |
| FileRow 文件行 | 加载 | 请求未结束，列表区渲染骨架 | 3 条骨架行，高 56，底色 `--surface-2`，无文字 | 骨架行数 3，高度 56±0.5 |
| FileRow 文件行 | 空 | 不适用（空态由面板渲染，行组件不出现） | 无 | 不适用 |
| FileRow 文件行 | 错误 | 不适用（错误由面板渲染，行组件不出现） | 无 | 不适用 |
| RightPanel 文件面板 | 默认 | 请求成功且行数大于 0 | 底 `--surface`，左边线 1px `--line`，宽 280；顶部为标题「文件」、总数文本与类型筛选，列表在下方滚动 | 面板宽 280±0.5，行数等于 `files.length` |
| RightPanel 文件面板 | 悬停 | 不适用（容器不响应悬停） | 无 | 不适用 |
| RightPanel 文件面板 | 聚焦 | 不适用（容器不可聚焦，焦点在内部控件） | 无 | 不适用 |
| RightPanel 文件面板 | 按下 | 不适用（容器无按下行为） | 无 | 不适用 |
| RightPanel 文件面板 | 禁用 | 不适用（面板不整体禁用，不可用一律用错误态表达） | 无 | 不适用 |
| RightPanel 文件面板 | 加载 | 请求已发出且未结束 | 3 条骨架占住列表区，`role="status"` 播报「正在加载文件」，`aria-busy="true"`，行数 0 | aria-busy=true，行数 0 |
| RightPanel 文件面板 | 空 | 请求成功且文件总数为 0 | 空态节点：24px 装饰图标、主文案「这个会话还没有文件」、辅助文案「产物、上传与工作区文件会出现在这里」、主按钮「刷新」；总数文本不渲染 | 空态节点 1 个，总数节点 0 个，行数 0 |
| RightPanel 文件面板 | 错误 | 请求失败 | 可恢复分支：`role="alert"`、标题「文件加载失败」、原因与改法、主按钮「重试」；不可恢复分支：接口文案与「返回会话列表」，不渲染空态；403 分支：正文「没有查看该会话文件的权限」、主按钮「申请查看权限」、次要按钮「返回会话列表」，不渲染空态；行数 0 | alert 节点 1 个，行数 0，按分支出现重试、申请或返回 |
| Input 类型筛选 | 默认 | 面板挂载 | 高 32、1px `--muted` 边界、圆角 6、文字 12px `--ink-2`；常显标签「类型」，取值为「全部」 | 高度 32±0.5，取值「全部」 |
| Input 类型筛选 | 悬停 | 指针进入筛选可点区 | 边界色改 `--ink-2` | 悬停期间边界为 rgb(58,60,67) |
| Input 类型筛选 | 聚焦 | 键盘或点击进入 | 轮廓 2px `--accent`、偏移 2px | outlineWidth=2px，outlineOffset=2px |
| Input 类型筛选 | 按下 | 指针按住或按住 Space | 底色 `--surface-2` | 按下期间背景为 rgb(244,243,239) |
| Input 类型筛选 | 禁用 | 请求进行中 | 文字 `--faint`，底色 `--surface-2`，原生 disabled 生效 | disabled=true，文字色 rgb(154,156,164) |
| Input 类型筛选 | 加载 | 不适用（筛选不承担加载表达，加载在列表区） | 无 | 不适用 |
| Input 类型筛选 | 空 | 不适用（空态下筛选仍显示且可选） | 无 | 不适用 |
| Input 类型筛选 | 错误 | 不适用（参数错误由面板错误态承载，筛选不标红） | 无 | 不适用 |
| Button 重试与刷新按钮 | 默认 | 面板处于可恢复错误或空态 | 高 44、最小宽 88、底 `--surface`、边界 1px `--line`、圆角 8、文字 13px `--ink` | 高度 44±0.5，最小宽 88 |
| Button 重试与刷新按钮 | 悬停 | 指针进入按钮 | 底色 `--surface-2` | 悬停期间背景为 rgb(244,243,239) |
| Button 重试与刷新按钮 | 聚焦 | 键盘 Tab 到达 | 轮廓 2px `--accent`、偏移 2px | outlineWidth=2px |
| Button 重试与刷新按钮 | 按下 | 指针按住或按住 Space | 底色 `--surface-3` | 按下期间背景为 rgb(239,237,232) |
| Button 重试与刷新按钮 | 禁用 | 请求进行中 | 文字 `--faint`、底色 `--surface-2`，原生 disabled 生效 | disabled=true |
| Button 重试与刷新按钮 | 加载 | 重试请求已发出且未结束 | 文字改「加载中…」，宽度保持 88 以上，不出现 spinner | 文案为「加载中…」，宽度不低于 88 |
| Button 重试与刷新按钮 | 空 | 不适用（按钮不表达空态） | 无 | 不适用 |
| Button 重试与刷新按钮 | 错误 | 不适用（错误由面板表达，错误态下按钮本身仍为默认态） | 无 | 不适用 |
| List 文件列表 | 默认 | 请求成功且行数大于 0 | 作为列表容器按接口顺序挂载 `[data-file-row]`，容器自身无底色与内边距，分隔线由行组件提供 | 容器内 `[data-file-row]` 数等于 `files.length` |
| List 文件列表 | 悬停 | 不适用（布局容器不响应悬停） | 无 | 不适用 |
| List 文件列表 | 聚焦 | 不适用（容器不可聚焦，焦点在标签、筛选与按钮上） | 无 | 不适用 |
| List 文件列表 | 按下 | 不适用（容器没有按下行为） | 无 | 不适用 |
| List 文件列表 | 禁用 | 不适用（列表不整体禁用，不可用一律用错误态表达） | 无 | 不适用 |
| List 文件列表 | 加载 | 请求已发出且未结束 | 渲染 3 条 `[data-file-skeleton]`，文件行 0，`aria-busy="true"` 由面板持有 | 骨架行 3 条，文件行 0 |
| List 文件列表 | 空 | 请求成功且文件总数为 0 | 挂载 `EmptyState` 的 `file` 变体，文件行 0，总数文本不渲染 | 空态节点 1 个，文件行 0 |
| List 文件列表 | 错误 | 请求失败 | 挂载 `ErrorState` 的 `file` 变体，文件行 0 | 错误节点 1 个，文件行 0 |
| LoadingState 加载状态 | 默认 | 请求结束（就绪、空或错误）且未挂载 | 不渲染节点，状态播报由目标态节点承担 | 节点数 0 |
| LoadingState 加载状态 | 悬停 | 不适用（状态播报容器不接收指针） | 无 | 不适用 |
| LoadingState 加载状态 | 聚焦 | 不适用（容器不可聚焦，不进入 Tab 序列） | 无 | 不适用 |
| LoadingState 加载状态 | 按下 | 不适用（容器没有按下行为） | 无 | 不适用 |
| LoadingState 加载状态 | 禁用 | 不适用（加载播报不设禁用态） | 无 | 不适用 |
| LoadingState 加载状态 | 加载 | 请求已发出且未结束 | 挂载 `role="status"` 容器，播报「正在加载文件」，内含 3 条骨架；面板 `aria-busy="true"` | `role="status"` 节点 1 个，骨架 3 条 |
| LoadingState 加载状态 | 空 | 不适用（空态由 `EmptyState` 承担，LoadingState 不渲染） | 无 | 不适用 |
| LoadingState 加载状态 | 错误 | 不适用（错误由 `ErrorState` 承担，LoadingState 不渲染） | 无 | 不适用 |

状态转移逐行写事件、前置状态、目标状态与副作用；未定义转移的事件保持原状态。

| 事件 | 前置状态 | 目标状态 | 副作用 |
|---|---|---|---|
| 点击「文件」标签 | 未加载 | 加载 | 发起一次请求，登记取消句柄，请求计数加 1 |
| 响应成功且总数大于 0 | 加载 | 就绪 | 渲染全部文件行，总数文本写「共 N 个文件」，行数与渲染数同源 |
| 响应成功且总数为 0 | 加载 | 空 | 隐藏总数文本，渲染空态与刷新按钮 |
| 响应 500 或网络失败 | 加载 | 错误（可恢复） | 行数置 0，显示「文件加载失败」与「重试」 |
| 响应 404 | 加载 | 错误（不可恢复） | 显示「会话不存在」与「返回会话列表」，不渲染空态 |
| 响应 400 | 加载 | 错误（不可恢复） | 显示接口错误文案与「返回会话列表」，不显示重试 |
| 响应 403 | 加载 | 错误（不可恢复） | 显示「没有查看该会话文件的权限」、主按钮「申请查看权限」与次要按钮「返回会话列表」，不渲染空态与重试 |
| 点击「重试」 | 错误（可恢复） | 加载 | 清空旧错误文案，请求计数加 1 |
| 切换类型筛选 | 就绪或空或错误 | 加载 | 带所选 kind 重新请求，列表区先置骨架 |
| 加载中再次点击重试或切换筛选 | 加载 | 保持原状态 | 控件禁用，不发新请求 |
| 切到其它标签或收起右栏 | 加载或就绪或空或错误 | 未加载 | 取消在途请求，不弹提示 |
| 按 Esc（768 档覆盖抽屉） | 任意 | 未加载 | 关闭抽屉，焦点回到图标条的「文件」图标 |
| 加载中点击「返回会话列表」 | 加载 | 保持原状态 | 返回按钮禁用，不导航 |
| 响应到达时组件已卸载 | 加载 | 未加载 | 丢弃响应，不写状态，不提示 |

行内文本与格式化规则（编号 1 至 4）：

1. 类型徽标按文件类别映射：`artifact` 显示「产物」，`upload` 显示「上传」，`workspace` 显示「工作区」；接口返回其它值时按原值显示，不隐藏该行。
2. 大小按字节数分档：小于 1024 用 B，1024 至 1048575 用 KB，1048576 及以上用 MB；三档都保留一位小数，0 字节显示 `0.0 B`，不使用 GB。
3. 时间用本地时区 `YYYY-MM-DD HH:mm`，同时写入 `datetime` 属性的 ISO 值；280px 内该格式不截断，不做相对时间。
4. 总数文本写当前渲染行数，不直接用接口 total；两者不一致时以渲染行数为准，保证可见数字与行数一致。

### 空态、加载、错误与权限
- 空态：触发条件为接口返回成功且文件总数为 0；展示为 `EmptyState` 的 `file` 变体，24px 装饰图标（`data-file-empty-icon`，`aria-hidden="true"`）、主文案「这个会话还没有文件」、辅助文案「产物、上传与工作区文件会出现在这里」与主按钮「刷新」，总数文本不渲染，文件行数为 0。
- 加载：触发条件为进入文件标签、点过「重试」或切换筛选后请求未结束；展示为列表区 3 条骨架，每条高度与文件行一致，`role="status"` 播报「正在加载文件」，面板 `aria-busy="true"`，筛选保持可见并禁用，重试按钮不渲染。
- 错误：触发条件为接口返回 500 或网络中断时进入可恢复错误，展示 `role="alert"` 的错误节点、标题「文件加载失败」、正文写原因与改法（500 写「服务返回 500，请重试」，网络中断写「网络连接中断，请检查网络后重试」）与主按钮「重试」，文件行数为 0；触发条件为 404 或 400 时进入不可恢复错误，展示接口错误文案、下一步说明与「返回会话列表」入口，不渲染空态与重试，其中 400 的错误文案为「kind 只支持 artifact|upload|workspace」；403 的展示由下一条权限行单独定义。
- 权限：本次不单设权限页，触发条件为后端返回 403；展示上按不可恢复错误处理，正文「没有查看该会话文件的权限」，主按钮「申请查看权限」，次要按钮「返回会话列表」，不显示空态与文件行；接口没有 403 契约、产品六条验收标准也没有权限项，所以权限场景本身按不适用登记，但保留申请与返回两个入口，用户不因无权限而无路可走。

### 令牌与可访问性
令牌来源与变更：本页与断点约束用到的 36 个令牌全部取自 `frontend/src/styles/tokens.css`，本次不新增、不改值、不改作用域、不废弃，因此不写 `token-change.md`；页面不出现字面色值，前端实现也不得绕过令牌。
- 令牌变更判定：`N/A：本次不涉及令牌新增、改值、改作用域与废弃`；`批准人：设计 owner（2026-12-11 复核）`。本次只做既有令牌的引用与镜像登记，不触发前端应用与回滚。
断点与字号变化值：文件名字号 13px、辅助文本字号 11px、总数字号 11px、筛选文字字号 12px 在 768、1180、1600 三档取同值，变化值为 0；375 档文件页不渲染，四类字号都不参与该档；标签行总高 51px 在四档不变。

令牌镜像按 DTCG 的 `$type` 与 `$value` 登记，与 `frontend/src/styles/tokens.css` 同名同值。

| 令牌名 | $type | $value | tokens.css 对照 | 用途 |
|---|---|---|---|---|
| `--paper` | color | #FAF9F6 | 同名同值 | 面板纸底与右栏底色 |
| `--surface` | color | #FFFFFF | 同名同值 | 文件行与面板内容底 |
| `--surface-2` | color | #F4F3EF | 同名同值 | 悬停底、徽标底与骨架底 |
| `--surface-3` | color | #EFEDE8 | 同名同值 | 按下态底色 |
| `--line` | color | #E6E4DE | 同名同值 | 面板左边线与按钮边界 |
| `--line-soft` | color | #EFEDE8 | 同名同值 | 文件行之间的分割线 |
| `--ink` | color | #16171B | 同名同值 | 标题与文件名 |
| `--ink-2` | color | #3A3C43 | 同名同值 | 悬停态文字与徽标文字 |
| `--muted` | color | #686B73 | 同名同值 | 辅助文本与筛选边界 |
| `--faint` | color | #9A9CA4 | 同名同值 | 禁用态文字与空态装饰图标 |
| `--accent` | color | #3D3DE0 | 同名同值 | 焦点轮廓与选中指示 |
| `--danger` | color | #C43D49 | 同名同值 | 错误标题与正文 |
| `--danger-soft` | color | #FBEEEF | 同名同值 | 错误节点底色 |
| `--rail-task-panel` | dimension | 280px | 同名同值 | 右侧文件面板宽度 |
| `--rail-strip` | dimension | 40px | 同名同值 | 折叠态图标条宽度 |
| `--rail` | dimension | 320px | 同名同值 | 右栏整栏宽度，等于 40 图标条加 280 面板 |
| `--chat-tabs-h` | dimension | calc(var(--sp-8) + var(--size-30) + var(--sp-12) + 1px) | 同名同值 | 标签行总高与标签可点区高度 |
| `--sp-4` | dimension | 4px | 同名同值 | 徽标与文字之间的最小间距 |
| `--sp-8` | dimension | 8px | 同名同值 | 行内上下内边距与控件间距 |
| `--sp-12` | dimension | 12px | 同名同值 | 行内左右内边距 |
| `--sp-16` | dimension | 16px | 同名同值 | 错误节点上下内边距 |
| `--sp-24` | dimension | 24px | 同名同值 | 空态节点上下内边距 |
| `--size-16` | dimension | 16px | 同名同值 | 图标条图标尺寸 |
| `--size-20` | dimension | 20px | 同名同值 | 标签内图标尺寸 |
| `--size-24` | dimension | 24px | 同名同值 | 空态装饰图标尺寸 |
| `--size-30` | dimension | 30px | 同名同值 | 标签视觉 chip 高度 |
| `--size-32` | dimension | 32px | 同名同值 | 类型筛选高度 |
| `--size-40` | dimension | 40px | 同名同值 | 图标条宽度与关闭按钮可点区 |
| `--font-11` | dimension | 11px | 同名同值 | 辅助文本与总数文本字号 |
| `--font-12` | dimension | 12px | 同名同值 | 筛选文字与未选中标签字号 |
| `--font-13` | dimension | 13px | 同名同值 | 文件名、按钮文字与选中标签字号 |
| `--r-6` | dimension | 6px | 同名同值 | 类型筛选圆角 |
| `--r-8` | dimension | 8px | 同名同值 | 按钮圆角 |
| `--radius-panel` | dimension | 12px | 同名同值 | 右栏面板圆角 |
| `--shadow-float` | shadow | 0 1px 2px rgba(22, 23, 27, 0.04) | 同名同值 | 覆盖抽屉边缘的浅阴影 |
| `--focus` | shadow | 0 0 0 3px rgba(61, 61, 224, 0.14) | 同名同值 | 聚焦时叠加的焦点阴影 |

对比度按 WCAG 相对亮度公式计算，脚本从 `tokens.css` 取值重算，结果如下；禁用态文本不参与正文阈值，单独登记。

| 前景 | 背景 | 用途 | 实测比值 | 阈值 | WCAG 条目 | 结论 |
|---|---|---|---|---|---|---|
| `--ink` | `--surface` | 文件名与标题 | 17.91:1 | 4.5:1 | 1.4.3 | 满足 |
| `--ink-2` | `--surface` | 悬停态标签文字 | 11.01:1 | 4.5:1 | 1.4.3 | 满足 |
| `--muted` | `--surface` | 大小、时间与总数等辅助文本 | 5.33:1 | 4.5:1 | 1.4.3 | 满足 |
| `--muted` | `--surface-2` | 悬停底上的辅助文本 | 4.80:1 | 4.5:1 | 1.4.3 | 满足 |
| `--accent` | `--surface` | 焦点轮廓与选中指示 | 7.14:1 | 3:1 | 1.4.11 | 满足 |
| `--accent` | `--paper` | 纸底面板上的焦点轮廓 | 6.78:1 | 3:1 | 1.4.11 | 满足 |
| `--danger` | `--surface` | 错误标题与正文 | 5.11:1 | 4.5:1 | 1.4.3 | 满足 |
| `--danger` | `--danger-soft` | 错误节点底色上的错误文本 | 4.52:1 | 4.5:1 | 1.4.3 | 满足 |
| `--ink-2` | `--surface-2` | 类型徽标文字 | 9.92:1 | 4.5:1 | 1.4.3 | 满足 |
| `--line` | `--surface` | 行分割线与面板边线 | 1.27:1 | 不适用 | 1.4.11 | 例外：装饰性分割线不承担识别信息 |
| `--faint` | `--surface` | 空态装饰图标 | 2.74:1 | 不适用 | 1.4.11 | 例外：装饰图形由 aria-hidden 隐藏 |

可访问性七项逐项给结论与证据落点，未产出的证据标待验证。

| 项 | 结论 | 数值与 WCAG 条目 | 证据落点 |
|---|---|---|---|
| 键盘操作 | 待验证（焦点顺序与按键已定） | 主路径只用 Tab、Shift+Tab、Enter、Space、Esc；标签支持左右方向键作为增强；WCAG 2.1.1、2.1.2、2.4.3 | 待实现后由测试在 `test.md` 对应用例输出焦点序列，本阶段标待验证 |
| 焦点可见 | 设计值已核，渲染待验证 | 轮廓 2px、偏移 2px、轮廓色与相邻底色对比 7.14:1（要求不低于 3:1）、焦点可见面积目标不低于 90%；WCAG 2.4.7、2.4.11 | 对比度计算见本文件「对比度实测」表第 5 行与自证日志；可见面积待实现后截图测量 |
| 可访问名称 | 待验证（名称已逐个指定） | 标签「文件」、面板「会话文件」、筛选「类型」、重试「重试」、刷新「刷新」、关闭「关闭文件面板」、返回「返回会话列表」，名称均非空；WCAG 4.1.2 | 待实现后取无障碍树快照，本阶段标待验证 |
| 对比度 | 设计值已核 | 正文 17.91:1、辅助文本 5.33:1、强调 7.14:1、错误文本 4.52:1，均不低于 4.5:1；WCAG 1.4.3、1.4.11 | 本文件「对比度实测」表与自证日志中的对比度重算输出 |
| 错误识别 | 待验证（文案与关联已定） | 错误提示写原因与改法，节点用 `role="alert"`，字段级错误用 `aria-describedby` 关联，不只靠颜色；WCAG 3.3.1、3.3.3 | 待实现后按错误路径逐条取证，本阶段标待验证 |
| 减少动效 | 设计已定，待验证 | 本次新增可见面不声明过渡，状态切换在 1 帧内完成，减少动效偏好下非必要动画 0s；WCAG 2.3.3 | 待实现后读计算样式取证，本阶段标待验证 |
| 目标尺寸 | 设计值已定，真机待验证 | 标签可点区高 51、筛选 32×96、重试 44×88、关闭 44×44，可点元素不低于 24×24，主操作不低于 44×44；WCAG 2.5.8 | 待实现后量元素边界框，本阶段标待验证 |

几何与视觉规则按七项登记：选择器、属性、数值、单位、断点、采样点与容差；选择器只用角色或 `data-*` 属性，不用类名、ID 与结构位置。

| 选择器 | 属性 | 数值 | 单位 | 断点 | 采样点 | 容差 |
|---|---|---|---|---|---|---|
| `[data-file-panel]` | width | 280 | px | 1180 | 右栏面板边界框宽度 | ±0.5 |
| `[data-file-panel]` | width | 280 | px | 1600 | 右栏面板边界框宽度 | ±0.5 |
| `[data-file-panel]` | 元素数 | 0 | 个 | 375 | 面板元素数（该档右栏不渲染） | 0 |
| `[data-file-drawer]` | width | 280 | px | 768 | 覆盖抽屉边界框宽度 | ±0.5 |
| `[data-file-drawer]` | max-width | calc(100vw - var(--rail-strip)) | px | 768 | 覆盖抽屉边界框宽度 | ±0.5 |
| `[data-file-drawer]` | inset-inline-end | 0 | px | 768 | 抽屉右边缘与视口右边缘距离 | ±0.5 |
| `[data-file-drawer]` | height | 100 | vh | 768 | 抽屉边界框高度 | ±0.5 |
| `[role="tablist"]` | height | 51 | px | 全部 | 标签行边界框高度 | ±0.5 |
| `[role="tab"]` | height | 51 | px | 全部 | 标签可点区边界框高度 | ±0.5 |
| `[role="tab"]` | padding-inline | 12 | px | 全部 | 计算样式 | 0 |
| `[role="tab"][aria-selected="true"]` | border-block-end-width | 2 | px | 全部 | 计算样式 | 0 |
| `[data-file-row]` | min-height | 56 | px | 全部 | 首行边界框高度 | ±0.5 |
| `[data-file-row]` | padding-block | 8 | px | 全部 | 计算样式 | 0 |
| `[data-file-row]` | padding-inline | 12 | px | 全部 | 计算样式 | 0 |
| `[data-file-row]` | border-block-end-width | 1 | px | 全部 | 计算样式 | 0 |
| `[data-file-name]` | font-size | 13 | px | 全部 | 计算样式 | ±0.5 |
| `[data-file-name]` | line-height | 20 | px | 全部 | 计算样式 | ±0.5 |
| `[data-file-meta]` | font-size | 11 | px | 全部 | 计算样式 | ±0.5 |
| `[data-file-meta]` | line-height | 16 | px | 全部 | 计算样式 | ±0.5 |
| `[data-kind-filter]` | height | 32 | px | 全部 | 控件边界框高度 | ±0.5 |
| `[data-kind-filter]` | border-width | 1 | px | 全部 | 计算样式 | 0 |
| `[data-kind-filter]` | border-radius | 6 | px | 全部 | 计算样式 | 0 |
| `[data-retry-button]` | min-height | 44 | px | 全部 | 按钮边界框高度 | ±0.5 |
| `[data-retry-button]` | min-width | 88 | px | 全部 | 按钮边界框宽度 | ±0.5 |
| `[data-file-skeleton]` | height | 56 | px | 全部 | 骨架行边界框高度 | ±0.5 |
| `[role="tab"]` | outline-width | 2 | px | 全部 | 聚焦时计算样式 | 0 |
| `[role="tab"]` | outline-offset | 2 | px | 全部 | 聚焦时计算样式 | 0 |
| `[data-file-empty]` | padding-block | 24 | px | 全部 | 计算样式 | 0 |
| `[data-file-error]` | padding-block | 16 | px | 全部 | 计算样式 | 0 |
| `[data-file-total]` | font-size | 11 | px | 1180 | 计算样式 | ±0.5 |
| `[role="tab"]` | font-size | 12 | px | 全部 | 未选中标签计算样式 | ±0.5 |
| `[role="tab"]` | color | `--muted` | — | 全部 | 未选中标签计算样式（解析为 rgb(104,107,115)） | 0 |
| `[role="tab"]:hover` | background-color | `--surface-2` | — | 全部 | 悬停 300ms 后计算样式（解析为 rgb(244,243,239)） | 0 |
| `[role="tab"]:active` | background-color | `--surface-3` | — | 全部 | 按住期间计算样式（解析为 rgb(239,237,232)） | 0 |
| `[role="tab"]:focus-visible` | outline-color | `--accent` | — | 全部 | 键盘聚焦时计算样式（解析为 rgb(61,61,224)） | 0 |
| `[role="tab"]:focus-visible` | box-shadow | `--focus` | — | 全部 | 键盘聚焦时计算样式 | 0 |
| `[role="tab"][aria-selected="true"]` | font-size | 13 | px | 全部 | 选中标签计算样式 | ±0.5 |
| `[role="tab"][aria-selected="true"]` | color | `--ink` | — | 全部 | 选中标签计算样式（解析为 rgb(22,23,27)） | 0 |
| `[role="tab"][aria-selected="true"]` | font-weight | 600 | — | 全部 | 选中标签计算样式 | 0 |
| `[role="tab"][aria-selected="true"]` | border-block-end-color | `--accent` | — | 全部 | 选中标签计算样式（解析为 rgb(61,61,224)） | 0 |
| `[role="tab"]:not([aria-selected="true"])` | border-block-end-color | transparent | — | 全部 | 未选中标签计算样式 | 0 |
| `[data-kind-badge]` | background-color | `--surface-2` | — | 全部 | 徽标计算样式（解析为 rgb(244,243,239)） | 0 |
| `[data-kind-badge]` | color | `--ink-2` | — | 全部 | 徽标计算样式（解析为 rgb(58,60,67)） | 0 |
| `[data-kind-badge]` | font-size | 11 | px | 全部 | 徽标计算样式 | ±0.5 |
| `[data-file-panel]` | background-color | `--surface` | — | 全部 | 面板计算样式（解析为 rgb(255,255,255)） | 0 |
| `[data-file-panel]` | border-inline-start-width | 1 | px | 全部 | 面板计算样式 | 0 |
| `[data-file-row]` | border-block-end-color | `--line-soft` | — | 全部 | 行计算样式（解析为 rgb(239,237,232)） | 0 |
| `[data-file-skeleton]` | background-color | `--surface-2` | — | 全部 | 骨架行计算样式（解析为 rgb(244,243,239)） | 0 |
| `[data-kind-filter]` | width | 96 | px | 全部 | 控件边界框宽度 | ±0.5 |
| `[data-kind-filter]` | color | `--ink-2` | — | 全部 | 控件计算样式（解析为 rgb(58,60,67)） | 0 |
| `[data-kind-filter]` | border-color | `--muted` | — | 全部 | 控件计算样式（解析为 rgb(104,107,115)） | 0 |
| `[data-kind-filter]:hover` | border-color | `--ink-2` | — | 全部 | 悬停期间计算样式（解析为 rgb(58,60,67)） | 0 |
| `[data-kind-filter]:focus-visible` | outline-width | 2 | px | 全部 | 键盘聚焦时计算样式 | 0 |
| `[data-kind-filter]:focus-visible` | outline-offset | 2 | px | 全部 | 键盘聚焦时计算样式 | 0 |
| `[data-kind-filter]:disabled` | color | `--faint` | — | 全部 | 禁用态计算样式（解析为 rgb(154,156,164)） | 0 |
| `[data-retry-button]` | background-color | `--surface` | — | 全部 | 按钮计算样式（解析为 rgb(255,255,255)） | 0 |
| `[data-retry-button]` | border-color | `--line` | — | 全部 | 按钮计算样式（解析为 rgb(230,228,222)） | 0 |
| `[data-retry-button]` | border-radius | 8 | px | 全部 | 计算样式 | 0 |
| `[data-retry-button]:hover` | background-color | `--surface-2` | — | 全部 | 悬停期间计算样式（解析为 rgb(244,243,239)） | 0 |
| `[data-retry-button]:active` | background-color | `--surface-3` | — | 全部 | 按下期间计算样式（解析为 rgb(239,237,232)） | 0 |
| `[data-retry-button]:disabled` | color | `--faint` | — | 全部 | 禁用态计算样式（解析为 rgb(154,156,164)） | 0 |
| `[data-file-close]` | width | 44 | px | 768 | 关闭按钮边界框宽度 | ±0.5 |
| `[data-file-close]` | height | 44 | px | 768 | 关闭按钮边界框高度 | ±0.5 |
| `[data-file-empty-icon]` | width | 24 | px | 全部 | 空态图标边界框宽度 | ±0.5 |
| `[data-file-empty-icon]` | height | 24 | px | 全部 | 空态图标边界框高度 | ±0.5 |
| `[role="tab"]:not([aria-selected="true"])` | background-color | transparent | — | 全部 | 未选中标签计算样式 | 0 |
| `[role="tab"]:not([aria-selected="true"])` | border-block-end-width | 2 | px | 全部 | 未选中标签计算样式 | 0 |
| `[role="tab"]:hover` | color | `--ink-2` | — | 全部 | 悬停 300ms 后计算样式（解析为 rgb(58,60,67)） | 0 |
| `[role="tab"]:active` | color | `--ink` | — | 全部 | 按住期间计算样式（解析为 rgb(22,23,27)） | 0 |
| `[data-file-name]` | color | `--ink` | — | 全部 | 文件名计算样式（解析为 rgb(22,23,27)） | 0 |
| `[data-file-meta]` | color | `--muted` | — | 全部 | 辅助文本计算样式（解析为 rgb(104,107,115)） | 0 |
| `[data-kind-filter]` | font-size | 12 | px | 全部 | 控件计算样式 | ±0.5 |
| `[data-kind-filter]:active` | background-color | `--surface-2` | — | 全部 | 按住期间计算样式（解析为 rgb(244,243,239)） | 0 |
| `[data-kind-filter]:disabled` | background-color | `--surface-2` | — | 全部 | 禁用态计算样式（解析为 rgb(244,243,239)） | 0 |
| `[data-kind-filter]:focus-visible` | outline-color | `--accent` | — | 全部 | 键盘聚焦时计算样式（解析为 rgb(61,61,224)） | 0 |
| `[data-retry-button]` | border-width | 1 | px | 全部 | 计算样式 | 0 |
| `[data-retry-button]` | color | `--ink` | — | 全部 | 按钮文字计算样式（解析为 rgb(22,23,27)） | 0 |
| `[data-retry-button]` | font-size | 13 | px | 全部 | 计算样式 | ±0.5 |
| `[data-retry-button]:focus-visible` | outline-width | 2 | px | 全部 | 键盘聚焦时计算样式 | 0 |
| `[data-retry-button]:focus-visible` | outline-offset | 2 | px | 全部 | 键盘聚焦时计算样式 | 0 |
| `[data-retry-button]:focus-visible` | outline-color | `--accent` | — | 全部 | 键盘聚焦时计算样式（解析为 rgb(61,61,224)） | 0 |
| `[data-retry-button]:disabled` | background-color | `--surface-2` | — | 全部 | 禁用态计算样式（解析为 rgb(244,243,239)） | 0 |
| `[data-file-panel]` | border-inline-start-color | `--line` | — | 全部 | 面板计算样式（解析为 rgb(230,228,222)） | 0 |

### 设计约束
1. 组件边界：只允许复用或扩展 `frontend/src/components/manifest.json` 已登记的组件，页面不写定制样式；本次只新增 `COMP-file-row` 一个组件，其余为复用或扩展变体；编号规则取 `docs/product/ID-SPEC.md` 的 `COMP-<kebab>`，新建编号与既有 `COMP-right-panel-tabs` 不冲突。
2. 视觉边界：沿用暖纸底、白面、1px 线、圆角 8 与 12、无阴影的既有体系；令牌唯一来源是 `frontend/src/styles/tokens.css`，页面不得出现字面色值。
3. 响应式边界：375 档右栏不渲染，文件页在该档不可达，这是 `specs/contract/design/F01-会话与消息/INDEX.md` 的 FP-F01-008 结论，本次不改；768 档右栏折叠为 40 图标条，文件页以 280 覆盖抽屉打开，Esc 关闭并把焦点还给图标；1180 与 1600 档右栏 320 由 40 图标条与 280 面板组成，取值见 tokens.css 的 `--rail` 320px、`--rail-strip` 40px 与 `--rail-task-panel` 280px（`--rail` 在文件中声明两次，生效值为第二次的 320px）。
4. 性能边界：列表一次渲染接口返回的全部行，不做分页器与虚拟滚动，滚动交给右栏内容区；原因是六条验收标准都以 `files.length` 定行数，虚拟滚动会让 DOM 行数与断言不一致。
5. 兼容边界：文件标签追加在现有三个标签之后，不改它们的顺序、宽度与选中逻辑；标签选中状态不跨会话持久化，本次新增的「文件」同样不持久化。
6. 文案边界：界面固定文案只取本文件与产品 spec 已写的句子，不新造业务术语；类型徽标的中文映射见本文件「行内文本与格式化规则」第 1 条。

## 二、设计点与页面、交互说明

### 设计点承接表
一个验收标准一行，六条验收标准对应六行；同一个需求点 REQ-F04-001 重复出现不是合并，设计点按 AC 拆开。

| 需求点编号 | 设计点 | 页面或组件 | 交互说明 | 依赖 |
|---|---|---|---|---|
| `REQ-F04-001` / `AC-FILE-001-01` | 入口与条数一致：第四个标签打开文件页，行数等于 `files.length`，首屏不截断 | `Tabs` 标签项与 `RightPanel` 文件面板 | 点击标签即请求，成功后按接口顺序渲染全部行，总数文本与行数同源 | 会话文件聚合接口与右栏容器 |
| `REQ-F04-001` / `AC-FILE-001-02` | 行内四类可见信息与一位小数格式化 | `FileRow` 与 `Badge` | 文件名单行省略，类型徽标、大小一位小数、时间固定格式；接口九个字段全量接收 | 九字段契约由 `tech.md` 固定 |
| `REQ-F04-001` / `AC-FILE-001-03` | 空态替代行列表，隐藏总数文本 | `EmptyState` 的 `file` 变体 | 总数为 0 时渲染空态与刷新按钮，文件行 0，总数节点不渲染 | 无 |
| `REQ-F04-001` / `AC-FILE-001-04` | 可恢复错误态与重试 | `ErrorState`、`Button` 与 `LoadingState` | 500 或网络失败显示重试，行数 0，点击后请求计数从 1 到 2 | 网络日志断言 |
| `REQ-F04-001` / `AC-FILE-001-05` | kind 三值在界面不可越界，拒绝文案可读 | `Input` 的 `filter` 变体与 `ErrorState` | 下拉只有全部、产物、上传、工作区；接口 400 时显示错误文案与返回入口 | 接口错误文案 |
| `REQ-F04-001` / `AC-FILE-001-06` | 会话不存在不落空态 | `ErrorState` 的不可恢复分支 | 404 显示「会话不存在」与「返回会话列表」，不渲染空态与重试 | 接口 404 契约 |

### 交给架构的输入
- 组件与状态矩阵、状态转移表、几何与视觉规则表交给 `frontend.md` 的组件与样式节，以及 `tech.md` 的前端数据流节。
- 接口需要返回文件总数与逐条文件对象，九个字段的名称与顺序由 `tech.md` 固定；前端只映射名称、字节数、类别与修改时间四类可见信息，其余字段不渲染但不裁剪。
- 错误映射交给前后端：500 与网络失败可重试，404、400、403 不可重试；404 的固定文案「会话不存在」由接口与界面各定义一处，400 的错误文案为「kind 只支持 artifact|upload|workspace」。
- 请求生命周期交给前端 spec：进入即请求、离开即取消、重试把请求计数从 1 加到 2，供 AC-FILE-001-04 的网络日志断言。
- 令牌镜像 36 条与 `tokens.css` 同名同值，本次不新增令牌；前端实现不得引入字面色值，几何与断点按本文件表格落地。

## 三、回写长期 spec 方案

### 回写目标章节
- `specs/contract/design/INDEX.md`：分类清单里 F04 一行由「6 个功能点，全部 N/A」改为「6 个功能点，FP-F04-001 有材料，其余 5 个 N/A」；变更历史追加 CHG-FILE-161 一行；版本由 v1.0 改为 v1.1，最近变更号写 CHG-FILE-161，更新时间写回写当天。
- `specs/contract/design/F04-文件与交付物/INDEX.md`：功能点清单里 FP-F04-001 的「本角色材料」由 `N/A` 改为 `FP-F04-001.md`；新增功能点文件 `FP-F04-001.md`，照 `docs/framework/templates/long-term/FP-design.md` 的章节写页面与流程、组件与状态、令牌与可访问性、设计约束与变更历史；变更历史追加 CHG-FILE-161；版本与最近变更号同步改为 v1.1 与 CHG-FILE-161。
- 只改 F04 分类与角色 INDEX 的版本、最近变更号、更新时间与变更历史四处，F01 与其它分类的长期内容保持原样；不新增角色树以外的文件。
- 回写内容以本文件的第一、二部分为唯一来源，不引入本次未写的新页面、新组件或新令牌。

### 待验证的设计决策
每条写确认人与验证结果落地两项；实现与评审确认后删掉对应行，不留在 spec 里。

| 类别 | 决策或例外 | 确认人 | 验证结果落地 |
|---|---|---|---|
| 待验证决策 | 768 至 1179 档文件页以 280 覆盖抽屉承载，不用内联面板 | 确认人：需求方（产品） | 验证结果落地：本文件「页面与流程」第 1 条与「设计约束」第 3 条；阶段三回写 `specs/contract/design/F04-文件与交付物/FP-F04-001.md` 的「页面与流程」节 |
| 待验证决策 | 类型徽标按文件类别映射为产物、上传、工作区三值，格式细分不在本次可见字段 | 确认人：产品 | 验证结果落地：本文件「组件与状态」的「行内文本与格式化规则」第 1 条；阶段三回写 `specs/contract/design/F04-文件与交付物/FP-F04-001.md` 的「组件与状态」节 |
| 待验证决策 | 大小按 1024 与 1048576 分档，B、KB、MB 都保留一位小数，0 字节显示 `0.0 B` | 确认人：产品 | 验证结果落地：本文件「组件与状态」的「行内文本与格式化规则」第 2 条；阶段三回写 `specs/contract/design/F04-文件与交付物/FP-F04-001.md` 的「组件与状态」节 |
| 待验证决策 | 类型筛选默认「全部」，选项只有全部、产物、上传、工作区，切换后带 kind 重新请求 | 确认人：产品 | 验证结果落地：本文件「页面与流程」第 5 条与「组件与状态」的筛选默认态行；阶段三回写 `specs/contract/design/F04-文件与交付物/FP-F04-001.md` 的「组件与状态」节 |
| 待验证决策 | 目标尺寸按标签可点区高 51、筛选 32×96、重试 44×88、关闭 44×44 落地 | 确认人：设计 owner | 验证结果落地：本文件「可访问性」表第 7 行与「令牌与可访问性」的几何规则表中 `[role="tab"]`、`[data-kind-filter]`、`[data-retry-button]`、`[data-file-close]` 四组选择器行 |
| 例外 | 行分割线与面板边线 1px `--line` 对比 1.27:1、空态装饰图标 `--faint` 对比 2.74:1 不按 1.4.11 判 | 确认人：设计 owner 与用户视觉确认 | 验证结果落地：本文件「对比度实测」表第 10、11 行与自证日志中的对比度重算输出 |
| 例外 | 375 档右栏不渲染，文件页在该档不可达 | 确认人：需求方（2026-11-22 右栏 375 档裁决） | 验证结果落地：本文件「设计约束」第 3 条；阶段三回写 `specs/contract/design/F04-文件与交付物/FP-F04-001.md` 的「设计约束」节 |

### 回写验收
- 回写后 `specs/contract/design/INDEX.md` 的版本、最近变更号、更新时间与变更历史四字段与本次回写一致，F04 行写明 FP-F04-001 有材料。
- 回写后 `specs/contract/design/F04-文件与交付物/INDEX.md` 的版本为 v1.1、最近变更号为 CHG-FILE-161，FP-F04-001 指向 `FP-F04-001.md`，其余 5 个功能点仍为 N/A。
- 新增的 `FP-F04-001.md` 章节照 `docs/framework/templates/long-term/FP-design.md`，其中「令牌与可访问性」写全七项，令牌表与 `frontend/src/styles/tokens.css` 同名同值，复跑本文件自证脚本的令牌比对项应仍为通过。
- 证据位置为 `specs/contract/design/INDEX.md`、`specs/contract/design/F04-文件与交付物/INDEX.md` 与 `specs/contract/design/F04-文件与交付物/FP-F04-001.md`，阶段三验收按本节逐条核对。

## 自证

本节记录设计 spec 交付前的结构核对、令牌比对、几何核对与对比度计算，命令与结果以日志为准。自检脚本位于 `.tmp/CHG-FILE-161/design-selfcheck.ps1`，只读本 spec、`product.md`、`tokens.css` 与目录清单，不改任何输入文件。本次核对共 45 项，逐项判定见日志。

【命令原文】

```
powershell.exe -NoProfile -ExecutionPolicy Bypass -File 'E:\dsh_home\workspaces\agent\.tmp\CHG-FILE-161\design-selfcheck.ps1' -SpecPath 'E:\dsh_home\workspaces\agent\specs\changes\CHG-FILE-161\design.md' -ProductPath 'E:\dsh_home\workspaces\agent\specs\changes\CHG-FILE-161\product.md' -TokenCss 'E:\dsh_home\workspaces\agent\frontend\src\styles\tokens.css' -ChangeDir 'E:\dsh_home\workspaces\agent\specs\changes\CHG-FILE-161' -TmpDir 'E:\dsh_home\workspaces\agent\.tmp\CHG-FILE-161' -LogPath 'E:\dsh_home\workspaces\agent\.tmp\CHG-FILE-161\design-selfcheck.log'
```

【输出摘要】

- 结构与模板：首部五字段齐，product.md 哈希与实测一致，三部分 12 节与模板一致，自证为文档末节，结论通过。
- 需求承接：6 条 AC 各一行，五列齐全，行内设计点、页面或组件与交互说明非空，结论通过。
- 组件与状态：7 个组件各 8 态共 56 行，组件选型 11 个组件中的 `List` 与 `LoadingState` 已各建矩阵、其余 4 个无状态组件按免建清单登记，状态转移 14 条且保留「保持原状态」行，结论通过。
- 页面四态：空态、加载、错误与权限各写触发条件与界面表现，不可恢复错误与权限的申请入口、返回入口齐全，结论通过。
- 几何与令牌：几何规则 83 条七列齐全、断点四档齐、选择器无非合规写法、数值与单位一致、状态矩阵的视觉规则逐条以 80 组选择器与属性承接；令牌镜像 36 条与 tokens.css 同名同值且覆盖全文实际使用，令牌变更记 `N/A：理由` 与批准人；对比度 11 对重算与表内数值一致，结论通过。
- 可访问性：七项逐行，1.4.3、1.4.11、2.5.8 与 2.4.11 均出现，焦点可见面积写不低于 90%，结论通过。
- 回写与待验证：7 条决策与例外都写「确认人：」与「验证结果落地：」，回写目标章节与回写验收证据位置齐全，结论通过。
- 落点与编码：变更目录 4 个文件（`design.md`、`product.md`、`requirement.md`、`STATUS.md`）且无子目录，`.tmp` 落点为脚本与日志，spec 为 UTF-8 无 BOM 且 LF，全文无旧称口径词与空泛评语，结论通过。

【结果】

通过 45 项、不通过 0 项

【exit code】

0

【证据落点】

`.tmp/CHG-FILE-161/design-selfcheck.log`（UTF-8 无 BOM，LF），本次真跑一次留档；复跑时把 `-LogPath` 换成新的日志路径即可，脚本按显式路径写日志、不要求落在 `-TmpDir` 下，因此复跑不会污染 `.tmp/CHG-FILE-161/` 的允许清单；命令与逐项判定见该日志，本表不再抄录。
