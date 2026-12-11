# 变更设计 spec · CHG-FILE-156

| 字段 | 取值 |
|---|---|
| 变更号 | `CHG-FILE-156` |
| 文件类型 | `design` |
| owner 角色 | 设计 |
| 输入文件 | `specs/changes/CHG-FILE-156/product.md`、设计角色树入口 `specs/contract/design/INDEX.md`、分类 `specs/contract/design/F04-文件与交付物/INDEX.md` 与 `specs/contract/design/F01-会话与消息/INDEX.md`、模板 `docs/framework/templates/change/design.md`、工程细则 `docs/framework/domains/product-design.md`、条件附件模板 `docs/framework/templates/engineering/token-change.md`、令牌源 `frontend/src/styles/tokens.css`、风格基线 `DESIGN.md` |
| 产品 spec SHA256 | `2287F8A01F80764CD77EEEDF8A3DFA07247500DEEDF83BA7C42F050D6B5A13E8` |
| 更新时间 | `2026-12-11` |

## 一、总体方案

### 设计依据

- 产品结论：`specs/changes/CHG-FILE-156/product.md` 的需求点 `REQ-F04-001` 与六条验收标准 `AC-FILE-001-01` 至 `AC-FILE-001-06` 定下入口与条数、逐行四字段、空态、失败重试、非法 `kind` 拒绝与会话不存在六件事；本次设计只承接这六条，不增加产品未定的行为。
- 长期设计结论：设计角色树 `F01-会话与消息/INDEX.md` 的 `FP-F01-008` 与 `FP-F01-009` 定右栏为 40 宽竖向标签条加 280 宽内容区、整栏 320；本次沿用这套壳，只在竖条尾部增加第 4 个标签。
- 长期材料缺口：`F04-文件与交付物/INDEX.md` 把 `FP-F04-001` 至 `FP-F04-006` 全部登记为 N/A（无现有设计材料，批准人：用户）；本次是 `FP-F04-001` 的第一份设计材料，不覆盖其余五个功能点。
- 视觉与令牌来源：风格基线 `DESIGN.md` 第 2 节色板、第 3 节字体、第 4 节布局与第 5 节组件状态；令牌源为 `frontend/src/styles/tokens.css` 的现有变量，本次不新增、不改值。
- 待确认项：无。产品 spec 的「待确认」为空，设计不再留开放问题。

### 设计目标与原则

- 目标：用户从会话右栏一个标签进入文件页，在一次滚动内看清本会话的产物、上传与工作区文件，并在无数据、加载失败与会话不存在三种情况下都能判断当前状态与下一步动作。
- 复用优先：右栏壳、竖条按钮、标签面板、状态块结构、按钮基样式与徽标样式全部复用现有组件；只有文件页容器、列表、行与状态块新建。
- 只读优先：文件行只展示，不提供预览、下载、删除与重命名入口；`product.md` 已把这些列为非目标。
- 状态可判：每种页面状态对应一个 `data-state` 取值，状态之间逐条登记事件与副作用，验收按选择器、文案与数值判断，不靠观感。
- 焦点可追：所有可点元素用原生按钮或原生 `select`，焦点顺序、焦点环、错误播报与焦点找回逐项写明，状态切换不丢焦点。
- 改动收敛：既有三标签的顺序、尺寸、间距、图标字形与页脚汇总不变；四个竖条标签的图标色统一从 `--faint` 调到 `--muted`，作为 1.4.11 非文本对比修正单独登记。

### 页面与流程

- 页面：会话页右栏的「文件」标签面板，不新增路由。面板沿用 44 高头部、可滚动内容区与 28 高页脚，内容区宽度 280。
- 入口：竖条第 4 个按钮，图标 `▥`，可访问名称「文件」，不显示数字角标。宽档（视口不小于 1024）点击后展开或切换到文件面板；抽屉档（760 至 1023）点击后打开覆盖式抽屉并选中文件；375 档右栏整体不渲染，没有入口。
- 主流程：进入标签后发起一次文件列表请求，内容区先显示 3 行骨架并禁用筛选；成功且 `files.length` 大于 0 时渲染列表，行序与接口返回顺序一致，三类文件用行内徽标区分而不分组，保证行数与接口条数一一对应；成功且 `total` 为 0 时按当前筛选渲染首次为空或筛选为空。
- 筛选流程：类型下拉固定四项「全部、产物、上传、工作区」，默认「全部」。选择非「全部」时请求带对应的 `kind`，选择「全部」时不带 `kind`；切换筛选中止上一请求并重新加载，只接受最新一次响应。
- 失败流程：网络错误、HTTP 500 与 10 秒超时进入可恢复错误，显示原因、下一步与「重试」，点击重试只发起一次新请求；HTTP 404 进入会话不存在态，显示「返回主会话」，不渲染空态；HTTP 400 按固定文案处理并给出「查看全部」。
- 退出与中断：切到其它标签时文件页卸载，未返回的响应丢弃，再次进入重新请求。收起右栏只隐藏面板，请求继续，重新展开仍是文件标签与已加载内容。切换会话且文件标签保持选中时，筛选重置为「全部」并为新会话重新请求。
- 抽屉与 Esc：抽屉档按 Esc 关闭抽屉并把焦点还给刚才点击的文件标签；宽档按 Esc 不改变文件页。

### 组件与状态

组件清单如下，编号与后文八态矩阵、交接说明一致。

| 编号 | 组件 | 选型 | 位置与职责 |
|---|---|---|---|
| `COMP-F04-001` | 文件标签 | 复用并扩展 | 复用右栏竖条按钮；标签集合末尾追加第 4 项 `files`，尺寸 32×32、图标字号 18、选中底色与既有三标签一致 |
| `COMP-F04-002` | 文件页容器 | 新建 | 右栏没有可承载第四类数据的容器，既有三标签的内容组件各自绑定数据源，不能复用；放在右栏内容区，用 `[data-file-page]` 持有筛选、状态区与列表，`data-state` 取 ready、loading、empty、empty-filtered、error、not-found 六个值 |
| `COMP-F04-003` | 文件类型筛选 | 复用并扩展 | 复用 `.select` 的 32 高、6 圆角与 12 号字，新增全宽变体并把描边色改为 `--muted`，满足 1.4.11 非文本 3:1 |
| `COMP-F04-004` | 文件列表 | 新建 | 右栏没有行式只读列表，任务卡是卡片、交付物行是单行结构，都不能承载 N 行两行式文件行；放在文件页容器内，用 `ul[data-file-list]` 只读渲染，行序与接口响应一致 |
| `COMP-F04-005` | 文件行 | 新建 | 既有交付物行是 30 高单行加打开按钮，不承担「两行四字段、只读」的文件语义；放在文件列表内，用 `li[data-file-row]` 渲染第一行文件名与第二行类别徽标、大小、类型与时间，徽标复用 `Badge` 默认变体并加 `data-file-kind-badge` 属性 |
| `COMP-F04-006` | 文件状态块 | 新建 | 既有 `EmptyState` 的标题 11px、说明 10px `--faint`，与白底对比 2.74:1，直接复用会把不合格对比带进新页；扩展变体需要同时改字号、颜色、间距与边框，等价于新建；放在内容区，四个变体为首次为空、筛选为空、可恢复错误、会话不存在 |
| `COMP-F04-007` | 状态块主按钮 | 复用并扩展 | 复用 `.btn` 的描边与圆角，新增 `.file-action` 样式变体并加 `data-file-action` 属性，最小 88×44，满足 2.5.8 的主操作尺寸 |
| `COMP-F04-008` | 加载骨架 | 复用并扩展 | 复用 `Skeleton` 的块形态，新增 50 高静态骨架，不放闪烁动画 |

新增组件与新增变体的截图路径在实现后补采，统一登记到 `frontend/review/CHG-FILE-156/`；设计阶段没有截图，按待验证处理。

文件页的 DOM 契约以 `data-*` 为准，视觉规则表的选择器列全部落在这些属性上：`data-file-page`、`data-file-filter`、`data-file-filter-label`、`data-file-kind`、`data-file-list`、`data-file-row`、`data-file-name`、`data-file-meta`、`data-file-kind-badge`、`data-file-size`、`data-file-type`、`data-file-time`、`data-file-skeleton`、`data-file-skeleton-row`、`data-file-state`、`data-file-empty`、`data-file-error`、`data-file-retry`、`data-file-action`、`data-file-state-title`、`data-file-state-desc`、`data-file-count`。

八态矩阵按组件逐行给出。状态列里写该状态的可见结果与对应验收断言，触发条件在状态转移表逐条给出；不适用时写「不适用」与理由，不留空。

