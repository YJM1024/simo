# 变更设计 spec · CHG-FILE-157

| 字段 | 取值 |
|---|---|
| 变更号 | `CHG-FILE-157` |
| 文件类型 | `design` |
| owner 角色 | 设计 |
| 输入文件 | `specs/changes/CHG-FILE-157/product.md`（SHA256 `7E26DB067F2BCAC560103ED5874AA2ECE6246352B70463F4938A61141520089A`）、设计角色树入口 `specs/contract/design/INDEX.md`、分类 `specs/contract/design/F04-文件与交付物/INDEX.md` 与 `specs/contract/design/F01-会话与消息/INDEX.md`、变更设计模板 `docs/framework/templates/change/design.md`、工程细则 `docs/framework/domains/product-design.md`、条件附件模板 `docs/framework/templates/engineering/token-change.md`、令牌源 `frontend/src/styles/tokens.css`、风格基线 `DESIGN.md` |
| 更新时间 | `2026-12-11` |

## 一、总体方案

### 设计依据

- 本次设计依据产品 spec 的需求点 `REQ-F04-001` 与六条验收标准 `AC-FILE-001-01` 至 `AC-FILE-001-06`，来源为 `specs/changes/CHG-FILE-157/product.md` 第二节。
- 产品定的入口结论是「固定在会话右栏『文件』标签」，列表行数与接口 `total` 相等，来源为 `product.md` 第一节「约束与依赖」与 `AC-FILE-001-01`。
- 沿用的长期设计结论是 `FP-F01-008` 的右栏 40 宽图标条加 280 内容区，以及 `FP-F01-009` 的右栏三标签共用 280 加 40 壳与四档断点，来源为 `specs/contract/design/F01-会话与消息/INDEX.md`。
- F04 分类在设计角色树里全部登记为 `N/A：无现有设计材料，批准人：用户`，本次是 `FP-F04-001` 的第一份设计材料，来源为 `specs/contract/design/F04-文件与交付物/INDEX.md`。
- 视觉基线取 `DESIGN.md` v2 的第 2 节色板、第 3 节字体、第 4 节布局、第 5 节组件规格与第 6 节动效；令牌唯一来源是 `frontend/src/styles/tokens.css`，其中 `--rail` 在 L87 定义 300px、在 L175 覆盖为 320px，本文取最终值 320px。
- 产品 spec 的「待确认」为空，本次没有需要设计代补的开放项，来源为 `product.md` 第一节「待确认」。

### 设计目标与原则

- 目标一：用户在会话右栏点开「文件」标签后能一次看到该会话的全部文件，列表行数等于接口 `total`，对应 `AC-FILE-001-01`。
- 目标二：每行固定展示文件名、类型、大小与时间四项，大小按 B、KB、MB 格式化并保留 1 位小数，时间按本地时间 `YYYY-MM-DD HH:mm` 输出，对应 `AC-FILE-001-02`。
- 目标三：空、加载、可重试错误、会话不存在与非法参数五种结果各有互斥的界面出口，对应 `AC-FILE-001-03` 至 `AC-FILE-001-06`。
- 目标四：类型下拉只提供三个合法 `kind` 与「全部」，界面上无法产生 `docx` 等未支持值，对应 `AC-FILE-001-05`。
- 原则一：文件页是只读列表，不提供上传、预览、下载、排序与分页控件，响应产品 spec 的非目标。
- 原则二：复用右栏壳与既有组件，只新增变体，不新建底层组件、不新增设计令牌、不新增路由。
- 原则三：同一时刻面板只呈现一种页面状态，三种错误按 HTTP 结果分型，正常态与错误态不叠加。
- 原则四：每次进入文件页都把筛选重置为「全部」并重新请求，使「行数等于 total」在任何一次入口都可复现，筛选只在本次打开期间有效。

### 页面与流程

- 页面是会话页右栏的第 4 个标签「文件」对应的文件页，不新增路由；前三项「概览」「任务」「交付物」的顺序与行为不变。
- 入口是右栏竖条的第 4 个图标按钮，可访问名称「文件」，角色 `tab`，与面板通过 `aria-controls` 与 `aria-labelledby` 关联。
- 文件页在 1180 与 1600 档是右栏内联面板，宽 280；在 768 档是右偏移 40 的覆盖抽屉，宽 280，带遮罩；在 375 档右栏整体不渲染，因此没有入口。
- 断点口径如下，宽度取 CSS 像素，400 至 767 归入 375 档，1180 以上不再放大面板宽度。

| 档位 | 视口宽 | 右栏形态 | 文件页形态 | 文件页入口 |
|---|---|---|---|---|
| 375 | 375 至 767 | 不渲染 | 不渲染 | 无 |
| 768 | 768 至 1179 | 40 竖条 | 覆盖抽屉，宽 280，右偏移 40，有遮罩 | 竖条第 4 项 |
| 1180 | 1180 至 1599 | 320，等于 40 加 280 | 内联面板，宽 280 | 竖条第 4 项 |
| 1600 | 1600 及以上 | 320 | 内联面板，宽 280 | 竖条第 4 项 |

- 主流程按用户操作顺序如下。
  1. 用户点击「文件」标签；若文件页未打开，筛选重置为「全部」，发起 1 次 `GET /api/sessions/{id}/files`，不带 `kind` 参数，面板进入加载态。
  2. 接口返回 200 且 `files.length` 大于 0 时，面板进入就绪态，头部显示「共 {total} 个文件」，列表渲染 `files.length` 行，行数必须等于 `total`。
  3. 接口返回 200 且 `total` 为 0 时，面板进入空态；筛选为「全部」时是首次为空，筛选为其它合法值时是筛选为空。
  4. 接口返回 500、网络失败或响应解析失败时，面板进入可重试错误态；接口返回 404 时进入会话不存在错误态；接口返回 400 时进入非法参数兜底错误态。
  5. 用户在就绪态或空态改变类型下拉，面板进入加载态，旧请求结果作废，发起 1 次带 `kind` 的新请求。
  6. 用户在可重试错误态点击「重试」，错误块保留，按钮禁用并显示「重试中…」，再发起 1 次同筛选请求；成功后落就绪态或空态，失败后回到可重试错误态。
  7. 用户在首次空态点击「刷新」，面板进入加载态并发起 1 次请求；在筛选空态点击「查看全部」，筛选重置「全部」并发起 1 次请求。
- 退出有两类：切换到其他右栏标签时文件页面板卸载；768 档抽屉还可以按 `Esc`、点击遮罩或点击「关闭文件页」按钮关闭。
- 中断有两类：请求在途时切换标签，响应返回后直接丢弃，不弹提示、不改其它标签；再次进入文件页按第 1 步重新请求，不复用旧响应。
- 会话切换时面板卸载，回到新会话的文件页按第 1 步重新加载；旧会话的在途响应丢弃。
- 页面状态与 `data-state` 一一对应，同一时刻只有一个值。

| data-state | 触发条件 | 计数 | 筛选条 | 主体 |
|---|---|---|---|---|
| `loading` | 首次进入、切换筛选、刷新 | 隐藏 | 可见且禁用 | 3 行骨架 |
| `ready` | 200 且 files 非空 | 显示「共 N 个文件」 | 可见可用 | N 行文件 |
| `empty-all` | 200 且 total 为 0 且筛选为全部 | 隐藏 | 可见可用 | 首次空态 |
| `empty-filter` | 200 且 total 为 0 且筛选非全部 | 隐藏 | 可见可用 | 筛选空态 |
| `error-retryable` | 500、网络失败、解析失败 | 隐藏 | 隐藏 | 可重试错误块 |
| `error-not-found` | 404 | 隐藏 | 隐藏 | 会话不存在错误块 |
| `error-bad-request` | 400，界面不可达 | 隐藏 | 隐藏 | 非法参数兜底错误块 |

### 组件与状态

- 组件按复用、扩展、新建的顺序判断，本次全部命中「扩展」或「复用」，没有新建底层组件；组件编号在本文首次登记，前端在 `frontend/src/components/manifest.json` 增补对应变体。
- 组件选型如下，截图路径按四档存放，未产出前标「待验证」。

| 组件 | 编号 | 选型 | 变体 | 落点 | 截图路径 |
|---|---|---|---|---|---|
| 文件标签 | COMP-F04-001 | 扩展右栏竖条标签组 | `files` | 右栏竖条第 4 项 | `frontend/review/CHG-FILE-157/768/` 与 `1180/`、`1600/`，待验证 |
| 文件页面板 | COMP-F04-002 | 扩展 `RightPanel` | `files` | 右栏内联面板与 768 抽屉 | 同上，待验证 |
| 类型筛选下拉 | COMP-F04-003 | 复用 `Input` 的 `select` 变体并加文件页变体 | `file-kind` | 面板筛选条 | 同上，待验证 |
| 文件行列表 | COMP-F04-004 | 扩展 `List`，行复用 `DeliverableItem` 的只读形态 | `file` | 面板列表 | 同上，待验证 |
| 空态 | COMP-F04-005 | 扩展 `EmptyState` | `file` | 面板主体 | 同上，待验证 |
| 错误态 | COMP-F04-006 | 扩展 `ErrorState` | `retryable` 与 `not-found` | 面板主体 | 同上，待验证 |

- 文件标签的选中态是属性态，不属于八态：`aria-selected="true"` 时背景取 `--accent-soft`、图标取 `--accent`、左侧出现 2 乘 20 的 `--accent` 竖条，颜色之外还有竖条形状这一冗余线索，对应 `AC-FILE-001-01`。
- 文件页八态矩阵如下，每个组件的默认、悬停、聚焦、按下、禁用、加载、空、错误八态逐行给出触发条件、可见结果与断言。

| 组件 | 状态 | 触发条件 | 可见结果 | 断言 |
|---|---|---|---|---|
| COMP-F04-001 | 默认 | 未选中该标签 | 图标与文字取 `--muted`，背景透明 | `[data-file-tab][aria-selected="false"]` 的计算颜色为 `#686B73` |
| COMP-F04-001 | 悬停 | 指针悬停在标签上 | 背景变为 `--surface-2` | 悬停时计算背景为 `#F4F3EF` |
| COMP-F04-001 | 聚焦 | 键盘 `Tab` 或方向键落到标签 | 2px `--accent` 轮廓、偏移 2px | 计算 `outline-width` 为 2px、`outline-color` 为 `#3D3DE0` |
| COMP-F04-001 | 按下 | 指针按下未释放 | 背景变为 `--surface-3` | 按下时计算背景为 `#EFEDE8` |
| COMP-F04-001 | 禁用 | 不适用：右栏只在会话页渲染，没有会话时整栏不渲染，标签不会以禁用态出现 | 无 | 断言：会话页外 `[data-file-tab]` 数量为 0 |
| COMP-F04-001 | 加载 | 不适用：标签自身没有加载态，请求状态由文件页面板承接 | 无 | 断言：`[data-file-tab]` 不带 `aria-busy` |
| COMP-F04-001 | 空 | 不适用：标签没有空态 | 无 | 断言：`[data-file-tab]` 内不出现空态节点 |
| COMP-F04-001 | 错误 | 不适用：标签没有错误态 | 无 | 断言：`[data-file-tab]` 内不出现错误节点 |
| COMP-F04-002 | 默认 | 200 且 files 非空 | 头部、计数、筛选条与 N 行文件同时可见 | `[data-file-panel][data-state="ready"]`，行数等于 `total` |
| COMP-F04-002 | 悬停 | 不适用：面板容器不接收指针交互，悬停只作用于内部控件 | 无 | 断言：面板容器没有 `:hover` 样式 |
| COMP-F04-002 | 聚焦 | 不适用：容器不可聚焦，焦点落在标签、下拉与按钮上 | 无 | 断言：`[data-file-panel]` 没有 `tabindex` 属性 |
| COMP-F04-002 | 按下 | 不适用：容器不响应按下 | 无 | 断言：面板容器没有 `:active` 样式 |
| COMP-F04-002 | 禁用 | 不适用：容器不禁用，交互控件各自随请求在途禁用 | 无 | 断言：`[data-file-panel]` 不带 `aria-disabled` |
| COMP-F04-002 | 加载 | 首次进入、切换筛选或刷新 | 计数隐藏，筛选条可见且禁用，主体为 3 行骨架 | `data-state="loading"`，`[data-file-skeleton]` 为 3 行，下拉 `disabled` |
| COMP-F04-002 | 空 | 200 且 total 为 0 | 计数隐藏，筛选条可见可用，主体为空态块 | `data-state="empty-all"` 或 `empty-filter`，`[data-file-empty]` 存在，行数为 0 |
| COMP-F04-002 | 错误 | 500、404 或 400 | 筛选条隐藏，主体为对应错误块 | `data-state="error-retryable"` 或 `error-not-found` 或 `error-bad-request`，`[data-file-error]` 存在 |
| COMP-F04-003 | 默认 | 合法下拉值，请求不在途 | 显示当前值，高 32，1px `--muted` 边框，圆角 6 | `select[data-file-kind]` 的值属于空串、`artifact`、`upload`、`workspace` |
| COMP-F04-003 | 悬停 | 指针悬停在下拉上 | 背景变为 `--surface-2` | 计算背景为 `#F4F3EF` |
| COMP-F04-003 | 聚焦 | 键盘聚焦下拉 | 2px `--accent` 轮廓、偏移 2px | 计算 `outline-width` 为 2px |
| COMP-F04-003 | 按下 | 指针按下或原生展开 | 边框变为 `--accent`，原生选项列表弹出 | 计算 `border-color` 为 `#3D3DE0` |
| COMP-F04-003 | 禁用 | 请求在途 | 背景 `--surface-2`、文字 `--muted`、`cursor: not-allowed` | `disabled` 属性存在，计算背景为 `#F4F3EF` |
| COMP-F04-003 | 加载 | 不适用：下拉不显示数据加载，在途用禁用态表达 | 无 | 断言：禁用态与加载态同屏出现时为禁用态样式 |
| COMP-F04-003 | 空 | 不适用：下拉选项固定为 4 项，不存在空选项 | 无 | 断言：`option` 数量恒为 4 |
| COMP-F04-003 | 错误 | 不适用：合法选项集合固定，界面不产生非法值，400 由错误态承接 | 无 | 断言：下拉内不出现错误提示节点 |
| COMP-F04-004 | 默认 | 就绪态 | 每行两行信息：第一行名称与类型徽标，第二行大小与时间 | 每行同时含 `[data-file-name]`、`[data-file-type]`、`[data-file-size]`、`[data-file-time]` |
| COMP-F04-004 | 悬停 | 不适用：行只读不可点，不设悬停底色以免暗示可操作 | 无 | 断言：行没有 `:hover` 样式，也没有 `role="button"` |
| COMP-F04-004 | 聚焦 | 不适用：行不可聚焦 | 无 | 断言：行没有 `tabindex` 属性 |
| COMP-F04-004 | 按下 | 不适用：行不响应按下 | 无 | 断言：行没有 `:active` 样式 |
| COMP-F04-004 | 禁用 | 不适用：行没有禁用态 | 无 | 断言：行不带 `aria-disabled` |
| COMP-F04-004 | 加载 | 不适用：加载时整块列表被骨架替换，不出现半加载行 | 无 | 断言：`data-state="loading"` 时行数为 0 |
| COMP-F04-004 | 空 | 不适用：无行时由空态块承接 | 无 | 断言：`data-state="empty-all"` 时行数为 0 |
| COMP-F04-004 | 错误 | 不适用：行没有错误态，请求失败由错误块承接 | 无 | 断言：`data-state` 以 `error-` 开头时行数为 0 |
| COMP-F04-005 | 默认 | 首次为空，即 total 为 0 且筛选为全部 | 标题「暂无文件」、说明文字与「刷新」按钮，不显示计数 | `data-state="empty-all"`，`[data-file-empty]` 存在，`[data-file-count]` 不存在 |
| COMP-F04-005 | 悬停 | 指针悬停在「刷新」上 | 按钮背景变为 `--surface-2` | 计算背景为 `#F4F3EF` |
| COMP-F04-005 | 聚焦 | 键盘聚焦「刷新」 | 2px `--accent` 轮廓、偏移 2px | 计算 `outline-width` 为 2px |
| COMP-F04-005 | 按下 | 指针按下「刷新」 | 按钮背景变为 `--surface-3` | 计算背景为 `#EFEDE8` |
| COMP-F04-005 | 禁用 | 不适用：点击刷新即进入加载态并卸载空态，按钮不会以禁用态留在屏上 | 无 | 断言：`data-state="empty-all"` 时刷新按钮 `disabled` 为假 |
| COMP-F04-005 | 加载 | 不适用：刷新后的加载由文件页面板承接 | 无 | 断言：加载态下 `[data-file-empty]` 不存在 |
| COMP-F04-005 | 空 | 筛选为空是空态变体，标题「没有符合条件的文件」与「查看全部」按钮 | 筛选空态可见，行数为 0 | `data-state="empty-filter"`，`[data-file-show-all]` 存在 |
| COMP-F04-005 | 错误 | 不适用：空态没有错误态 | 无 | 断言：空态块内不出现 `[data-file-error]` |
| COMP-F04-006 | 默认 | 可重试错误：500、网络或解析失败；不可恢复错误：404 或 400 | 可重试变体显示标题「文件加载失败」、原因与「重试」；不可恢复变体显示对应标题、原因与「返回概览」 | `data-variant` 为 `retryable` 或 `not-found` 或 `bad-request`，标题文案逐字一致 |
| COMP-F04-006 | 悬停 | 指针悬停在按钮上 | 主按钮「重试」背景从 `--ink` 变为 `--ink-2`；次按钮背景变为 `--surface-2` | 计算背景分别为 `#3A3C43` 与 `#F4F3EF` |
| COMP-F04-006 | 聚焦 | 键盘聚焦按钮 | 2px `--accent` 轮廓、偏移 2px | 计算 `outline-width` 为 2px |
| COMP-F04-006 | 按下 | 指针按下按钮 | 主按钮回到 `--ink`，次按钮变为 `--surface-3` | 计算背景分别为 `#16171B` 与 `#EFEDE8` |
| COMP-F04-006 | 禁用 | 可重试错误的重试在途 | 重试按钮 `disabled` 且 `aria-busy="true"`，文案「重试中…」 | 在途时重复点击不新增请求 |
| COMP-F04-006 | 加载 | 重试在途 | 错误块保留，按钮显示「重试中…」，不出现骨架 | `data-state` 仍为 `error-retryable`，`[data-file-retry][disabled]` 存在 |
| COMP-F04-006 | 空 | 不适用：错误块没有空态 | 无 | 断言：错误块内不出现空态节点 |
| COMP-F04-006 | 错误 | 本态即错误态 | 错误块含图标、标题、原因、下一步与恢复入口，`role="alert"` | `[data-file-error][role="alert"]` 存在，恢复按钮可点 |