| 组件 | 默认 | 悬停 | 聚焦 | 按下 | 禁用 | 加载 | 空 | 错误 |
|---|---|---|---|---|---|---|---|---|
| `COMP-F04-001` 文件标签 | 32×32 图标按钮，图标 `▥`，字号 18，色 `--muted`，透明底，可访问名称「文件」，不显示角标（A-01） | 不适用：既有三标签不定义悬停底，第四项保持一致，指针经过不改样式 | 全局 `:focus-visible` 轮廓 2px `--accent`、偏移 2px（A-13、A-14） | 不适用：点击后立即进入选中态，选中底 `--accent-soft` 就是按下反馈，不叠第二层 | 不适用：文件标签永不禁用，无文件时也必须能进入空态（AC-003） | 不适用：标签自身不加载数据，加载在面板内表达（A-08） | 不适用：空态在面板内呈现（A-05） | 不适用：错误在面板内呈现（A-06、A-12） |
| `COMP-F04-002` 文件页容器 | `data-state="ready"`，列表可见，行数等于响应 `files.length`（A-03） | 不适用：容器不接收指针态，也不响应悬停 | 容器设 `tabindex="-1"`，只在程序性转移焦点时聚焦，不触发可见焦点环（A-13） | 不适用：容器不可点击 | 不适用：整页不禁用，会话不存在用状态块替换内容（A-12） | `data-state="loading"`，3 行骨架，`aria-busy="true"`，筛选禁用（A-08） | `data-state="empty"` 或 `empty-filtered`，列表不渲染，状态块可见（A-05） | `data-state="error"` 或 `not-found`，列表不渲染，状态块可见（A-06、A-10、A-12） |
| `COMP-F04-003` 类型筛选 | 可见标签「类型」加原生 `select`，宽 100%，高 32，描边 1px `--muted`，值「全部」（A-11） | 描边变 `--accent`，其余不变（A-13） | 轮廓 2px `--accent`、偏移 2px；下拉展开由浏览器绘制（A-13） | 不适用：原生 `select` 的展开态由浏览器控件绘制，设计不自绘 | 加载、可恢复错误、会话不存在三态置 `disabled`，文字 `--muted`，底 `--surface-2`，光标 not-allowed（A-08） | 用禁用表达等待，不叠加转圈，也不改变高度（A-08、A-09） | 不适用：选项固定四项，不随数据变化（A-11） | 不适用：固定枚举没有校验错误；服务端 400 走容器错误态并禁用筛选（E-11、A-11） |
| `COMP-F04-004` 文件列表 | `ul[data-file-list]` 渲染 N 行，N 等于响应 `files.length`，行序与响应一致（A-03） | 不适用：列表不可交互 | 不适用：列表不获焦，行也不进 Tab 序列（A-18） | 不适用：列表不可点击 | 不适用：列表不整体禁用 | 不适用：加载时列表不渲染，由骨架替代（A-08） | 不适用：空态不渲染列表（A-05） | 不适用：错误态不渲染列表（A-06、A-12） |
| `COMP-F04-005` 文件行 | 两行：文件名 13px 单行省略；第二行徽标、大小、类型、时间依次排列；最小高 48，下边框 1px `--line-soft`（A-04） | 不适用：行只读，不做悬停高亮，避免误导可点击 | 不适用：行不获焦，不进入 Tab 序列（A-18） | 不适用：行不可点击 | 不适用：行不单独禁用 | 不适用：加载时由骨架行替代 | 不适用：空态行数为 0（A-05） | 不适用：错误态行数为 0（A-06） |
| `COMP-F04-006` 文件状态块 | 不适用：块只在空态或错误态渲染 | 不适用：块不可交互，内部按钮另有状态 | 不适用：块不获焦，焦点落在内部按钮上 | 不适用：块不可点击 | 不适用：块没有禁用形态 | 不适用：加载由骨架表达（A-08） | 首次为空显示 C-08、C-09、C-10；筛选为空显示 C-11、C-12、C-13；行数 0，不渲染计数（A-05） | 可恢复错误显示 C-15、C-16 或 C-17、C-18；会话不存在显示 C-19、C-20、C-21；`role="alert"`，不渲染空态（A-06、A-10、A-12） |
| `COMP-F04-007` 状态块主按钮 | 最小 88×44，描边 1px `--accent`，底 `--surface`，文字 `--accent` 12px，圆角 6（A-13） | 底变 `--accent-soft`，文字与描边保持 `--accent` | 轮廓 2px `--accent`、偏移 2px（A-13） | 底 `--accent-soft`，叠加 1px `--accent` 内描边，视觉边框 2px | 不适用：请求开始后按钮随状态块一起被骨架替换，没有禁用渲染（A-08） | 不适用：加载态替换整块，按钮不在 DOM 中（A-08） | 不适用：按钮是空态行动入口，不进入空态 | 不适用：按钮是恢复入口，不进入错误态 |
| `COMP-F04-008` 加载骨架 | 不适用：骨架只在加载态渲染 | 不适用：骨架不可交互 | 不适用：骨架不获焦 | 不适用：骨架不可点击 | 不适用：骨架没有禁用形态 | 3 行，每行 50 高，底 `--surface-2`，圆角 4，行间 1px `--line-soft` 分隔，静态无动画，容器 `role="status"` 与 `aria-label="文件加载中…"`（A-08、A-09、A-17） | 不适用：骨架只在加载态渲染 | 不适用：骨架只在加载态渲染 |

状态转移逐条如下，事件、前置状态、目标状态与副作用各占一列。

| 编号 | 事件 | 前置状态 | 目标状态 | 副作用与断言 |
|---|---|---|---|---|
| E-01 | 宽档点击「文件」标签，面板处于收起态 | 面板收起 | 文件页 loading | 展开面板，请求计数加 1，筛选禁用，焦点留在标签（A-02、A-08） |
| E-02 | 宽档点击「文件」标签，当前是其它标签 | overview、tasks 或 deliverables | 文件页 loading | 切换标签，请求计数加 1（A-02） |
| E-03 | 宽档点击已选中的「文件」标签 | 文件页 ready、empty 或 error | 面板收起 | 不重新请求，保留已加载状态（A-02） |
| E-04 | 抽屉档点击「文件」标签 | 抽屉关闭 | 抽屉打开并进入文件页 loading | 请求计数加 1，焦点留在标签（A-02） |
| E-05 | 文件列表请求开始 | 任意文件状态 | loading | 渲染 3 行骨架，筛选 `disabled`，容器 `aria-busy="true"`；若焦点在筛选上，先把焦点移到页面容器再禁用（A-08、A-13） |
| E-06 | 请求成功且 `total` 大于 0 | loading | ready | 渲染 N 行，面板头显示「共 N 个文件」，筛选恢复可用（A-03） |
| E-07 | 请求成功且 `total` 为 0，筛选为「全部」 | loading | empty | 渲染首次为空块，行数 0，面板头计数为空（A-05） |
| E-08 | 请求成功且 `total` 为 0，筛选非「全部」 | loading | empty-filtered | 渲染筛选为空块，行数 0，面板头计数为空（A-05） |
| E-09 | 请求失败于网络错误、HTTP 500 或 10 秒超时 | loading | error | 渲染可恢复错误块，`role="alert"`，行数 0，筛选禁用，焦点移到页面容器（A-06、A-13） |
| E-10 | 请求失败于 HTTP 404 | loading | not-found | 渲染会话不存在块，不渲染空态，行数 0，提供「返回主会话」（A-12） |
| E-11 | 请求失败于 HTTP 400 | loading | error | 渲染固定文案 C-15、C-22 与「查看全部」，不显示服务端原文（A-11） |
| E-12 | 点击「重试」 | error | loading | 请求计数只加 1，焦点移到页面容器（A-07） |
| E-13 | 点击「刷新列表」 | empty | loading | 请求计数只加 1（A-07） |
| E-14 | 点击「查看全部」 | empty-filtered | loading | 筛选重置为「全部」，请求不带 `kind`，计数加 1（A-07、A-11） |
| E-15 | 切换筛选项 | ready、empty、empty-filtered 或 error | loading | 中止旧请求，只接受最新响应，计数加 1（A-08、A-11） |
| E-16 | 切换会话且文件标签保持选中 | 任意文件状态 | loading | 筛选重置为「全部」，清空旧行，计数加 1，旧会话响应丢弃（A-03、A-11） |
| E-17 | 切换到其它标签 | 任意文件状态 | 文件页卸载 | 丢弃未返回响应，再次进入按 E-01 或 E-02 重新请求 |
| E-18 | 收起右栏 | 任意文件状态 | 面板隐藏，状态保留 | 不取消请求，展开后仍是文件页 |
| E-19 | 点击「返回主会话」 | not-found | 主会话的文件页或概览 | 切回主会话，右栏切到概览，焦点落在左栏主会话行（A-12） |
| E-20 | 请求超过 10 秒未返回 | loading | error | 显示超时文案 C-16，重试按钮可用，行数 0（A-06） |

验收断言用于把设计稿转成可执行检查，编号在交接给测试时原样引用。

| 编号 | 断言 | 对应验收标准 |
|---|---|---|
| A-01 | 竖条第 4 个按钮存在，带 `[data-tab="files"]`，可访问名称为「文件」，且没有 `disabled` 或 `aria-disabled` | AC-FILE-001-01 |
| A-02 | 点击后 `[data-file-page]` 出现，且本次进入只发起 1 次文件列表请求 | AC-FILE-001-01 |
| A-03 | ready 时 `[data-file-row]` 数量等于响应 `files.length`，并等于接口 `total`；两者不一致按接口缺陷处理 | AC-FILE-001-01 |
| A-04 | 每行包含 `[data-file-name]`、`[data-file-size]`、`[data-file-type]`、`[data-file-time]` 四个节点，大小文本形如 `512.0 B`、`1.5 KB` 或 `1.5 MB` | AC-FILE-001-02 |
| A-05 | `total` 为 0 时 `[data-file-empty]` 存在、`[data-file-row]` 数量为 0、`[data-file-count]` 文本为空 | AC-FILE-001-03 |
| A-06 | HTTP 500 时 `[data-file-error]` 存在、行数为 0、`[data-file-retry]` 可见 | AC-FILE-001-04 |
| A-07 | 打开文件页后请求计数为 1，点一次「重试」后为 2，且没有并发重复请求 | AC-FILE-001-04 |
| A-08 | 加载中 `[data-file-page][data-state="loading"]` 存在，`aria-busy="true"`，骨架 3 行，筛选 `disabled` | 状态完整性 |
| A-09 | 骨架总高与 3 行列表高度差不超过 8px，数据到达时列表纵向不跳动 | 加载状态 |
| A-10 | 重试后再次失败，说明文案由 C-16 变为 C-17 | 错误识别 |
| A-11 | 筛选选项集合为「全部、产物、上传、工作区」四项，不含 `docx`；选择非「全部」时请求带对应 `kind` | AC-FILE-001-05 |
| A-12 | HTTP 404 时显示 C-19、C-20 与「返回主会话」，不渲染 `[data-file-empty]`，行数为 0 | AC-FILE-001-06 |
| A-13 | 焦点环计算值轮廓宽 2px、偏移 2px，轮廓色与相邻背景对比不低于 3:1 | 可访问性 |
| A-14 | Tab 序列为四个竖条标签、筛选、状态块主按钮；抽屉档按 Esc 关闭抽屉并把焦点还给标签 | 可访问性 |
| A-15 | Enter 与 Space 可以激活标签、按钮并展开原生 `select` | 可访问性 |
| A-16 | 文本缩放 200% 时无横向滚动，文件名省略不裁切，行高随字号增长 | 可访问性 |
| A-17 | 减少动效偏好下文件页动画与过渡时长为 0s | 可访问性 |
| A-18 | 文件行与列表不进入 Tab 序列，行上没有点击处理 | 非目标约束 |
| A-19 | 1180 视口下依次 Tab 到四个竖条标签、文件类型筛选与状态块主按钮，每个聚焦元素与外层滚动容器相交的可见面积不低于 90%，被遮挡部分不超过 10%，焦点环不被滚动容器裁切 | 可访问性（2.4.11） |