- 状态转移逐行如下，事件与前置状态决定目标状态，未定义的转移写「保持原状态」并有用例覆盖。

| 编号 | 事件 | 前置状态 | 目标状态 | 副作用 |
|---|---|---|---|---|
| TR-01 | 点击「文件」标签，当前不在文件页 | 未挂载或其他标签 | loading，筛选重置为全部 | 发起 1 次请求，计数加 1 |
| TR-02 | 200 且有文件 | loading | ready | 计数显示 total，行数等于 files.length |
| TR-03 | 200 且 total 为 0，筛选为全部 | loading | empty-all | 计数与行不渲染 |
| TR-04 | 200 且 total 为 0，筛选非全部 | loading | empty-filter | 计数与行不渲染 |
| TR-05 | 500、网络失败或解析失败 | loading | error-retryable | 行数为 0，筛选条隐藏 |
| TR-06 | 404 | loading | error-not-found | 行数为 0，不渲染空态 |
| TR-07 | 400 | loading | error-bad-request | 行数为 0，不渲染接口原文 |
| TR-08 | 点击「重试」 | error-retryable | error-retryable，retrying 为真 | 发起 1 次请求，按钮禁用 |
| TR-09 | 重试成功 | error-retryable，retrying 为真 | ready 或 empty-all 或 empty-filter | 按钮恢复，按响应落状态 |
| TR-10 | 重试失败 | error-retryable，retrying 为真 | error-retryable，retrying 为假 | 按钮恢复可点 |
| TR-11 | 切换筛选为合法值 | ready 或 empty-all 或 empty-filter | loading | 旧响应作废，发起 1 次请求 |
| TR-12 | 点击「刷新」 | empty-all | loading | 发起 1 次请求 |
| TR-13 | 点击「查看全部」 | empty-filter | loading，筛选重置为全部 | 发起 1 次请求 |
| TR-14 | 点击「返回概览」 | error-not-found 或 error-bad-request | 未挂载，概览标签选中 | 不发请求，焦点回到概览标签 |
| TR-15 | 切换到其他右栏标签 | loading、ready、empty 或 error | 未挂载 | 在途响应丢弃，不提示 |
| TR-16 | 切换会话 | 任意 | 未挂载，新会话首次进入按 TR-01 | 旧会话在途响应丢弃 |
| TR-17 | 重试在途时再次点击「重试」 | error-retryable，retrying 为真 | 保持原状态 | 按钮禁用，不新增请求 |
| TR-18 | 程序性写入非法筛选值 | ready 或 empty | 保持原状态 | 浏览器拒绝非法值，value 仍为合法值，不发请求 |
| TR-19 | 768 档按 Esc、点遮罩或点「关闭文件页」 | 抽屉打开 | 抽屉关闭，未挂载 | 焦点回到「文件」标签，在途响应丢弃 |
| TR-20 | 768 档点击其他标签 | 抽屉打开 | 目标标签面板打开 | 文件页卸载，目标面板按自身规则加载 |

### 空态、加载、错误与权限

- 空态分三类。首次为空由 200 且 `total` 为 0、筛选为全部触发，显示标题「暂无文件」、说明「这个会话还没有产物、上传或工作区文件。」与「刷新」按钮，不显示计数与占位行，对应 `AC-FILE-001-03`。筛选为空由 200 且 `total` 为 0、筛选非全部触发，显示标题「没有符合条件的文件」、说明「当前类型下没有文件，可以查看全部。」与「查看全部」按钮。无权限空态本次不涉及，原因是 `product.md` 只定义了 400 与 404 两类拒绝，接口契约里没有 403，界面不新增权限分支。
- 加载分三类。首屏加载由首次进入触发，主体显示 3 行骨架，骨架行高与最终行高同为 56，筛选条可见且禁用，计数隐藏。区块加载由切换筛选触发，头部与筛选条保留，列表区换成 3 行骨架，计数隐藏。操作加载由重试或刷新在途触发，重试时错误块保留、按钮禁用并显示「重试中…」；刷新时空态卸载、进入首屏加载。超过一次请求的正常等待没有额外汇总，请求失败即进入可重试错误态，不无限转圈。
- 错误分三类。可重试错误由 500、网络失败或解析失败触发，显示标题「文件加载失败」、说明「请求没有成功，可能是网络或服务异常。」与「重试」按钮，恢复入口是重试。会话不存在错误由 404 触发，显示标题「会话不存在」、说明「这个会话可能已被删除，请返回概览后重试。」与「返回概览」按钮，恢复入口是返回，不渲染空态，对应 `AC-FILE-001-06`。非法参数兜底错误由 400 触发，界面无法通过下拉产生该请求，显示标题「请求未成功」、说明「筛选条件不被支持，请返回后重新进入。」与「返回概览」按钮，不渲染接口原文，对应 `AC-FILE-001-05` 的接口层断言。
- 错误块统一有图标、标题、原因、下一步与恢复入口，图标对辅助技术隐藏，文字不只靠颜色区分，错误区域使用 `role="alert"`；不可恢复错误的恢复入口是「返回概览」，可重试错误的恢复入口是「重试」。
- 权限场景本次不涉及。接口契约只有 200、400、404 与 5xx，`product.md` 没有定义 403 与权限拒绝后的文案；本次不新增权限提示与申请入口，避免引入产品未定的功能。若实现阶段出现 403，按非法参数兜底错误同构显示并提供「返回概览」，同时由架构在 `tech.md` 补齐契约后再改本文。
- 固定文案如下，界面字面值以本表为准，前端不得改写；`kind` 与 404 的接口层文案由后端保持，404 在前端展示同一文案「会话不存在」。

| 编号 | 位置 | 文案 | 出现条件 |
|---|---|---|---|
| TXT-01 | 右栏标签可访问名称 | 文件 | 常驻 |
| TXT-02 | 面板标题 | 文件 | 常驻 |
| TXT-03 | 计数 | 共 {total} 个文件 | 就绪态且 total 大于 0 |
| TXT-04 | 筛选标签 | 类型 | 加载、就绪与空态 |
| TXT-05 | 筛选选项 | 全部 | 常驻 |
| TXT-06 | 筛选选项 | 产物 | 常驻 |
| TXT-07 | 筛选选项 | 上传 | 常驻 |
| TXT-08 | 筛选选项 | 工作区 | 常驻 |
| TXT-09 | 类型徽标 | 产物 | kind 为 artifact |
| TXT-10 | 类型徽标 | 上传 | kind 为 upload |
| TXT-11 | 类型徽标 | 工作区 | kind 为 workspace |
| TXT-12 | 首次空态标题 | 暂无文件 | empty-all |
| TXT-13 | 首次空态说明 | 这个会话还没有产物、上传或工作区文件。 | empty-all |
| TXT-14 | 首次空态按钮 | 刷新 | empty-all |
| TXT-15 | 筛选空态标题 | 没有符合条件的文件 | empty-filter |
| TXT-16 | 筛选空态说明 | 当前类型下没有文件，可以查看全部。 | empty-filter |
| TXT-17 | 筛选空态按钮 | 查看全部 | empty-filter |
| TXT-18 | 可重试错误标题 | 文件加载失败 | error-retryable |
| TXT-19 | 可重试错误说明 | 请求没有成功，可能是网络或服务异常。 | error-retryable |
| TXT-20 | 可重试错误按钮 | 重试 | error-retryable |
| TXT-21 | 重试在途按钮 | 重试中… | 重试请求在途 |
| TXT-22 | 会话不存在标题 | 会话不存在 | error-not-found |
| TXT-23 | 会话不存在说明 | 这个会话可能已被删除，请返回概览后重试。 | error-not-found |
| TXT-24 | 不可恢复错误按钮 | 返回概览 | error-not-found 与 error-bad-request |
| TXT-25 | 非法参数兜底标题 | 请求未成功 | error-bad-request |
| TXT-26 | 非法参数兜底说明 | 筛选条件不被支持，请返回后重新进入。 | error-bad-request |
| TXT-27 | 关闭按钮可访问名称 | 关闭文件页 | 768 档抽屉 |
| TXT-28 | 加载态读屏提示 | 正在加载文件 | loading |