### 空态、加载、错误与权限

| 类别 | 触发条件 | 界面表现 | 主行动 | 验收断言 |
|---|---|---|---|---|
| 空态-首次为空 | 请求成功、`total` 为 0、筛选为「全部」 | 标题 C-08、说明 C-09，文件行 0，面板头计数为空 | C-10「刷新列表」 | A-05 |
| 空态-筛选为空 | 请求成功、`total` 为 0、筛选非「全部」 | 标题 C-11、说明 C-12，文件行 0，面板头计数为空 | C-13「查看全部」 | A-05 |
| 加载-首屏 | 进入文件标签或切换会话 | 3 行骨架，筛选禁用，容器 `aria-busy="true"` | 无，等待请求 | A-08、A-09 |
| 加载-切换筛选 | 筛选项变化 | 骨架替换旧列表，避免旧类型行残留 | 无，等待请求 | A-08、A-11 |
| 加载-重试 | 点击「重试」或「刷新列表」 | 同首屏骨架 | 无，等待请求 | A-07 |
| 错误-可恢复 | 网络错误、HTTP 500 或 10 秒超时 | 标题 C-15、说明 C-16；重试后再次失败说明改为 C-17；行 0；筛选禁用；`role="alert"` | C-18「重试」 | A-06、A-10 |
| 错误-非法筛选 | HTTP 400 | 标题 C-15、说明 C-22；行 0；筛选禁用 | C-13「查看全部」 | A-11 |
| 错误-会话不存在 | 会话在请求前已被删除，或访问的会话 id 不存在，接口返回 HTTP 404 | 标题 C-19、说明 C-20；行 0；不渲染空态；`role="alert"` | C-21「返回主会话」 | A-12 |
| 权限 | 不涉及 | `product.md` 未定义权限场景；接口错误只有 400、404、500 与网络失败；单用户本地部署没有权限分级 | 无 | 不适用 |

空态与错误态都使用固定文案，不拼接错误码原文。空态主行动一次只出现一个；错误态在可恢复时只给「重试」，在会话不存在时只给「返回主会话」，不把两个入口同时呈现。

### 令牌与可访问性

令牌变更结论为 `N/A`：本次界面全部沿用 `frontend/src/styles/tokens.css` 的现有令牌，没有令牌新增、改值、改作用域或废弃，四项均不成立；批准人为设计 owner，批准形式为授权设计决定，因此不产出 `token-change.md`。令牌镜像如下，`$type` 与 `$value` 逐项与 `tokens.css` 同名同值；这些令牌在 375、768、1180、1600 四档取同一值，没有变化档。

| 令牌名 | $type | $value | 使用位置 | 说明 |
|---|---|---|---|---|
| `--surface` | `color` | `#FFFFFF` | 面板、按钮底 | 右栏面板与行底色 |
| `--surface-2` | `color` | `#F4F3EF` | 徽标底、禁用底、骨架底 | 次级底 |
| `--line-soft` | `color` | `#EFEDE8` | 行下边框 | 轻分隔，非文本，不参与 1.4.11 判定 |
| `--ink` | `color` | `#16171B` | 文件名、状态块标题 | 正文主色 |
| `--ink-2` | `color` | `#3A3C43` | 徽标文字 | 次级正文 |
| `--muted` | `color` | `#686B73` | 图标、元信息、说明、筛选描边 | 次要文字与非文本边界 |
| `--accent` | `color` | `#3D3DE0` | 选中图标、焦点轮廓、按钮文字与描边 | 交互强调色 |
| `--accent-soft` | `color` | `#EEEEFC` | 选中底、按钮悬停底 | 强调浅底 |
| `--danger` | `color` | `#C43D49` | 错误标题 | 错误色 |
| `--rail-task-panel` | `dimension` | `280px` | 面板内容区宽度 | 来自右栏壳 |
| `--font-10` | `dimension` | `10px` | 徽标文字、面板头计数 | 最小字号 |
| `--font-11` | `dimension` | `11px` | 筛选标签、行元信息 | 辅助信息 |
| `--font-12` | `dimension` | `12px` | 筛选控件、按钮、状态说明 | 控件与说明 |
| `--font-13` | `dimension` | `13px` | 文件名、状态块标题 | 行主信息 |
| `--size-2` | `dimension` | `2px` | 焦点环偏移 | 全局焦点规则 |
| `--size-32` | `dimension` | `32px` | 标签尺寸、筛选高度 | 控件尺寸 |
| `--size-48` | `dimension` | `48px` | 文件行最小高 | 行尺寸 |
| `--border-2` | `dimension` | `2px` | 焦点环宽度 | 全局焦点规则 |
| `--r-4` | `dimension` | `4px` | 徽标圆角、骨架圆角 | 小圆角 |
| `--r-6` | `dimension` | `6px` | 筛选、按钮圆角 | 控件圆角 |
| `--sp-4` | `dimension` | `4px` | 筛选标签与控件的间距 | 间距刻度 |
| `--sp-8` | `dimension` | `8px` | 状态块间距、骨架间距 | 间距刻度 |
| `--sp-12` | `dimension` | `12px` | 行内边距、按钮内边距 | 间距刻度 |
| `--sp-24` | `dimension` | `24px` | 状态块上下内边距 | 间距刻度 |
| `--space-14` | `dimension` | `14px` | 既有内容区左右内边距 | 来自右栏壳 |

对比度按下表逐对计算，数值由相对亮度公式得出，文本按 1.4.3 的 4.5:1 判定，控件边界与焦点轮廓按 1.4.11 的 3:1 判定。

| 编号 | 前景 | 背景 | 对比度 | 阈值 | WCAG 条目 | 结论 |
|---|---|---|---|---|---|---|
| CR-01 | `--ink` `#16171B` | `--surface` `#FFFFFF` | 17.91:1 | 4.5:1 | 1.4.3 | 通过 |
| CR-02 | `--ink-2` `#3A3C43` | `--surface` `#FFFFFF` | 11.01:1 | 4.5:1 | 1.4.3 | 通过 |
| CR-03 | `--muted` `#686B73` | `--surface` `#FFFFFF` | 5.33:1 | 4.5:1 | 1.4.3 | 通过 |
| CR-04 | `--accent` `#3D3DE0` | `--surface` `#FFFFFF` | 7.14:1 | 4.5:1 | 1.4.3 | 通过 |
| CR-05 | `--danger` `#C43D49` | `--surface` `#FFFFFF` | 5.11:1 | 4.5:1 | 1.4.3 | 通过 |
| CR-06 | `--ink-2` `#3A3C43` | `--surface-2` `#F4F3EF` | 9.92:1 | 4.5:1 | 1.4.3 | 通过 |
| CR-07 | `--accent` `#3D3DE0` | `--accent-soft` `#EEEEFC` | 6.21:1 | 4.5:1 | 1.4.3 | 通过 |
| CR-08 | `--muted` `#686B73` | `--surface-2` `#F4F3EF` | 4.80:1 | 4.5:1 | 1.4.3 | 通过 |
| CR-09 | `--muted` `#686B73` | `--surface` `#FFFFFF` | 5.33:1 | 3:1 | 1.4.11 | 通过 |
| CR-10 | `--accent` `#3D3DE0` | `--surface` `#FFFFFF` | 7.14:1 | 3:1 | 1.4.11 | 通过 |

`--faint` `#9A9CA4` 与 `--surface` 的对比度为 2.74:1，低于 1.4.3 的 4.5:1，也低于 1.4.11 的 3:1，因此文件页不用它承载文字或图标；既有页脚汇总沿用原样式，属于既有壳，不在本次修改范围。

可访问性七项逐项结论与证据落点如下。未产出渲染证据的项标「待验证」，不写通过。