- 接口层固定文案为 `kind 只支持 artifact\|upload\|workspace` 与「会话不存在」，由后端按 `product.md` 的约束返回，前端不拼接、不改写；400 的接口文案不在界面上渲染。
- 大小、时间与类型标签的格式如下，大小测量容差 0.1，时间不含秒与时区后缀，类型取 `kind` 映射而不是 `mime` 原文。

| 条件 | 计算与输出 | 示例 |
|---|---|---|
| size 小于 1024 | 字节数保留 1 位小数并加 ` B` | 512.0 B |
| size 大于等于 1024 且小于 1048576 | 字节数除以 1024 保留 1 位小数并加 ` KB` | 1.5 KB |
| size 大于等于 1048576 | 字节数除以 1048576 保留 1 位小数并加 ` MB` | 2.0 MB |
| size 缺失、非数值或负数 | 输出两个半角连字符 | -- |
| createdAt 可解析 | 本地时间按 `YYYY-MM-DD HH:mm` 输出，月日时分补零 | 2026-12-11 20:17 |
| createdAt 缺失或不可解析 | 输出两个半角连字符 | -- |
| kind 为 artifact、upload、workspace | 徽标文字分别为产物、上传、工作区 | 产物 |
| kind 不在三类内 | 显示原始字符串，使用工作区的中性配色 | 其它 |

### 令牌与可访问性

- 令牌来源为 `frontend/src/styles/tokens.css`，本次新增 0 个、改值 0 个、改作用域 0 个、废弃 0 个，四项均不成立，因此按 `docs/framework/templates/engineering/token-change.md` 第 1 节不产出 `token-change.md`；结论为 `N/A：文件页只引用 tokens.css 现有令牌，没有令牌新增、改值、改作用域或废弃`，批准人为设计 owner，批准形式为授权设计决定，令牌口径按同模板第 7 节由设计 owner 自证。
- 影响面三句：受影响组件为 `COMP-F04-001` 至 `COMP-F04-006`，全部引用现有令牌，引用关系不变；受影响页面为会话页右栏文件标签面板，不新增路由；视觉基线不需要重采，因为没有令牌取值变化。
- 下列 35 个令牌按 DTCG 的 `$type` 与 `$value` 镜像，名称与取值逐项与 `frontend/src/styles/tokens.css` 同名同值；字号在 768、1180、1600 三档同值，375 档不渲染，因此没有字号变化值。

| 令牌 | $type | $value | 用途 | 断点 | 来源 |
|---|---|---|---|---|---|
| `--surface` | `color` | `#FFFFFF` | 面板、行、下拉与按钮底色 | 768、1180、1600 | `tokens.css:5` |
| `--surface-2` | `color` | `#F4F3EF` | 悬停底色、禁用下拉底色 | 768、1180、1600 | `tokens.css:6` |
| `--surface-3` | `color` | `#EFEDE8` | 按下底色、工作区徽标底 | 768、1180、1600 | `tokens.css:7` |
| `--line-soft` | `color` | `#EFEDE8` | 头部与行分隔线、面板左边框 | 768、1180、1600 | `tokens.css:11` |
| `--ink` | `color` | `#16171B` | 主按钮底色 | 768、1180、1600 | `tokens.css:14` |
| `--ink-2` | `color` | `#3A3C43` | 标题、文件名、下拉文字、工作区徽标文字 | 768、1180、1600 | `tokens.css:15` |
| `--muted` | `color` | `#686B73` | 计数、元信息、筛选标签、下拉与次按钮边框 | 768、1180、1600 | `tokens.css:16` |
| `--accent` | `color` | `#3D3DE0` | 选中图标与竖条、焦点轮廓 | 768、1180、1600 | `tokens.css:20` |
| `--accent-soft` | `color` | `#EEEEFC` | 选中标签底色、产物徽标底 | 768、1180、1600 | `tokens.css:21` |
| `--danger` | `color` | `#C43D49` | 错误标题与错误图标 | 768、1180、1600 | `tokens.css:27` |
| `--warning` | `color` | `#8A5B12` | 上传徽标文字 | 768、1180、1600 | `tokens.css:29` |
| `--warning-soft` | `color` | `#F8F1E2` | 上传徽标底 | 768、1180、1600 | `tokens.css:30` |
| `--overlay-scrim` | `color` | `rgba(22, 23, 27, 0.34)` | 768 档抽屉遮罩 | 768 | `tokens.css:178` |
| `--sans` | `fontFamily` | `"Segoe UI Variable", "Segoe UI", "PingFang SC", "Microsoft YaHei", sans-serif` | 界面文本 | 768、1180、1600 | `tokens.css:33` |
| `--mono` | `fontFamily` | `Consolas, "SF Mono", monospace` | 文件时间 | 768、1180、1600 | `tokens.css:35` |
| `--rail` | `dimension` | `320px` | 1180 与 1600 档右栏整栏宽 | 1180、1600 | `tokens.css:175`，L87 的 300px 被覆盖 |
| `--rail-task-panel` | `dimension` | `280px` | 面板与抽屉宽 | 768、1180、1600 | `tokens.css:176` |
| `--rail-strip` | `dimension` | `40px` | 竖条宽、抽屉与遮罩的右偏移 | 768、1180、1600 | `tokens.css:177` |
| `--chat-tabs-h` | `dimension` | `calc(var(--sp-8) + var(--size-30) + var(--sp-12) + 1px)` | 面板头部高度 | 768、1180、1600 | `tokens.css:56` |
| `--font-10` | `dimension` | `10px` | 计数、元信息、徽标、筛选标签 | 768、1180、1600 | `tokens.css:99` |
| `--font-11` | `dimension` | `11px` | 空态与错误说明 | 768、1180、1600 | `tokens.css:101` |
| `--font-12` | `dimension` | `12px` | 标题、文件名、下拉、按钮 | 768、1180、1600 | `tokens.css:102` |
| `--r-4` | `dimension` | `4px` | 类型徽标圆角 | 768、1180、1600 | `tokens.css:38` |
| `--r-6` | `dimension` | `6px` | 标签、下拉、按钮圆角 | 768、1180、1600 | `tokens.css:39` |
| `--sp-4` | `dimension` | `4px` | 标签间距 | 768、1180、1600 | `tokens.css:64` |
| `--sp-8` | `dimension` | `8px` | 头部与筛选条的内间距、标签与下拉间距 | 768、1180、1600 | `tokens.css:65` |
| `--sp-12` | `dimension` | `12px` | 头部、筛选条与行左右内边距 | 768、1180、1600 | `tokens.css:66` |
| `--sp-24` | `dimension` | `24px` | 空态与错误块内边距 | 768、1180、1600 | `tokens.css:69` |
| `--space-18` | `dimension` | `18px` | 类型徽标高度 | 768、1180、1600 | `tokens.css:158` |
| `--size-2` | `dimension` | `2px` | 焦点轮廓偏移 | 768、1180、1600 | `tokens.css:110` |
| `--size-30` | `dimension` | `30px` | 按钮默认高度 | 768、1180、1600 | `tokens.css:122` |
| `--size-32` | `dimension` | `32px` | 标签、关闭按钮、下拉默认高度 | 768、1180、1600 | `tokens.css:123` |
| `--size-40` | `dimension` | `40px` | 粗指针下标签边长 | 768 | `tokens.css:124` |
| `--border-2` | `dimension` | `2px` | 焦点轮廓宽度 | 768、1180、1600 | `tokens.css:153` |
| `--icon-20` | `dimension` | `20px` | 标签、关闭与错误图标边长 | 768、1180、1600 | `tokens.css:77` |