| 项 | WCAG 2.2 条目 | 结论 | 证据落点 |
|---|---|---|---|
| 键盘操作 | 2.1.1、2.1.2、2.4.3 | 设计已定义 Tab 序列与按键表，渲染证据待验证 | 待验证：实现后记录焦点序列到 `frontend/review/CHG-FILE-156/focus.md` |
| 焦点可见 | 2.4.7、2.4.11 | 设计值轮廓 2px、偏移 2px、对比 7.14:1 不低于 3:1；焦点被其它元素遮挡时可见面积不低于 90%，被遮挡部分不超过 10%；实际计算样式与遮挡实测待验证 | 待验证：1180 视口计算样式与截图；遮挡按 VR-66 测量，记录到 `frontend/review/CHG-FILE-156/focus-occlusion.md` |
| 可访问名称 | 4.1.2 | 设计已定义标签、筛选、按钮的名称；无障碍树待验证 | 待验证：无障碍树快照 |
| 对比度 | 1.4.3、1.4.11 | 10 组设计令牌计算全部达标，文本最低 4.80:1，非文本最低 5.33:1 | 已产出：`.tmp/CHG-FILE-156/design-selfcheck.log` 的对比度输出段落 |
| 错误识别 | 3.3.1、3.3.3 | 设计已定义原因、改法、`role="alert"` 与文字冗余；渲染待验证 | 待验证：错误态截图与读屏播报记录 |
| 减少动效 | 2.3.3 | 文件页不引入动画，骨架静态，减少动效偏好下时长为 0s；计算样式待验证 | 待验证：`prefers-reduced-motion` 计算样式 |
| 目标尺寸 | 2.5.8 | 状态块主按钮 88×44；筛选取 32 高、触控档 44 高；标签 32×32，触控档 44×44；低于 48dp 默认值的例外按「设计约束」的交互目标例外条处理 | 待验证：1180 与触控模拟下的实际可点范围测量 |

键盘与焦点顺序如下，实现与这张表逐条对应。

| 按键 | 焦点位置 | 预期行为 |
|---|---|---|
| Tab 与 Shift+Tab | 从右栏开始 | 依次经过四个竖条标签中可用的各项（任务标签在 0 任务时禁用，不进序列）、文件类型筛选、状态块主按钮；文件列表与文件行不进入序列 |
| Enter 与 Space | 标签或按钮 | 激活标签、触发重试、刷新或返回，并展开原生下拉 |
| 方向键 | 原生 `select` 上 | 由浏览器切换选项，变更后发起一次请求 |
| Esc | 抽屉档打开时 | 关闭抽屉，焦点回到触发抽屉的文件标签；宽档不改变文件页 |

请求开始、失败与恢复时的焦点规则：请求开始前若焦点在筛选上，先把焦点移到 `[data-file-page]`（`tabindex="-1"`）再禁用筛选，避免焦点落到 `body`；点击重试或刷新后按钮随状态块被骨架替换，焦点同样移到页面容器；请求完成不主动抢焦点，加载用 `role="status"` 播报 C-14，错误用 `role="alert"` 播报。焦点遮挡按 VR-66 测量：聚焦元素与外层滚动容器相交的可见面积不低于 90%，被遮挡部分不超过 10%，测量结果记入 A-19 的证据。

固定文案统一编号，实现与测试按编号引用。

| 编号 | 文案 | 使用位置 |
|---|---|---|
| C-01 | 文件 | 标签名与面板标题 |
| C-02 | 类型 | 筛选可见标签 |
| C-03 | 全部 | 筛选第一项 |
| C-04 | 产物 | 筛选第二项与徽标文字 |
| C-05 | 上传 | 筛选第三项与徽标文字 |
| C-06 | 工作区 | 筛选第四项与徽标文字 |
| C-07 | 共 {N} 个文件 | 面板头计数，仅 ready 且 N 大于 0；N 取本次响应的 `files.length` |
| C-08 | 暂无文件 | 首次为空的标题 |
| C-09 | 本会话还没有产物、上传或工作区文件。 | 首次为空的说明 |
| C-10 | 刷新列表 | 首次为空的主行动 |
| C-11 | 该类型下暂无文件 | 筛选为空的标题 |
| C-12 | 切换到「全部」可查看本会话的所有文件。 | 筛选为空的说明 |
| C-13 | 查看全部 | 筛选为空与 400 错误的主行动 |
| C-14 | 文件加载中… | 骨架容器的 `aria-label` |
| C-15 | 文件加载失败 | 可恢复错误与 400 错误的标题 |
| C-16 | 文件列表没有加载成功，请检查网络后重试。 | 首次失败的说明 |
| C-17 | 再次加载失败，请稍后重试。 | 重试后仍失败的说明 |
| C-18 | 重试 | 可恢复错误的主行动 |
| C-19 | 会话不存在 | 404 状态的标题 |
| C-20 | 该会话可能已被删除或归档，请返回主会话。 | 404 状态的说明 |
| C-21 | 返回主会话 | 404 状态的主行动 |
| C-22 | 筛选值无效，请选择「全部」后重试。 | 400 错误的说明 |

大小、时间与类型按固定规则格式化，四舍五入由 `toFixed(1)` 实现。

| 字段 | 输入条件 | 输出 | 容差 | 依据 |
|---|---|---|---|---|
| 大小 | 0 至 1023 字节 | 数值保留 1 位小数加 ` B`，例如 `512.0 B` | 0.1 | AC-FILE-001-02 |
| 大小 | 1024 字节至 1048575 字节 | 数值除以 1024 保留 1 位小数加 ` KB`，例如 `1.5 KB` | 0.1 | AC-FILE-001-02 |
| 大小 | 不小于 1048576 字节 | 数值除以 1048576 保留 1 位小数加 ` MB`，例如 `1.5 MB` | 0.1 | AC-FILE-001-02 |
| 时间 | `createdAt` 为大于 0 的毫秒时间戳 | 24 小时制 `HH:MM` | 0，同一分钟 | AC-FILE-001-02 |
| 时间 | `createdAt` 缺失或为 0 | 时间未知 | 0 | AC-FILE-001-02 |
| 类型 | `mime` 命中映射表 | PDF、Word、Excel、PPT、图片、文本、视频、音频之一 | 0 | AC-FILE-001-02 |
| 类型 | `mime` 非空但未命中 | 取 `/` 后子类型的大写前 8 个字符 | 0 | AC-FILE-001-02 |
| 类型 | `mime` 为空 | 未知类型 | 0 | AC-FILE-001-02 |

类型映射固定为：`application/pdf` 显示 PDF；`application/vnd.openxmlformats-officedocument.wordprocessingml.document` 显示 Word；`application/vnd.openxmlformats-officedocument.spreadsheetml.sheet` 显示 Excel；`application/vnd.openxmlformats-officedocument.presentationml.presentation` 显示 PPT；`image/` 前缀显示图片；`text/` 前缀显示文本；`video/` 前缀显示视频；`audio/` 前缀显示音频。

界面几何与视觉规则逐条如下，每条写选择器、属性、数值、单位、断点、采样点与容差七项；没有变化档的规则在断点列列出四档取值，375 不渲染的行单独注明。