- 未登记为令牌的几何值（行高 56、粗指针按钮高 44、下拉宽 228、空态最小高 160、按钮最小宽 64 与 72 与 88）按视觉规则表写死，不写进 `tokens.css`，也不在镜像里新增令牌名称。
- 对比度按 WCAG 相对亮度公式计算，结果如下；正文与大字号阈值取 1.4.3，非文本的边框、轮廓与选中竖条阈值取 1.4.11。

| 编号 | 前景 | 背景 | 前景值 | 背景值 | 计算值 | 阈值 | 结论 |
|---|---|---|---|---|---|---|---|
| CR-01 | 标题、文件名、下拉文字、次按钮文字 | 面板与行底色 | `#3A3C43` | `#FFFFFF` | 11.01:1 | ≥4.5:1，WCAG 1.4.3 | 达标 |
| CR-02 | 计数、元信息、筛选标签 | 面板与行底色 | `#686B73` | `#FFFFFF` | 5.33:1 | ≥4.5:1，WCAG 1.4.3 | 达标 |
| CR-03 | 选中标签图标与文字 | 选中标签底色 | `#3D3DE0` | `#EEEEFC` | 6.21:1 | ≥4.5:1，WCAG 1.4.3 | 达标 |
| CR-04 | 产物徽标文字 | 产物徽标底 | `#3D3DE0` | `#EEEEFC` | 6.21:1 | ≥4.5:1，WCAG 1.4.3 | 达标 |
| CR-05 | 上传徽标文字 | 上传徽标底 | `#8A5B12` | `#F8F1E2` | 5.21:1 | ≥4.5:1，WCAG 1.4.3 | 达标 |
| CR-06 | 工作区徽标文字 | 工作区徽标底 | `#3A3C43` | `#EFEDE8` | 9.41:1 | ≥4.5:1，WCAG 1.4.3 | 达标 |
| CR-07 | 错误标题与图标 | 面板底色 | `#C43D49` | `#FFFFFF` | 5.11:1 | ≥4.5:1，WCAG 1.4.3 | 达标 |
| CR-08 | 主按钮文字 | 主按钮默认底 | `#FFFFFF` | `#16171B` | 17.91:1 | ≥4.5:1，WCAG 1.4.3 | 达标 |
| CR-09 | 主按钮文字 | 主按钮悬停底 | `#FFFFFF` | `#3A3C43` | 11.01:1 | ≥4.5:1，WCAG 1.4.3 | 达标 |
| CR-10 | 下拉、次按钮边框 | 面板底色 | `#686B73` | `#FFFFFF` | 5.33:1 | ≥3:1，WCAG 1.4.11 | 达标 |
| CR-11 | 焦点轮廓 | 面板底色 | `#3D3DE0` | `#FFFFFF` | 7.14:1 | ≥3:1，WCAG 1.4.11 | 达标 |
| CR-12 | 选中标签竖条 | 面板底色 | `#3D3DE0` | `#FFFFFF` | 7.14:1 | ≥3:1，WCAG 1.4.11 | 达标 |
| CR-13 | 上传徽标文字 | 上传徽标底 | `#8A5B12` | `#F8F1E2` | 5.21:1 | ≥4.5:1，WCAG 1.4.3 | 达标 |
| CR-14 | 工作区徽标文字 | 工作区徽标底 | `#3A3C43` | `#EFEDE8` | 9.41:1 | ≥4.5:1，WCAG 1.4.3 | 达标 |

- 可访问性七项逐项结论如下，实现证据未产出前状态标「待验证」，不写通过；证据形式取计算值、截图、焦点序列与无障碍树快照，落点为 `frontend/review/CHG-FILE-157/` 的四档截图与 `specs/changes/CHG-FILE-157/test.md` 的用例矩阵（阶段一由测试写）。

| 项 | 设计结论与证据落点 | 对应 WCAG | 状态 |
|---|---|---|---|
| 键盘操作 | 主路径只用 Tab、Shift+Tab、Enter、Space、Esc；竖条标签组用 ArrowUp 与 ArrowDown 移焦、Home 与 End 到首末项、Enter 与 Space 激活；768 抽屉是模态，焦点圈定在抽屉内，Esc 退出并把焦点还给「文件」标签；无键盘陷阱。证据落点为按键表、768 档焦点序列截图与 `test.md` 键盘路径用例。 | 2.1.1、2.1.2、2.4.3 | 待验证 |
| 焦点可见 | 所有可聚焦控件有 2px `--accent` 轮廓、2px 偏移，轮廓对 `--surface` 为 7.14:1，高于 3:1；焦点元素在列表滚动容器内的可见面积不低于 90%，滚到末行时整行与焦点环都不被容器或面板头裁切。证据落点为 G-11 至 G-13 的计算样式与滚动到末行的截图。 | 2.4.7、2.4.11 | 待验证 |
| 可访问名称 | 标签有名称「文件」，关闭按钮有名称「关闭文件页」，下拉有可见标签「类型」，四个动作按钮用文字作为名称，空态与错误标题构成区域名称；每个交互元素名称非空。证据落点为无障碍树快照与 DOM 断言。 | 4.1.2 | 待验证 |
| 对比度 | CR-01 至 CR-14 全部达到声明阈值，正文与按钮文字不低于 4.5:1，非文本边框、轮廓与竖条不低于 3:1；`--faint` 对 `--surface` 只有 2.74:1，不作文字色。证据落点为对比度表与 `design-selfcheck.log` 中的计算记录，实现后在前端复测。 | 1.4.3、1.4.11 | 待验证 |
| 错误识别 | 错误块写清原因、下一步与恢复入口，可重试与不可恢复分开；错误不只靠颜色，含图标与文字；错误区域用 `role="alert"`，错误出现不夺焦。证据落点为三种错误态截图与 DOM 断言。 | 3.3.1、3.3.3 | 待验证 |
| 减少动效 | 文件页没有过渡与动画，骨架为静态占位，`prefers-reduced-motion: reduce` 下 transition 与 animation 均为 0s。证据落点为 G-84 的计算样式与减少动效模拟截图。 | 2.3.3 | 待验证 |
| 目标尺寸 | 文件标签 32 乘 32、关闭按钮 32 乘 32、下拉 228 乘 32、按钮高 30，全部高于 24 乘 24 的下限；粗指针下标签 40 乘 40、关闭 44 乘 44、下拉高 44、按钮高 44；标签粗指针宽度 40 低于 44，登记为 D-02 例外。证据落点为目标尺寸表与 DevTools 测量。 | 2.5.8 | 待验证 |

- 复合组件的按键表如下，竖条标签组与 768 抽屉都按 WAI-ARIA 的角色、属性与按键实现。

| 按键 | 修饰键 | 场景 | 预期行为 |
|---|---|---|---|
| Tab | 无 | 全局 | 按 DOM 顺序移到下一个可聚焦元素，顺序为标签组、关闭按钮、下拉、恢复按钮 |
| Shift+Tab | Shift | 全局 | 反向移动 |
| ArrowUp | 无 | 竖条标签组 | 焦点移到上一个标签，不激活、不发请求 |
| ArrowDown | 无 | 竖条标签组 | 焦点移到下一个标签，不激活、不发请求 |
| Home | 无 | 竖条标签组 | 焦点移到第一个标签 |
| End | 无 | 竖条标签组 | 焦点移到最后一个标签 |
| Enter 或 Space | 无 | 标签或按钮聚焦 | 激活对应元素，标签激活后进入面板并请求，按钮执行对应动作 |
| Esc | 无 | 768 档抽屉打开 | 关闭抽屉，焦点回到「文件」标签 |
| Tab 与 Shift+Tab | 无 | 768 档抽屉内 | 焦点在抽屉内循环，不落到背景内容 |

- 目标尺寸表如下，宽度与高度取可点范围，不取图标视觉尺寸。

| 元素 | 选择器 | 细指针 | 粗指针 | 下限与条目 |
|---|---|---|---|---|
| 文件标签 | `[data-file-tab]` | 32 乘 32 | 40 乘 40 | 24 乘 24，WCAG 2.5.8 |
| 关闭按钮 | `[data-file-close]` | 32 乘 32 | 44 乘 44 | 24 乘 24，WCAG 2.5.8 |
| 类型下拉 | `select[data-file-kind]` | 228 乘 32 | 228 乘 44 | 24 乘 24，WCAG 2.5.8 |
| 重试按钮 | `[data-file-retry]` | 不小于 72 乘 30 | 不小于 72 乘 44 | 24 乘 24，WCAG 2.5.8 |
| 返回概览 | `[data-file-back]` | 不小于 88 乘 30 | 不小于 88 乘 44 | 24 乘 24，WCAG 2.5.8 |
| 刷新 | `[data-file-refresh]` | 不小于 64 乘 30 | 不小于 64 乘 44 | 24 乘 24，WCAG 2.5.8 |
| 查看全部 | `[data-file-show-all]` | 不小于 72 乘 30 | 不小于 72 乘 44 | 24 乘 24，WCAG 2.5.8 |

- 视觉规则如下，每条写选择器、属性、数值、单位、断点、采样点与容差七项；选择器只用 `data-*` 属性与元素名，不用类名、ID 与结构位置。

| 编号 | 选择器 | 属性 | 数值 | 单位 | 断点 | 采样点 | 容差 |
|---|---|---|---|---|---|---|---|
| G-01 | `[data-file-tablist]` | width | 40 | px | 768、1180、1600 | getComputedStyle | 0 |
| G-02 | `[data-file-tablist]` | padding | 8 4 | px | 768、1180、1600 | getComputedStyle | 0 |
| G-03 | `[data-file-tablist]` | row-gap | 4 | px | 768、1180、1600 | getComputedStyle | 0 |
| G-04 | `[data-file-tab]` | width | 32 | px | 768、1180、1600 | getComputedStyle | 0 |
| G-05 | `[data-file-tab]` | height | 32 | px | 768、1180、1600 | getComputedStyle | 0 |
| G-06 | `[data-file-tab]` | width | 40 | px | 768 | pointer: coarse 模拟后 getComputedStyle | 0 |
| G-07 | `[data-file-tab]` | height | 40 | px | 768 | pointer: coarse 模拟后 getComputedStyle | 0 |
| G-08 | `[data-file-tab]` | border-radius | 6 | px | 768、1180、1600 | getComputedStyle | 0 |
| G-09 | `[data-file-tab]` | color | #686B73 | — | 768、1180、1600 | getComputedStyle | 0 |
| G-10 | `[data-file-tab]:hover` | background-color | #F4F3EF | — | 768、1180、1600 | 悬停截图吸色 | 0 |
| G-11 | `[data-file-tab]:focus-visible` | outline-width | 2 | px | 768、1180、1600 | 键盘聚焦后 getComputedStyle | 0.5px |
| G-12 | `[data-file-tab]:focus-visible` | outline-offset | 2 | px | 768、1180、1600 | 键盘聚焦后 getComputedStyle | 0.5px |
| G-13 | `[data-file-tab]:focus-visible` | outline-color | #3D3DE0 | — | 768、1180、1600 | getComputedStyle | 0 |
| G-14 | `[data-file-tab]:active` | background-color | #EFEDE8 | — | 768、1180、1600 | 按下截图吸色 | 0 |
| G-15 | `[data-file-tab][aria-selected="true"]` | background-color | #EEEEFC | — | 768、1180、1600 | getComputedStyle | 0 |
| G-16 | `[data-file-tab][aria-selected="true"]` | color | #3D3DE0 | — | 768、1180、1600 | getComputedStyle | 0 |
| G-17 | `[data-file-tab][aria-selected="true"]::before` | width | 2 | px | 768、1180、1600 | 选中态截图吸色 | 0.5px |
| G-18 | `[data-file-tab][aria-selected="true"]::before` | height | 20 | px | 768、1180、1600 | 选中态截图吸色 | 0.5px |
| G-19 | `[data-file-tab]` | padding | 6 | px | 768、1180、1600 | getComputedStyle | 0 |
| G-20 | `[data-file-panel]` | width | 280 | px | 768、1180、1600 | getComputedStyle | 0 |
| G-21 | `[data-file-panel]` | background-color | #FFFFFF | — | 1180、1600 | getComputedStyle | 0 |
| G-22 | `[data-file-panel]` | border-left-width | 1 | px | 1180、1600 | getComputedStyle | 0 |
| G-23 | `[data-file-panel]` | border-left-color | #EFEDE8 | — | 1180、1600 | getComputedStyle | 0 |
| G-24 | `[data-file-panel-head]` | height | 51 | px | 768、1180、1600 | getComputedStyle | 0 |
| G-25 | `[data-file-panel-head]` | padding-left | 12 | px | 768、1180、1600 | getComputedStyle | 0 |
| G-26 | `[data-file-panel-head]` | padding-right | 12 | px | 768、1180、1600 | getComputedStyle | 0 |
| G-27 | `[data-file-panel-head]` | border-bottom-width | 1 | px | 768、1180、1600 | getComputedStyle | 0 |
| G-28 | `[data-file-title]` | font-size | 12 | px | 768、1180、1600 | getComputedStyle，三档同值 | 0 |
| G-29 | `[data-file-title]` | line-height | 18 | px | 768、1180、1600 | getComputedStyle | 0 |
| G-30 | `[data-file-title]` | font-weight | 500 | — | 768、1180、1600 | getComputedStyle | 0 |
| G-31 | `[data-file-title]` | color | #3A3C43 | — | 768、1180、1600 | getComputedStyle | 0 |
| G-32 | `[data-file-count]` | font-size | 10 | px | 768、1180、1600 | getComputedStyle，三档同值 | 0 |
| G-33 | `[data-file-count]` | color | #686B73 | — | 768、1180、1600 | getComputedStyle | 0 |
| G-34 | `[data-file-close]` | width | 32 | px | 768 | 抽屉截图测量 | 0 |
| G-35 | `[data-file-close]` | height | 32 | px | 768 | 抽屉截图测量 | 0 |
| G-36 | `[data-file-close]` | display | none | — | 1180、1600 | getComputedStyle | 0 |
| G-37 | `[data-file-filter]` | height | 44 | px | 768、1180、1600 | getComputedStyle | 0 |
| G-38 | `[data-file-filter]` | padding-left | 12 | px | 768、1180、1600 | getComputedStyle | 0 |
| G-39 | `[data-file-filter] label` | font-size | 10 | px | 768、1180、1600 | getComputedStyle | 0 |
| G-40 | `select[data-file-kind]` | width | 228 | px | 768、1180、1600 | getComputedStyle | 0 |
| G-41 | `select[data-file-kind]` | height | 32 | px | 768、1180、1600 | getComputedStyle | 0 |
| G-42 | `select[data-file-kind]` | height | 44 | px | 768 | pointer: coarse 模拟后 getComputedStyle | 0 |
| G-43 | `select[data-file-kind]` | border-width | 1 | px | 768、1180、1600 | getComputedStyle | 0 |
| G-44 | `select[data-file-kind]` | border-color | #686B73 | — | 768、1180、1600 | getComputedStyle | 0 |
| G-45 | `select[data-file-kind]` | border-radius | 6 | px | 768、1180、1600 | getComputedStyle | 0 |
| G-46 | `select[data-file-kind]` | font-size | 12 | px | 768、1180、1600 | getComputedStyle | 0 |
| G-47 | `select[data-file-kind]:disabled` | background-color | #F4F3EF | — | 768、1180、1600 | 加载截图吸色 | 0 |
| G-48 | `[data-file-list]` | overflow-y | auto | — | 768、1180、1600 | getComputedStyle | 0 |
| G-49 | `li[data-file-row]` | min-height | 56 | px | 768、1180、1600 | getComputedStyle | 0 |
| G-50 | `li[data-file-row]` | padding-top | 10 | px | 768、1180、1600 | getComputedStyle | 0 |
| G-51 | `li[data-file-row]` | padding-left | 12 | px | 768、1180、1600 | getComputedStyle | 0 |
| G-52 | `li[data-file-row]` | row-gap | 3 | px | 768、1180、1600 | getComputedStyle | 0 |
| G-53 | `li[data-file-row]` | border-bottom-width | 1 | px | 768、1180、1600 | getComputedStyle | 0 |
| G-54 | `[data-file-name]` | font-size | 12 | px | 768、1180、1600 | getComputedStyle | 0 |
| G-55 | `[data-file-name]` | color | #3A3C43 | — | 768、1180、1600 | getComputedStyle | 0 |
| G-56 | `[data-file-name]` | text-overflow | ellipsis | — | 768、1180、1600 | getComputedStyle | 0 |
| G-57 | `[data-file-type]` | height | 18 | px | 768、1180、1600 | getComputedStyle | 0 |
| G-58 | `[data-file-type]` | padding-left | 6 | px | 768、1180、1600 | getComputedStyle | 0 |
| G-59 | `[data-file-type]` | font-size | 10 | px | 768、1180、1600 | getComputedStyle | 0 |
| G-60 | `[data-file-type][data-kind="artifact"]` | background-color | #EEEEFC | — | 768、1180、1600 | getComputedStyle | 0 |
| G-61 | `[data-file-type][data-kind="artifact"]` | color | #3D3DE0 | — | 768、1180、1600 | getComputedStyle | 0 |
| G-62 | `[data-file-type][data-kind="upload"]` | background-color | #F8F1E2 | — | 768、1180、1600 | getComputedStyle | 0 |
| G-63 | `[data-file-type][data-kind="upload"]` | color | #8A5B12 | — | 768、1180、1600 | getComputedStyle | 0 |
| G-64 | `[data-file-type][data-kind="workspace"]` | background-color | #EFEDE8 | — | 768、1180、1600 | getComputedStyle | 0 |
| G-65 | `[data-file-type][data-kind="workspace"]` | color | #3A3C43 | — | 768、1180、1600 | getComputedStyle | 0 |
| G-66 | `[data-file-size]` | font-size | 10 | px | 768、1180、1600 | getComputedStyle | 0 |
| G-67 | `[data-file-size]` | color | #686B73 | — | 768、1180、1600 | getComputedStyle | 0 |
| G-68 | `[data-file-time]` | font-size | 10 | px | 768、1180、1600 | getComputedStyle | 0 |
| G-69 | `[data-file-time]` | font-family | Consolas | — | 768、1180、1600 | getComputedStyle 首字体为 --mono | 0 |
| G-70 | `[data-file-empty]` | padding | 24 16 | px | 768、1180、1600 | getComputedStyle | 0 |
| G-71 | `[data-file-empty]` | min-height | 160 | px | 768、1180、1600 | getComputedStyle | 0 |
| G-72 | `[data-file-skeleton]` | height | 56 | px | 768、1180、1600 | 加载截图测量 | 0 |
| G-73 | `[data-file-error]` | padding | 24 16 | px | 768、1180、1600 | getComputedStyle | 0 |
| G-74 | `[data-file-retry]` | height | 30 | px | 768、1180、1600 | getComputedStyle | 0 |
| G-75 | `[data-file-retry]` | height | 44 | px | 768、1180、1600 | pointer: coarse 模拟后 getComputedStyle | 0 |
| G-76 | `[data-file-retry]` | background-color | #16171B | — | 768、1180、1600 | getComputedStyle | 0 |
| G-77 | `[data-file-retry]` | color | #FFFFFF | — | 768、1180、1600 | getComputedStyle | 0 |
| G-78 | `[data-file-back]` | border-color | #686B73 | — | 768、1180、1600 | getComputedStyle | 0 |
| G-79 | `[data-file-drawer]` | width | 280 | px | 768 | 抽屉截图测量 | 0 |
| G-80 | `[data-file-drawer]` | right | 40 | px | 768 | 抽屉截图测量 | 0 |
| G-81 | `[data-file-drawer]` | z-index | 31 | — | 768 | getComputedStyle | 0 |
| G-82 | `[data-file-scrim]` | background-color | rgba(22, 23, 27, 0.34) | — | 768 | getComputedStyle | 0 |
| G-83 | `[data-file-scrim]` | right | 40 | px | 768 | 遮罩截图测量 | 0 |
| G-84 | `[data-file-scrim]` | z-index | 30 | — | 768 | getComputedStyle | 0 |
| G-85 | `[data-file-panel]` | overflow-x | hidden | — | 768、1180、1600 | 200% 缩放后截图 | 0 |
| G-86 | `[data-file-panel]` | transition-duration | 0 | s | 768、1180、1600 | 减少动效模拟后 getComputedStyle | 0 |
| G-87 | `[data-file-tab]` | display | none | — | 375 | 375 乘 812 截图 | 0 |
| G-88 | `[data-file-panel]` | display | none | — | 375 | 375 乘 812 截图 | 0 |