| 编号 | 选择器 | 属性 | 数值 | 单位 | 断点 | 采样点 | 容差 |
|---|---|---|---|---|---|---|---|
| VR-01 | `button[data-tab="files"]` | width | 32 | px | 768、1180、1600；375 不渲染 | 1180 视口，DevTools 计算样式 | ±1px |
| VR-02 | `button[data-tab="files"]` | height | 32 | px | 768、1180、1600；375 不渲染 | 1180 视口，DevTools 计算样式 | ±1px |
| VR-03 | `button[data-tab="files"]` | font-size | 18 | px | 768、1180、1600；375 不渲染 | 1180 视口，DevTools 计算样式 | 0 |
| VR-04 | `button[data-tab="files"]` | color | `#686B73` | 色值 | 768、1180、1600；375 不渲染 | 1180 视口，计算样式取色 | 0 |
| VR-05 | `button[data-tab="files"][aria-current="page"]` | background-color | `#EEEEFC` | 色值 | 768、1180、1600；375 不渲染 | 1180 视口，选中态取色 | 0 |
| VR-06 | `button[data-tab="files"][aria-current="page"]` | color | `#3D3DE0` | 色值 | 768、1180、1600；375 不渲染 | 1180 视口，选中态取色 | 0 |
| VR-07 | `[data-file-count]` | color | `#686B73` | 色值 | 768、1180、1600；375 不渲染 | 1180 视口，面板头取色 | 0 |
| VR-08 | `[data-file-filter]` | gap | 4 | px | 768、1180、1600；375 不渲染 | 1180 视口，量标签与控件间距 | ±1px |
| VR-09 | `[data-file-filter]` | padding | `0 0 8px` | px | 768、1180、1600；375 不渲染 | 1180 视口，量筛选块底距 | ±1px |
| VR-10 | `[data-file-filter-label]` | font-size | 11 | px | 768、1180、1600；375 不渲染 | 1180 视口，计算样式 | 0 |
| VR-11 | `[data-file-filter-label]` | line-height | 1.4 | 倍 | 768、1180、1600；375 不渲染 | 1180 视口，计算样式 | ±0.05 倍 |
| VR-12 | `[data-file-filter-label]` | color | `#686B73` | 色值 | 768、1180、1600；375 不渲染 | 1180 视口，计算样式取色 | 0 |
| VR-13 | `select[data-file-kind]` | width | 100 | % | 768、1180、1600；375 不渲染 | 1180 视口，量控件宽 | 0 |
| VR-14 | `select[data-file-kind]` | min-height | 32 | px | 768、1180、1600；375 不渲染 | 1180 视口，量控件高 | ±1px |
| VR-15 | `select[data-file-kind]` | border | `1px solid #686B73` | px | 768、1180、1600；375 不渲染 | 1180 视口，计算样式 | 0 |
| VR-16 | `select[data-file-kind]` | border-radius | 6 | px | 768、1180、1600；375 不渲染 | 1180 视口，计算样式 | 0 |
| VR-17 | `select[data-file-kind]` | background-color | `#FFFFFF` | 色值 | 768、1180、1600；375 不渲染 | 1180 视口，计算样式 | 0 |
| VR-18 | `select[data-file-kind]` | color | `#16171B` | 色值 | 768、1180、1600；375 不渲染 | 1180 视口，计算样式 | 0 |
| VR-19 | `select[data-file-kind]` | font-size | 12 | px | 768、1180、1600；375 不渲染 | 1180 视口，计算样式 | 0 |
| VR-20 | `select[data-file-kind]:hover` | border-color | `#3D3DE0` | 色值 | 768、1180、1600；375 不渲染 | 1180 视口，悬停态取色 | 0 |
| VR-21 | `select[data-file-kind]:focus-visible` | outline | `2px solid #3D3DE0` | px | 768、1180、1600；375 不渲染 | 1180 视口，键盘聚焦后取值 | 0 |
| VR-22 | `select[data-file-kind]:focus-visible` | outline-offset | 2 | px | 768、1180、1600；375 不渲染 | 1180 视口，键盘聚焦后取值 | 0 |
| VR-23 | `select[data-file-kind]:disabled` | background-color | `#F4F3EF` | 色值 | 768、1180、1600；375 不渲染 | 1180 视口，加载态取色 | 0 |
| VR-24 | `select[data-file-kind]:disabled` | color | `#686B73` | 色值 | 768、1180、1600；375 不渲染 | 1180 视口，加载态取色 | 0 |
| VR-25 | `[data-file-row]` | min-height | 48 | px | 768、1180、1600；375 不渲染 | 1180 视口，量行高 | ±1px |
| VR-26 | `[data-file-row]` | padding | `8px 12px` | px | 768、1180、1600；375 不渲染 | 1180 视口，量行内边距 | ±1px |
| VR-27 | `[data-file-row]` | border-bottom | `1px solid #EFEDE8` | px | 768、1180、1600；375 不渲染 | 1180 视口，计算样式 | 0 |
| VR-28 | `[data-file-name]` | font-size | 13 | px | 768、1180、1600；375 不渲染 | 1180 视口，计算样式 | 0 |
| VR-29 | `[data-file-name]` | line-height | 1.4 | 倍 | 768、1180、1600；375 不渲染 | 1180 视口，计算样式 | ±0.05 倍 |
| VR-30 | `[data-file-name]` | color | `#16171B` | 色值 | 768、1180、1600；375 不渲染 | 1180 视口，计算样式 | 0 |
| VR-31 | `[data-file-name]` | overflow | hidden | 无单位 | 768、1180、1600；375 不渲染 | 1180 视口，计算样式 | 0 |
| VR-32 | `[data-file-name]` | white-space | nowrap | 无单位 | 768、1180、1600；375 不渲染 | 1180 视口，计算样式 | 0 |
| VR-33 | `[data-file-name]` | text-overflow | ellipsis | 无单位 | 768、1180、1600；375 不渲染 | 1180 视口，长文件名截图 | 0 |
| VR-34 | `[data-file-meta]` | font-size | 11 | px | 768、1180、1600；375 不渲染 | 1180 视口，计算样式 | 0 |
| VR-35 | `[data-file-meta]` | line-height | 1.4 | 倍 | 768、1180、1600；375 不渲染 | 1180 视口，计算样式 | ±0.05 倍 |
| VR-36 | `[data-file-meta]` | color | `#686B73` | 色值 | 768、1180、1600；375 不渲染 | 1180 视口，计算样式 | 0 |
| VR-37 | `[data-file-meta]` | gap | 6 | px | 768、1180、1600；375 不渲染 | 1180 视口，量徽标与字段间距 | ±1px |
| VR-38 | `[data-file-kind-badge]` | background-color | `#F4F3EF` | 色值 | 768、1180、1600；375 不渲染 | 1180 视口，计算样式 | 0 |
| VR-39 | `[data-file-kind-badge]` | color | `#686B73` | 色值 | 768、1180、1600；375 不渲染 | 1180 视口，计算样式 | 0 |
| VR-40 | `[data-file-state]` | padding | `24px 0` | px | 768、1180、1600；375 不渲染 | 1180 视口，量状态块上下内边距 | ±1px |
| VR-41 | `[data-file-state]` | gap | 8 | px | 768、1180、1600；375 不渲染 | 1180 视口，量标题、说明与按钮间距 | ±1px |
| VR-42 | `[data-file-state-title]` | font-size | 13 | px | 768、1180、1600；375 不渲染 | 1180 视口，计算样式 | 0 |
| VR-43 | `[data-file-state-title]` | color | `#16171B` | 色值 | 768、1180、1600；375 不渲染 | 1180 视口，计算样式 | 0 |
| VR-44 | `[data-file-state-desc]` | font-size | 12 | px | 768、1180、1600；375 不渲染 | 1180 视口，计算样式 | 0 |
| VR-45 | `[data-file-state-desc]` | line-height | 1.5 | 倍 | 768、1180、1600；375 不渲染 | 1180 视口，计算样式 | ±0.05 倍 |
| VR-46 | `[data-file-state-desc]` | color | `#686B73` | 色值 | 768、1180、1600；375 不渲染 | 1180 视口，计算样式 | 0 |
| VR-47 | `[data-file-action]` | min-width | 88 | px | 768、1180、1600；375 不渲染 | 1180 视口，量可点范围 | ±1px |
| VR-48 | `[data-file-action]` | min-height | 44 | px | 768、1180、1600；375 不渲染 | 1180 视口，量可点范围 | ±1px |
| VR-49 | `[data-file-action]` | border | `1px solid #3D3DE0` | px | 768、1180、1600；375 不渲染 | 1180 视口，计算样式 | 0 |
| VR-50 | `[data-file-action]` | border-radius | 6 | px | 768、1180、1600；375 不渲染 | 1180 视口，计算样式 | 0 |
| VR-51 | `[data-file-action]` | background-color | `#FFFFFF` | 色值 | 768、1180、1600；375 不渲染 | 1180 视口，计算样式 | 0 |
| VR-52 | `[data-file-action]` | color | `#3D3DE0` | 色值 | 768、1180、1600；375 不渲染 | 1180 视口，计算样式 | 0 |
| VR-53 | `[data-file-action]` | font-size | 12 | px | 768、1180、1600；375 不渲染 | 1180 视口，计算样式 | 0 |
| VR-54 | `[data-file-action]:hover` | background-color | `#EEEEFC` | 色值 | 768、1180、1600；375 不渲染 | 1180 视口，悬停态取色 | 0 |
| VR-55 | `[data-file-action]:active` | box-shadow | `inset 0 0 0 1px #3D3DE0` | px | 768、1180、1600；375 不渲染 | 1180 视口，按下态取值 | 0 |
| VR-56 | `[data-file-action]:focus-visible` | outline | `2px solid #3D3DE0` | px | 768、1180、1600；375 不渲染 | 1180 视口，键盘聚焦后取值 | 0 |
| VR-57 | `[data-file-action]:focus-visible` | outline-offset | 2 | px | 768、1180、1600；375 不渲染 | 1180 视口，键盘聚焦后取值 | 0 |
| VR-58 | `[data-file-skeleton-row]` | height | 50 | px | 768、1180、1600；375 不渲染 | 1180 视口，加载态量骨架高 | ±1px |
| VR-59 | `[data-file-skeleton-row]` | background-color | `#F4F3EF` | 色值 | 768、1180、1600；375 不渲染 | 1180 视口，加载态取色 | 0 |
| VR-60 | `[data-file-skeleton-row]` | border-radius | 4 | px | 768、1180、1600；375 不渲染 | 1180 视口，计算样式 | 0 |
| VR-61 | `[data-file-skeleton-row]` | border-bottom | `1px solid #EFEDE8` | px | 768、1180、1600；375 不渲染 | 1180 视口，加载态计算样式 | 0 |
| VR-62 | `[data-file-page]` | animation-duration | 0 | 秒 | 1180、1600；768 同值；375 不渲染 | 1180 视口，开启减少动效后取计算样式 | 0 |
| VR-63 | `select[data-file-kind]` | min-height | 44 | px | 1180、1600；768 同值；375 不渲染（仅 `pointer: coarse`） | 触控模拟下量控件高 | ±1px |
| VR-64 | `button[data-tab="files"]` | width | 44 | px | 1180、1600；768 同值；375 不渲染（仅 `pointer: coarse`） | 触控模拟下量按钮宽 | ±1px |
| VR-65 | `button[data-tab="files"]` | height | 44 | px | 1180、1600；768 同值；375 不渲染（仅 `pointer: coarse`） | 触控模拟下量按钮高 | ±1px |
| VR-66 | `[data-file-page]` | 焦点可见面积比例 | 90 | % | 768、1180、1600；375 不渲染 | 1180 视口，Tab 到筛选与状态块主按钮后量元素矩形与外层滚动容器的未遮挡面积 | 0 |

### 设计约束

- 右栏壳由 `FP-F01-008` 与 `FP-F01-009` 定下：竖条 40 加面板 280，整栏 320；文件页不新增路由、不改整栏宽度、不新增断点档位。760 至 1023 的抽屉形态、小于 760 整栏不渲染都沿用既有壳。
- 组件体系只允许组合已登记组件与本次登记的八个组件；不引入第三方 UI 库，不改 `.insp-foot` 的既有汇总内容。
- 令牌只引用 `tokens.css` 现有变量，不改 `tokens.css`；文件页不使用 `--faint` 承载文字或图标，`--faint` 只在既有页脚保留。
- 四个竖条标签的图标色统一从 `--faint` 改为 `--muted`，这是对既有三标签的可见变化，需要重采 1180 与 1600 两档右栏截图，1280 条件档按同宽复测，375 档不渲染；变化需用户确认后再进实现。
- 交互目标例外：右栏是密集面板，桌面控件沿用既有 32、主按钮取 44，低于 48dp（48×48 CSS px）的默认值；这一例外来自 F01 右栏壳的既有几何。确认人为用户，在视觉确认时批准；落地位置为本 spec「令牌与可访问性」的目标尺寸行与本条，以及回写后 `specs/contract/design/F04-文件与交付物/FP-F04-001.md` 的「设计约束」一节；未批准前按待验证处理。
- 排版用倍数行高与 `min-height` 容器，不固定行高，保证文本放大 200% 时向下生长、不裁切、不出现横向滚动。
- 文件页不新增过渡与动效；若实现为悬停加过渡，沿用 `DESIGN.md` 第 6 节的 120ms，并在减少动效偏好下置 0 秒。
- 兼容要求：既有三标签的顺序、尺寸、间距、图标字形、页脚与其它页面不变；本次新增的 `data-*` 属性不与既有属性重名。
- 非目标：预览、下载、上传、删除、重命名、文件名还原与文件生成不做；这些由 `FP-F04-002`、`FP-F04-004`、`FP-F04-006` 承担。

## 二、设计点与页面、交互说明

### 设计点承接表

| 需求点编号 | 设计点 | 页面或组件 | 交互说明 | 依赖 |
|---|---|---|---|---|
| `REQ-F04-001` | DP-FILE-01 入口与条数 | `COMP-F04-001`、`COMP-F04-002`、`COMP-F04-004` | 对应 AC-FILE-001-01；竖条第 4 项「文件」，点击进入面板；就绪后 `[data-file-row]` 数量等于响应 `files.length` 并等于接口 `total`，不分组、不重排，两者不一致按接口缺陷处理 | 右栏壳 `FP-F01-009` 与既有聚合接口 |
| `REQ-F04-001` | DP-FILE-02 行字段与格式化 | `COMP-F04-005` | 对应 AC-FILE-001-02；两行式只读行，第一行文件名，第二行依次为类别徽标、大小、类型与时间；大小与时间按格式化表渲染 | 接口九字段中的 `id`、`kind`、`name`、`mime`、`size`、`createdAt` 六个被界面消费 |
| `REQ-F04-001` | DP-FILE-03 空态 | `COMP-F04-006`、`COMP-F04-007` | 对应 AC-FILE-001-03；`total` 为 0 且筛选为「全部」时渲染首次为空，行数 0，不渲染非 0 总数；主行动「刷新列表」重新请求 | 接口 `total` 与 `files` |
| `REQ-F04-001` | DP-FILE-04 加载失败与重试 | `COMP-F04-006`、`COMP-F04-007`、`COMP-F04-008` | 对应 AC-FILE-001-04；HTTP 500、网络失败与 10 秒超时进入可恢复错误，行数 0，筛选禁用；点「重试」请求计数加 1，由 1 变 2 | 错误码到页面状态的映射 |
| `REQ-F04-001` | DP-FILE-05 类型筛选与非法 kind | `COMP-F04-003` | 对应 AC-FILE-001-05；下拉只有「全部」与三个合法 `kind`，界面无法产生非法值；接口 400 按固定文案处理，不展示服务端原文 | 接口 400 与固定文案 |
| `REQ-F04-001` | DP-FILE-06 会话不存在 | `COMP-F04-006`、`COMP-F04-007` | 对应 AC-FILE-001-06；404 渲染标题「会话不存在」、说明与「返回主会话」，不渲染空态，行数 0 | 接口 404 与文案 |

### 交给架构的输入

- `frontend.md`：组件树与编号 `COMP-F04-001` 至 `COMP-F04-008`；本 spec 视觉规则表的选择器列作为 `data-*` 契约；八态矩阵、E-01 至 E-20 状态转移与 A-01 至 A-19 断言；C-01 至 C-22 固定文案；大小、时间与类型格式化表；键盘表、焦点顺序与 `aria-*` 契约；四档断点与抽屉行为；竖条标签集合增加第 4 项 `files`，既有三项不变；`manifest.json` 需登记文件页容器、文件列表、文件行、状态块与骨架五个新条目，并给 `RightPanel` 增加 `files` 变体。
- `backend.md`：不新增接口，沿用既有 `GET /api/sessions/{id}/files`；前端按 400、404、500 与网络失败分流；`kind` 只发送 `artifact`、`upload`、`workspace` 三个值或不发送。工作区类是否返回数据取决于既有聚合口径，设计按接口返回渲染，不补造样例。
- `tech.md`：不新增路由与缓存层；每次进入标签重新请求；用请求序号丢弃过期响应；10 秒超时由请求层提供；不改既有令牌文件。
- `test.md`：AC-FILE-001-01 至 06 与 A-01 至 A-18 的对应关系、选择器、固定文案与格式化样例；请求计数用例按 A-07 采集网络日志。

## 三、回写长期 spec 方案

### 回写目标章节

- 新建 `specs/contract/design/F04-文件与交付物/FP-F04-001.md`，按 `docs/framework/templates/long-term/FP-design.md` 的章节写本次结论：设计目标、页面与流程、组件与状态（`COMP-F04-001` 至 `COMP-F04-008`、八态摘要、E 与 A 的关键条目）、令牌与可访问性（25 个沿用令牌、七项结论）、设计约束与界面几何摘要，来源写 `CHG-FILE-156`。
- 改 `specs/contract/design/F04-文件与交付物/INDEX.md`：功能点清单第 `FP-F04-001` 行由 N/A 改为指向 `FP-F04-001.md`；版本由 `v1.0` 改为 `v1.1`，最近变更号写 `CHG-FILE-156`，更新时间写回写当天；变更历史追加一行。
- 改设计角色树入口 `specs/contract/design/INDEX.md`：分类清单 `F04` 行的说明由「6 个功能点，全部 N/A」改为「6 个功能点，1 个有设计材料（`FP-F04-001`），其余 N/A」；版本 `v1.0` 改为 `v1.1`，最近变更号与更新时间同步，变更历史追加一行。
- 改 `specs/contract/design/F01-会话与消息/INDEX.md`：`FP-F01-009` 概要中的「三标签」改为「四标签（概览、任务、交付物、文件）」，并注明文件标签设计见 F04 的 `FP-F04-001`；版本 `v1.0` 改为 `v1.1`，变更历史追加一行。只改这一句与版本记录，其余 F01 内容保持原样。

### 待验证的设计决策

下列五条在设计阶段没有被实现或视觉走查确认，逐条写明验证方式、确认人与落地位置；确认后删掉对应行，不在 spec 里留开放问题。

- 右栏四标签图标色由 `--faint` 改为 `--muted` 的观感影响。验证方式为实现后 1180 与 1600 两档截图对比；确认人为用户；落地位置为本 spec「令牌与可访问性」的 CR-09 行与「设计约束」第 4 条，回写后落到 `specs/contract/design/F04-文件与交付物/FP-F04-001.md` 的「令牌与可访问性」一节；影响是既有三标签的视觉基线需要重采。
- 状态块主按钮 44 高在 280 宽面板中的密度。验证方式为样张走查；确认人为用户；落地位置为本 spec 的八态矩阵 `COMP-F04-007` 行、VR-48 与「设计约束」的交互目标例外条，回写后落到 `FP-F04-001.md` 的「设计约束」一节；影响是若用户偏好更紧凑，只改按钮高度，不动其它几何。
- 10 秒超时阈值是否合适。验证方式为实现后慢网仿真与本地实测；确认人为架构 owner，在 `tech.md` 的请求层一节写定并复核；落地位置为 `tech.md` 请求层一节、本 spec 的 E-20、C-16 与「空态、加载、错误与权限」的可恢复错误行；影响是超时文案与重试时机的用户体验。
- 首次为空的主行动选「刷新列表」是否比「去对话」更符合预期。验证方式为用户走查确认；确认人为用户；落地位置为本 spec 的 C-10、E-13 与「空态、加载、错误与权限」的首次为空行，回写后落到 `FP-F04-001.md` 的「页面与流程」一节；影响是 C-10 的文案与行为。
- 行元信息使用 `--muted` 而不是既有交付物行的 `--faint`。验证方式为 1180 与 1600 两档截图对比；确认人为用户；落地位置为本 spec 的 VR-36、VR-39 与「令牌与可访问性」的 CR-09 行，回写后落到 `FP-F04-001.md` 的「组件与状态」一节；影响是右栏内两种文件行风格略有差异，但满足 1.4.3。

### 回写验收

- 核对 `FP-F04-001.md` 的组件编号 `COMP-F04-001` 至 `COMP-F04-008`、E-01 至 E-20、A-01 至 A-19、C-01 至 C-22 与本 spec 一致，六条 AC 全部覆盖。
- 核对 `F04` 分类 INDEX 与入口 INDEX 的版本、最近变更号、更新时间、变更历史四处一致，版本按次版本位加一。
- 核对 `F01` 分类 INDEX 只改 `FP-F01-009` 的标签数量表述与版本记录，未覆盖的 F01 条目保持原样。
- 证据位置为回写后的 `specs/contract/design/F04-文件与交付物/FP-F04-001.md`、同目录 `INDEX.md`、`specs/contract/design/INDEX.md` 与 `specs/contract/design/F01-会话与消息/INDEX.md`；阶段三由设计自证，验收复核。

## 自证

结构核对与对比度计算各用一段内联命令执行，命令原文即下面两段代码，两段都不落脚本文件。工作目录为 `E:\dsh_home\workspaces\agent`，两段命令的完整输出与退出码写入同一份日志 `.tmp/CHG-FILE-156/design-selfcheck.log`（UTF-8 无 BOM、LF 换行）。

结构核对命令原文（在 PowerShell 会话中直接粘贴执行即可复跑；本次自证把同一段文本编码为 UTF-16LE 后经 `powershell -NoProfile -EncodedCommand` 运行，避免中文经管道传递时被按本地代码页解码）：