### 设计约束

- 右栏壳固定为 320，等于 40 竖条加 280 面板，头部高 51，取自 `tokens.css` 的 `--rail`、`--rail-task-panel`、`--rail-strip`、`--chat-tabs-h` 与 `FP-F01-009`；本次不改右栏壳，也不改其他三个标签的顺序与行为。
- 文件页只读，不提供上传、预览、下载、排序与分页控件；行不可点击、不设悬停底色、不进入 Tab 序，避免暗示可以被操作。
- 颜色与字号只取令牌镜像；不写裸十六进制色值；`--faint` 对 `--surface` 只有 2.74:1，不作文字色；`--line` 与 `--line-soft` 只作装饰分隔，控件边界统一用 `--muted`，保证非文本对比度不低于 3:1。
- 文件页不使用阴影；768 档抽屉只加 `--overlay-scrim` 遮罩与 1px 左边框，不加投影，与 `DESIGN.md` 第 4 节「阴影只给浮层」的收敛口径一致。
- 动效为零：文件页没有过渡与动画，骨架为静态占位，不闪烁；减少动效偏好下时长 0s。
- 文本放大到 200% 时，行高随内容增长、面板横向不滚动、文件名单行省略并把完整名称放进 `title` 与可访问名称；不出现文字重叠与横向滚动。
- 375 档右栏不渲染，文件页入口不出现，沿用 `DESIGN.md` 第 4 节 Mobile 与 `FP-F01-008` 的口径；本次不提供移动端替代入口，登记为 D-01。
- 文案以 TXT 表为准，前端不得改写；接口 400 与 404 的文案由后端保持，404 前端展示同一文案「会话不存在」，400 不在界面渲染原文。
- 文件页接入右栏时不得改动既有「交付物」标签的内容与最多 8 条的上限，也不得把「文件」与「交付物」合并。

## 二、设计点与页面、交互说明

### 设计点承接表

| 需求点编号 | 设计点 | 页面或组件 | 交互说明 | 依赖 |
|---|---|---|---|---|
| `AC-FILE-001-01` | 入口固定在右栏第 4 个「文件」标签；进入即请求且筛选重置为全部；就绪态行数等于 files.length，计数取 total，两者必须相等 | COMP-F04-001、COMP-F04-002、COMP-F04-004 | 点击标签进入，先加载后就绪；再次点击同一标签不发请求；逐行文件名与接口 files 顺序一致，行数断言等于 total | `product.md` 的 `REQ-F04-001` 与 AC-01；接口 `total`；`FP-F01-009` 右栏壳 |
| `AC-FILE-001-02` | 每行两行信息：第一行名称与类型徽标，第二行大小与时间；大小按 B、KB、MB 保留 1 位小数，时间按本地 `YYYY-MM-DD HH:mm`；其余五个字段不渲染 | COMP-F04-004 | 行只读，无点击与悬停；四项文本逐行出现 | 接口九字段；本文格式表；CR-01 与 CR-02 |
| `AC-FILE-001-03` | 200 且 total 为 0 时显示首次空态，含标题、说明与刷新，不渲染计数与行；筛选为空是变体 | COMP-F04-005 | 空态随响应出现；刷新重新请求并进入加载态 | AC-03；页面状态表 |
| `AC-FILE-001-04` | 500、网络或解析失败显示可重试错误块；重试在途按钮禁用并显示「重试中…」；进入 1 次加重试 1 次等于 2 次请求 | COMP-F04-006 | 点击重试再发 1 次同筛选请求；成功落就绪或空态，失败回错误态；禁用期间点击不新增请求 | AC-04；请求计数口径 |
| `AC-FILE-001-05` | 类型下拉只有全部、产物、上传、工作区四项，值为空串、artifact、upload、workspace；DOM 不出现 docx；400 界面不可达，按兜底错误块处理 | COMP-F04-003、COMP-F04-006 | 选择合法值发 1 次带 kind 请求；非法值无法由界面产生 | AC-05；`product.md` 约束里的 400 文案由后端保持 |
| `AC-FILE-001-06` | 404 显示不可恢复错误块，标题「会话不存在」、说明与返回概览；不渲染空态与行 | COMP-F04-006 | 返回概览切换标签并卸载面板，焦点回到概览标签 | AC-06；接口 404 文案 |

### 交给架构的输入