```powershell
$ErrorActionPreference = 'Stop'
$root = 'E:\dsh_home\workspaces\agent'
$design = Join-Path $root 'specs\changes\CHG-FILE-156\design.md'
$product = Join-Path $root 'specs\changes\CHG-FILE-156\product.md'
$tokens = Join-Path $root 'frontend\src\styles\tokens.css'
$changeDir = Join-Path $root 'specs\changes\CHG-FILE-156'
$tmpDir = Join-Path $root '.tmp\CHG-FILE-156'
$bytes = [System.IO.File]::ReadAllBytes($design)
$hasBom = ($bytes.Length -ge 3 -and $bytes[0] -eq 239 -and $bytes[1] -eq 187 -and $bytes[2] -eq 191)
$text = [System.Text.Encoding]::UTF8.GetString($bytes)
$hasCr = $text.Contains([string][char]13)
$lines = $text -split "`n"
$pass = 0
$fails = New-Object 'System.Collections.Generic.List[string]'
function Report([string]$name, [bool]$ok, [string]$detail) {
  if ($ok) { Write-Output ("PASS  {0}  {1}" -f $name, $detail); $script:pass++ }
  else { Write-Output ("FAIL  {0}  {1}" -f $name, $detail); $script:fails.Add($name + '：' + $detail) }
}
function Rows([string]$header) {
  $start = -1
  for ($i = 0; $i -lt $lines.Count; $i++) { if ($lines[$i].Trim() -eq $header) { $start = $i; break } }
  if ($start -lt 0) { return ,@() }
  $rows = @()
  for ($j = $start + 2; $j -lt $lines.Count; $j++) {
    $l = $lines[$j]
    if (-not $l.TrimStart().StartsWith('|')) { break }
    if ($l -match '^\|[\s\-:|]+\|$') { continue }
    $rows += $l
  }
  return ,$rows
}
function Cells([string]$row) {
  $t = $row.Trim()
  if ($t.StartsWith('|')) { $t = $t.Substring(1) }
  if ($t.EndsWith('|')) { $t = $t.Substring(0, $t.Length - 1) }
  return ,($t -split '\|')
}
function Cell([string]$c) { return $c.Trim().Trim([char]96).Trim() }

$head = ($lines | Select-Object -First 12) -join "`n"
$prodSha = (Get-FileHash -Algorithm SHA256 -LiteralPath $product).Hash
$fieldOk = ($head -match '\| 变更号 \| `CHG-FILE-156` \|') -and ($head -match '\| 文件类型 \| `design` \|') -and ($head -match '\| owner 角色 \| 设计 \|') -and ($head -match '\| 输入文件 \|.*product\.md.*\|') -and ($head -match '\| 更新时间 \| `2026-12-11` \|')
$shaOk = ($head -match '(?m)^\| 产品 spec SHA256 \| `[0-9A-F]{64}` \|') -and $head.Contains($prodSha)
Report '首部五字段与 product.md SHA256' ($fieldOk -and $shaOk) ("SHA256=" + $prodSha)

$expectedHeadings = @('# 变更设计 spec · CHG-FILE-156','## 一、总体方案','### 设计依据','### 设计目标与原则','### 页面与流程','### 组件与状态','### 空态、加载、错误与权限','### 令牌与可访问性','### 设计约束','## 二、设计点与页面、交互说明','### 设计点承接表','### 交给架构的输入','## 三、回写长期 spec 方案','### 回写目标章节','### 待验证的设计决策','### 回写验收','## 自证')
$actualHeadings = @(); $inFence = $false
foreach ($l in $lines) { if ($l.TrimStart().StartsWith('```')) { $inFence = -not $inFence; continue }; if ($inFence) { continue }; if ($l -match '^#{1,6}\s') { $actualHeadings += $l.Trim() } }
Report '章节与子节顺序' (($actualHeadings -join '|') -eq ($expectedHeadings -join '|')) ("{0} 个标题" -f $actualHeadings.Count)

$compRows = Rows '| 编号 | 组件 | 选型 | 位置与职责 |'
$compIds = @(); $compOk = ($compRows.Count -eq 8)
foreach ($r in $compRows) { $c = Cells $r; if ($c.Count -ne 4) { $compOk = $false; continue }; $compIds += (Cell $c[0]); if ((Cell $c[2]).Length -eq 0 -or (Cell $c[3]).Length -eq 0) { $compOk = $false } }
$expectedComp = @(); for ($n = 1; $n -le 8; $n++) { $expectedComp += ('COMP-F04-{0:D3}' -f $n) }
if (($compIds -join ',') -ne ($expectedComp -join ',')) { $compOk = $false }
$mRows = Rows '| 组件 | 默认 | 悬停 | 聚焦 | 按下 | 禁用 | 加载 | 空 | 错误 |'
$matrixOk = ($mRows.Count -eq 8)
foreach ($r in $mRows) { $c = Cells $r; if ($c.Count -ne 9) { $matrixOk = $false; continue }; foreach ($x in $c) { if ($x.Trim().Length -eq 0) { $matrixOk = $false } } }
Report '组件与八态矩阵' ($compOk -and $matrixOk) ("{0} 个组件，{1} 行状态" -f $compRows.Count, $mRows.Count)

$vrRows = Rows '| 编号 | 选择器 | 属性 | 数值 | 单位 | 断点 | 采样点 | 容差 |'
$vrOk = ($vrRows.Count -eq 66); $vrIds = @()
foreach ($r in $vrRows) {
  $c = Cells $r
  if ($c.Count -ne 8) { $vrOk = $false; continue }
  $vrIds += (Cell $c[0])
  $sel = Cell $c[1]
  if ($sel -match '[\u4e00-\u9fff]') { $vrOk = $false }
  if ($sel -notmatch '^[.#\[:A-Za-z]') { $vrOk = $false }
  if ((Cell $c[5]) -notmatch '(375|768|1180|1600)') { $vrOk = $false }
  if ((Cell $c[3]).Length -eq 0 -or (Cell $c[4]).Length -eq 0) { $vrOk = $false }
  if ((Cell $c[6]).Length -eq 0 -or (Cell $c[7]).Length -eq 0) { $vrOk = $false }
}
$expectedVr = @(); for ($n = 1; $n -le 66; $n++) { $expectedVr += ('VR-{0:D2}' -f $n) }
if (($vrIds -join ',') -ne ($expectedVr -join ',')) { $vrOk = $false }
Report '视觉规则表与断点列' $vrOk ("{0} 行，七项字段齐全" -f $vrRows.Count)

$tokenRows = Rows '| 令牌名 | $type | $value | 使用位置 | 说明 |'
$tokenText = [System.IO.File]::ReadAllText($tokens)
$tmap = @{}
foreach ($m in [regex]::Matches($tokenText, '--([a-z0-9-]+)\s*:\s*([^;]+);')) { $tmap[$m.Groups[1].Value] = $m.Groups[2].Value.Trim() }
$tokenOk = ($tokenRows.Count -eq 25)
foreach ($r in $tokenRows) { $c = Cells $r; if ($c.Count -ne 5) { $tokenOk = $false; continue }; $name = (Cell $c[0]) -replace '^--',''; if ((Cell $c[1]) -notin @('color','dimension','number')) { $tokenOk = $false }; if (-not $tmap.ContainsKey($name)) { $tokenOk = $false; continue }; if ($tmap[$name] -ne (Cell $c[2])) { $tokenOk = $false } }
Report '令牌镜像与 tokens.css 同值' $tokenOk ("{0} 项" -f $tokenRows.Count)

$copyRows = Rows '| 编号 | 文案 | 使用位置 |'
$copyIds = @(); $copyOk = ($copyRows.Count -eq 22)
foreach ($r in $copyRows) { $c = Cells $r; if ($c.Count -ne 3) { $copyOk = $false; continue }; $copyIds += (Cell $c[0]); if ((Cell $c[1]).Length -eq 0 -or (Cell $c[2]).Length -eq 0) { $copyOk = $false } }
$expectedCopy = @(); for ($n = 1; $n -le 22; $n++) { $expectedCopy += ('C-{0:D2}' -f $n) }
if (($copyIds -join ',') -ne ($expectedCopy -join ',')) { $copyOk = $false }
Report '固定文案' $copyOk ("{0} 条" -f $copyRows.Count)

$dpRows = Rows '| 需求点编号 | 设计点 | 页面或组件 | 交互说明 | 依赖 |'
$acOk = ($dpRows.Count -eq 6)
foreach ($n in 1..6) { if ($text -notmatch ('AC-FILE-001-0' + $n)) { $acOk = $false } }
Report '六条验收标准承接' $acOk ("{0} 个设计点" -f $dpRows.Count)

$eRows = Rows '| 编号 | 事件 | 前置状态 | 目标状态 | 副作用与断言 |'
$eIds = @(); $eOk = ($eRows.Count -eq 20)
foreach ($r in $eRows) { $c = Cells $r; if ($c.Count -ne 5) { $eOk = $false; continue }; $eIds += (Cell $c[0]) }
$expectedE = @(); for ($n = 1; $n -le 20; $n++) { $expectedE += ('E-{0:D2}' -f $n) }
if (($eIds -join ',') -ne ($expectedE -join ',')) { $eOk = $false }
Report '状态转移' $eOk ("{0} 条" -f $eRows.Count)

$aRows = Rows '| 编号 | 断言 | 对应验收标准 |'
$aIds = @(); $aOk = ($aRows.Count -eq 19)
foreach ($r in $aRows) { $c = Cells $r; if ($c.Count -ne 3) { $aOk = $false; continue }; $aIds += (Cell $c[0]); if ((Cell $c[1]).Length -eq 0 -or (Cell $c[2]).Length -eq 0) { $aOk = $false } }
$expectedA = @(); for ($n = 1; $n -le 19; $n++) { $expectedA += ('A-{0:D2}' -f $n) }
if (($aIds -join ',') -ne ($expectedA -join ',')) { $aOk = $false }
Report '验收断言' $aOk ("{0} 条" -f $aRows.Count)

$accRows = Rows '| 项 | WCAG 2.2 条目 | 结论 | 证据落点 |'
$accNames = @('键盘操作','焦点可见','可访问名称','对比度','错误识别','减少动效','目标尺寸')
$accOk = ($accRows.Count -eq 7); $accMap = @{}
foreach ($r in $accRows) { $c = Cells $r; if ($c.Count -ne 4) { $accOk = $false; continue }; $accMap[(Cell $c[0])] = $r }
if ((($accMap.Keys | Sort-Object) -join ',') -ne (($accNames | Sort-Object) -join ',')) { $accOk = $false }
foreach ($w in @('1.4.3','1.4.11','2.5.8','2.4.11')) { if ($text -notmatch [regex]::Escape($w)) { $accOk = $false } }
$focusRow = [string]$accMap['焦点可见']
if ($focusRow -notmatch '2\.4\.11' -or $focusRow -notmatch '90%' -or $focusRow -notmatch '2px' -or $focusRow -notmatch '3:1') { $accOk = $false }
$sizeRow = [string]$accMap['目标尺寸']
if ($sizeRow -notmatch '88×44' -or $sizeRow -notmatch '44×44' -or $sizeRow -notmatch '32×32') { $accOk = $false }
$ctRow = [string]$accMap['对比度']
if ($ctRow -notmatch '4\.80:1' -or $ctRow -notmatch '5\.33:1') { $accOk = $false }
if ($text -notmatch '待验证') { $accOk = $false }
Report '可访问性七项与四项数值' $accOk ("{0} 项" -f $accRows.Count)

$specialOk = ($text -match '权限') -and ($text -match '不涉及') -and ($text -match '返回主会话') -and ($text -match 'N/A') -and ($text -match 'token-change\.md') -and ($text -match '会话不存在')
Report '权限与 404 返回入口与令牌结论' $specialOk '权限不涉及、返回主会话、令牌 N/A 均在'

$dStart = -1; $dEnd = -1
for ($i = 0; $i -lt $lines.Count; $i++) { if ($lines[$i].Trim() -eq '### 待验证的设计决策') { $dStart = $i }; if ($dStart -ge 0 -and $i -gt $dStart -and $lines[$i].Trim() -eq '### 回写验收') { $dEnd = $i; break } }
$decisionOk = ($dStart -ge 0 -and $dEnd -gt $dStart); $decisionCount = 0
if ($decisionOk) { for ($i = $dStart + 1; $i -lt $dEnd; $i++) { $l = $lines[$i]; if (-not $l.TrimStart().StartsWith('- ')) { continue }; $decisionCount++; if ($l -notmatch '验证方式' -or $l -notmatch '确认人' -or $l -notmatch '落地位置') { $decisionOk = $false } } }
if ($decisionCount -ne 5) { $decisionOk = $false }
$excLine = ($lines | Where-Object { $_.TrimStart().StartsWith('- 交互目标例外') } | Select-Object -First 1)
$exceptionOk = ($null -ne $excLine) -and ($excLine -match '确认人') -and ($excLine -match '落地位置') -and ($excLine -match '48') -and ($excLine -match '44') -and ($excLine -match '32')
Report '待验证决策与 48dp 例外的确认人与落地位置' ($decisionOk -and $exceptionOk) ("{0} 条待验证决策" -f $decisionCount)

$selfIdx = -1
for ($i = 0; $i -lt $lines.Count; $i++) { if ($lines[$i].Trim() -eq '## 自证') { $selfIdx = $i; break } }
$self = ''
if ($selfIdx -ge 0) { $self = ($lines[$selfIdx..($lines.Count - 1)]) -join "`n" }
$forbidden = ('\.out' + '/evidence')
$selfOk = ($selfIdx -ge 0) -and ($self -match 'design-selfcheck\.log') -and ($self -match '退出码 0') -and ($self -match 'PASS') -and ($self -match '结构核对') -and ($self -match '对比度计算')
if ($text -match $forbidden) { $selfOk = $false }
if ($hasBom -or $hasCr) { $selfOk = $false }
Report '自证落点与编码' $selfOk '命令、输出摘要、退出码、日志落点齐，UTF-8 无 BOM、LF'

$changeFiles = @(Get-ChildItem -LiteralPath $changeDir -File | ForEach-Object { $_.Name })
$expectedFiles = @('design.md','product.md','requirement.md')
$filesOk = (($changeFiles | Sort-Object) -join ',') -eq (($expectedFiles | Sort-Object) -join ',')
$subDirs = @(Get-ChildItem -LiteralPath $changeDir -Directory)
$tmpFiles = @(Get-ChildItem -LiteralPath $tmpDir -File -ErrorAction SilentlyContinue | ForEach-Object { $_.Name })
$allowedTmp = @('design-selfcheck.log','product-selfcheck.log')
$tmpOk = @($tmpFiles | Where-Object { $allowedTmp -notcontains $_ }).Count -eq 0
$tmpDirs = @(Get-ChildItem -LiteralPath $tmpDir -Directory -ErrorAction SilentlyContinue).Count
Report '变更目录与 .tmp 白名单' ($filesOk -and $subDirs.Count -eq 0 -and $tmpOk -and $tmpDirs -eq 0) ("变更目录=" + ($changeFiles -join ',') + "；.tmp=" + ($tmpFiles -join ','))

Write-Output ''
if ($fails.Count -gt 0) { foreach ($f in $fails) { Write-Output ('FAIL  ' + $f) }; Write-Output ("RESULT FAIL {0}/14 checks" -f $pass); exit 1 }
Write-Output ("RESULT PASS {0}/14 checks" -f $pass)
exit 0
```

本次实际输出摘要：14 项逐条为 PASS，无 FAIL 行，末行 `RESULT PASS 14/14 checks`；退出码 0。核对覆盖首部五字段与 `product.md` 的 SHA256 实测比对、章节顺序、组件与八态矩阵、视觉规则 66 行的七项字段、令牌镜像 25 项、固定文案 22 条、六条 AC 承接、状态转移 20 条、断言 19 条、可访问性七项与四项数值、待验证决策的确认人与落地位置、变更目录与 `.tmp` 白名单、UTF-8 无 BOM 与 LF 换行。

对比度计算命令原文（与结构核对同样方式运行；PATH 中没有 node，使用本机内置 node）：

```powershell
& 'E:\dsh_home\dsh-runtimes\dsh-primary-runtime\dependencies\node\bin\node.exe' -e "const pairs=[['CR-01','#16171B','#FFFFFF',4.5,'1.4.3'],['CR-02','#3A3C43','#FFFFFF',4.5,'1.4.3'],['CR-03','#686B73','#FFFFFF',4.5,'1.4.3'],['CR-04','#3D3DE0','#FFFFFF',4.5,'1.4.3'],['CR-05','#C43D49','#FFFFFF',4.5,'1.4.3'],['CR-06','#3A3C43','#F4F3EF',4.5,'1.4.3'],['CR-07','#3D3DE0','#EEEEFC',4.5,'1.4.3'],['CR-08','#686B73','#F4F3EF',4.5,'1.4.3'],['CR-09','#686B73','#FFFFFF',3,'1.4.11'],['CR-10','#3D3DE0','#FFFFFF',3,'1.4.11']];const ch=v=>{const c=v/255;return c<=0.04045?c/12.92:Math.pow((c+0.055)/1.055,2.4)};const L=h=>{const n=parseInt(h.slice(1),16);return 0.2126*ch((n>>16)&255)+0.7152*ch((n>>8)&255)+0.0722*ch(n&255)};let f=0,tm=null,nm=null;for(const [id,fg,bg,th,w] of pairs){const a=L(fg),b=L(bg);const r=(Math.max(a,b)+0.05)/(Math.min(a,b)+0.05);const ok=r>=th;if(!ok)f++;if(w==='1.4.3'){if(!tm||r<tm.r)tm={id,r}}else if(!nm||r<nm.r)nm={id,r};console.log(id+' '+r.toFixed(2)+':1 >= '+th+' '+w+' '+(ok?'PASS':'FAIL'))}const fl=(Math.max(L('#9A9CA4'),L('#FFFFFF'))+0.05)/(Math.min(L('#9A9CA4'),L('#FFFFFF'))+0.05);console.log('INFO faint/surface = '+fl.toFixed(2)+':1');console.log('min text '+tm.r.toFixed(2)+':1 ('+tm.id+')，min non-text '+nm.r.toFixed(2)+':1 ('+nm.id+')');if(f>0){console.log('FAIL '+f+'/'+pairs.length+' pairs');process.exit(1)}console.log('PASS '+pairs.length+'/'+pairs.length+' pairs');process.exit(0)"
```

本次实际输出摘要：`CR-01` 至 `CR-10` 十组逐行 PASS，末行 `PASS 10/10 pairs`，最低文本对比 4.80:1（CR-08），最低非文本对比 5.33:1（CR-09），`--faint` 与白底 2.74:1；退出码 0。

五步自证记录：本次识别的命令为上面两段；两段都真跑过；完整输出已读，均为全过；断言逐条核对为结构 14 条与对比度 10 组全部满足；证据落在 `.tmp/CHG-FILE-156/design-selfcheck.log`，日志由本次运行写入，UTF-8 无 BOM、LF 换行。