- 接口沿用 `GET /api/sessions/{id}/files`，不改路径、参数与九个字段；400 与 404 的状态码与文案由后端保持，前端不改写。
- 取全约束：文件页一次请求返回的 `files` 行数必须等于 `total`，本页不提供分页控件与「加载更多」；`tech.md` 写明取全方式，例如把 `pageSize` 取到覆盖 `total` 或不分页，不得让前端在第一页截断。
- 请求参数与计数：筛选为全部时请求不带 `kind`，与 `AC-FILE-001-01` 观察的 `GET /api/sessions/S/files` 一致；筛选为三类之一时带 `kind=artifact|upload|workspace`；进入 1 次、重试加 1 次、切换筛选加 1 次；同一筛选只保留 1 个在途请求。
- 状态映射：200 且有文件为就绪；200 且 total 为 0 为首次空态或筛选空态；500、网络失败与解析失败为可重试错误；404 为会话不存在；400 为非法参数兜底；403 未定义，实现不得自行新增文案。
- DOM 契约：标签用 `data-file-tab` 与 `aria-selected`，面板用 `data-file-panel` 与 `data-state`，下拉用 `select[data-file-kind]`，行用 `li[data-file-row]`，空态用 `data-file-empty`，错误用 `data-file-error` 与 `data-variant`，恢复按钮用 `data-file-retry` 与 `data-file-back`，空态按钮用 `data-file-refresh` 与 `data-file-show-all`，768 抽屉与遮罩用 `data-file-drawer` 与 `data-file-scrim`；六条 AC 脚本按这些钩子取值。
- 下拉选项集合：`option` 数量恒为 4，值为空串、`artifact`、`upload`、`workspace`，文本为全部、产物、上传、工作区；程序性写入非法值时浏览器把值回退为合法值，页面不发出非法请求。
- 布局：375 档不渲染右栏；768 档抽屉宽 280、右偏移 40、遮罩右偏移 40；1180 与 1600 档内联面板宽 280；不新增路由，文件页挂在会话页右栏。
- 令牌：零新增、零改值；行高 56、粗指针 44、下拉宽 228、空态最小高 160、按钮最小宽 64 与 72 与 88 按本文视觉规则实现，不写进 `tokens.css`。

## 三、回写长期 spec 方案

### 回写目标章节

- 新建 `specs/contract/design/F04-文件与交付物/FP-F04-001.md`，章节与字段照 `docs/framework/templates/long-term/FP-design.md`，内容为本次定稿的页面与流程、组件与状态、令牌与可访问性、设计约束与待验证项，并首次登记组件编号 COMP-F04-001 至 COMP-F04-006。
- 更新 `specs/contract/design/F04-文件与交付物/INDEX.md`：把 `FP-F04-001` 的本角色材料由 `N/A` 改为指向 `FP-F04-001.md`，修改本节范围说明，版本由 `v1.0` 升为 `v1.1`，最近变更号写 `CHG-FILE-157`，更新时间写 `2026-12-11`，变更历史追加一行。
- 更新 `specs/contract/design/INDEX.md`：把 F04 行的「6 个功能点，全部 N/A」改为「6 个功能点，其中 FP-F04-001 有设计材料，其余 5 个 N/A」，版本由 `v1.0` 升为 `v1.1`，最近变更号写 `CHG-FILE-157`，更新时间写 `2026-12-11`，变更历史追加一行。
- 不改其它分类的 `INDEX.md`，不改 F01 的既有条目；F04 分类其余 5 个功能点继续保持 `N/A`。

### 待验证的设计决策

| 编号 | 决策或例外 | 确认人 | 验证结果落地 |
|---|---|---|---|
| D-01 | 375 档右栏不渲染，文件页入口不出现，本次不做移动端替代入口 | 确认人：用户，依据 `DESIGN.md` 第 4 节 Mobile 与 `FP-F01-008` | 验证结果落地：`specs/changes/CHG-FILE-157/design.md` 的「页面与流程」断点表与 `specs/contract/design/F04-文件与交付物/FP-F04-001.md` 的「页面与流程」节，375 乘 812 截图中入口不出现 |
| D-02 | 竖条标签 32 乘 32、粗指针 40 乘 40，低于 44 乘 44 的触控目标，按 WCAG 2.5.8 的 24 乘 24 下限放行 | 确认人：用户，视觉与触控目标例外 | 验证结果落地：本文「令牌与可访问性」的目标尺寸表首行与 G-04 至 G-07，`specs/changes/CHG-FILE-157/test.md` 用例矩阵按 G-04 与 G-06 取证 |
| D-03 | 768 档文件页是模态抽屉，使用 `role="dialog"`、`aria-modal`、焦点圈定与 Esc、遮罩、关闭三出口 | 确认人：产品 owner，交互形态 | 验证结果落地：本文「页面与流程」的退出与中断说明、COMP-F04-002 的矩阵行，`specs/changes/CHG-FILE-157/test.md` 的键盘路径用例 |
| D-04 | 每次进入文件页把筛选重置为全部并重新请求，筛选不跨入口记忆 | 确认人：产品 owner，行为口径，保证 AC-01 的行数关系在入口可复现 | 验证结果落地：本文「页面与流程」主流程第 1 步与 AC-FILE-001-01 承接行，`scripts/ac/AC-FILE-001-01.mjs` 的期望值 |
| D-05 | 大小按 B、KB、MB 保留 1 位小数，时间按 `YYYY-MM-DD HH:mm` 本地时间，类型按 kind 的中文标签 | 确认人：产品 owner，AC-02 的观察口径 | 验证结果落地：本文「空态、加载、错误与权限」的格式表与 AC-FILE-001-02 承接行，`scripts/ac/AC-FILE-001-02.mjs` 的容差 0.1 |
| D-06 | 400 在界面不可达，只做兜底错误块，不渲染接口原文 | 确认人：产品 owner，接口拒绝口径 | 验证结果落地：本文「空态、加载、错误与权限」的错误表第三类与 AC-FILE-001-05 承接行，`scripts/ac/AC-FILE-001-05.mjs` 只断言接口与 DOM 选项 |

### 回写验收

- 新建的 `FP-F04-001.md` 章节与 `docs/framework/templates/long-term/FP-design.md` 逐项对应，组件编号、状态矩阵与令牌镜像与本文一致。
- `specs/contract/design/F04-文件与交付物/INDEX.md` 与 `specs/contract/design/INDEX.md` 的版本、最近变更号、更新时间与变更历史行一致，F04 其余 5 个功能点仍为 `N/A`。
- 令牌镜像 35 项与 `frontend/src/styles/tokens.css` 同名同值，`token-change.md` 仍为 `N/A` 并保留批准人，不新增令牌。
- 四档断点口径与 `DESIGN.md` 第 4 节、`FP-F01-008` 一致，375 档例外在 `FP-F04-001.md` 中标为 D-01。
- 可访问性七项在 `FP-F04-001.md` 中保留「待验证」，直到有实现证据；证据位置指向 `frontend/review/CHG-FILE-157/` 与 `test.md` 的用例矩阵。
- 回写证据为阶段三回写后的两份 `INDEX.md` 与 `FP-F04-001.md` 路径，回写由设计在阶段三执行，结论交验收复核。

## 自证

- 识别命令：本次自证只跑一条只读脚本 `.tmp/CHG-FILE-157/design-selfcheck.ps1`，参数为本文件路径与令牌源 `frontend/src/styles/tokens.css`，命令为 `powershell.exe -NoProfile -ExecutionPolicy Bypass -File E:\dsh_home\workspaces\agent\.tmp\CHG-FILE-157\design-selfcheck.ps1 -Path E:\dsh_home\workspaces\agent\specs\changes\CHG-FILE-157\design.md -Tokens E:\dsh_home\workspaces\agent\frontend\src\styles\tokens.css`，脚本不写交付物，只写日志；结构核对、令牌镜像比对与对比度计算都由这一条脚本完成。
- 本次真跑：2026-12-11 在工作区根执行上述命令，退出码 0。
- 实际输出摘要：27 项逐条为 PASS，无 FAIL 行，摘要行以 `SUMMARY checks=27 pass=27 fail=0` 报告，末行以 `RESULT PASS 27/27` 报告。
- 逐条核对断言：首部五字段与 `product.md` 的 SHA256 实测一致；模板三部分与十二个子节顺序正确；六条 AC 各占一行；六个组件各八态共 48 行；状态转移 20 行且含「保持原状态」；视觉规则 88 行七项齐全，断点只取 375、768、1180、1600，选择器不含类名、ID 与中文；令牌镜像 35 项与令牌源同名同值；对比度 14 行计算值与声明一致且全部达到声明阈值；可访问性七项齐全并含 1.4.3、1.4.11、2.4.11 与 2.5.8；待验证决策 6 条均含确认人与验证结果落地；令牌变更结论为 `N/A` 且有批准人；文件为 UTF-8 无 BOM、LF 换行；变更目录只有 `product.md`、`requirement.md` 与 `design.md`。
- 证据落点：完整输出写入 `.tmp/CHG-FILE-157/design-selfcheck.log`，编码 UTF-8 无 BOM；自证脚本与草稿只放 `.tmp/CHG-FILE-157/`，不进变更目录。
- 补充自检：文案按 TXT 表逐字核对，语义结构按标题层级、地标与 `role` 核对，键盘路径按按键表核对；未产出的实现证据在可访问性表内标「待验证」，不写通过。
