# 变更设计 spec · CHG-FILE-151

| 字段 | 取值 |
|---|---|
| 变更号 | `CHG-FILE-151` |
| 文件类型 | `design` |
| owner 角色 | `设计` |
| 输入文件 | `specs/changes/CHG-FILE-151/product.md`、设计角色树入口 `specs/contract/design/INDEX.md`、分类 `specs/contract/design/F04-文件与交付物/INDEX.md`、相关分类 `specs/contract/design/F01-会话与消息/INDEX.md`、`frontend/src/styles/tokens.css` |
| 输入文件 sha256 | `specs/changes/CHG-FILE-151/product.md` = `87a497ca0ba8421ffc7d62126e9482eae564ed1efd4a0afb6e210e9fab969312` |
| 更新时间 | `2026-12-11` |

## 一、总体方案

### 设计依据

- 产品结论：`specs/changes/CHG-FILE-151/product.md` 第二节的需求点 `REQ-F04-001` 与六条验收标准 `AC-FILE-001-01` 至 `AC-FILE-001-06`。本设计只接住这六条，不新增产品未定的功能。
- 入口裁决：产品 spec 的「用户可见行为与结果」与 `AC-FILE-001-01` 把入口固定在会话右栏「文件」标签，裁决日期 2026-11-22，见 `product.md:56`。本次不改入口位置。
- 沿用的长期设计结论：`FP-F01-008` 规定右栏由 40 宽图标条与 280 内容区组成，窄屏不渲染右栏；`FP-F01-009` 规定概览、任务、交付物三个标签共用 280 内容区加 40 竖条，整栏只读。本次「文件」加为竖条第 4 项，右栏总宽 320、内容区 280 与竖条 40 三项不变。
- 沿用的令牌：`frontend/src/styles/tokens.css` 的纸面、墨色、强调、状态色、字号、间距与右栏尺寸令牌，逐项镜像见「令牌与可访问性」。
- 沿用的工程标准：空态、加载、错误、权限四类状态与四档断点取自 `docs/framework/domains/product-design.md` 第五、七节；可访问性七项、阈值与 WCAG 条目取自同一文件第六节。
- 待确认项：无。产品 spec 的「待确认」一节为空，本 spec 不留开放问题。

### 设计目标与原则

- 目标一：用户从右栏竖条第 4 个「文件」标签进入文件页后，一次看到该会话的产物、上传与工作区文件，入口不新增导航层，不压缩会话内容区宽度。
- 目标二：每行在一次扫视内读完文件名、大小、类型与时间，长文件名单行省略，面板内不出现横向滚动。
- 目标三：加载、就绪、首次为空、筛选为空、可恢复错误、会话不存在六种结果各有固定节点、固定文案与固定恢复入口，能按选择器逐条断言。
- 目标四：本次令牌变更为零，颜色、字号、间距与尺寸全部取自 `tokens.css` 现有令牌。
- 原则一：复用优先。右栏壳、竖条按钮、表单控件与状态块能扩展就不新建；右栏没有行式文件列表，这一项按新建登记并说明理由。
- 原则二：文件页只读。本次不提供预览、下载、上传与生成入口，不越过产品 spec 的非目标。
- 原则三：四档断点只改右栏的常驻与浮层形态，沿用右栏壳现有分界，不新增临时档位。

### 页面与流程

- 页面：会话页右栏的「文件」标签面板，根节点为 `[data-file-page]`，用途是列出当前会话的产物、上传与工作区文件。文件页不单独占路由，容器与路由命名由架构在 `frontend.md` 定。
- 入口：右栏竖条（`nav[aria-label="右栏导航"]`）第 4 个图标按钮，可访问名称「文件」，与「概览」「任务」「交付物」同尺寸、同基线、同排列顺序。点击后按钮进入选中态（图标 `--accent`、底 `--accent-soft`、`aria-current="page"`），面板头显示「文件」。
- 主流程：点击「文件」→ 面板挂载并发起 1 次列表请求 → 进入加载态（3 行骨架）→ 响应到达后按结果进入就绪、首次为空、筛选为空、可恢复错误或会话不存在。
- 筛选分支：就绪、首次为空或筛选为空时更改「文件类型筛选」，发起 1 次新请求并重新进入加载态；返回 0 行且筛选不是「全部」时显示筛选为空，主行动「查看全部文件」把筛选清回「全部」并再请求 1 次。
- 恢复分支：可恢复错误（HTTP 500、网络失败或请求超过 10 秒）点击「重试」重新请求 1 次；首次为空点击「刷新列表」重新请求 1 次；会话不存在不提供重试，提供「返回概览」。
- 退出：切换到其它标签、收起右栏或离开会话页都停止渲染文件面板。同一会话内保留已加载数据与筛选值，切回「文件」时不重复请求。
- 中断：切换会话时面板回到加载态、筛选回到「全部」、列表滚动置顶。请求进行中切换会话或更改筛选时，旧请求带序号，只有最新序号的响应可以写入列表与计数，迟到响应丢弃。
- 返回：会话不存在态点击「返回概览」切到概览标签；抽屉档（760 至 1023）按 Esc 关闭抽屉时，焦点先回到竖条的「文件」按钮。
- 只读：文件行不进入 Tab 序列，不响应点击、悬停与按下，不提供预览、下载与分页入口。

### 组件与状态

组件选型按复用、扩展、新建三值判断，编号在 F04 域内连续编，编号不复用。长期设计 spec 目前没有 F04 组件登记表，本次编号在变更 spec 登记，阶段三并入 `FP-F04-001.md`。

| 组件编号 | 组件名 | 选型 | 说明 |
|---|---|---|---|
| `COMP-F04-001` | 会话文件标签项 | 复用并扩展 | 复用右栏竖条按钮（32×32、圆角 6），只新增第 4 项，不改既有三项的尺寸、间距与顺序 |
| `COMP-F04-002` | 会话文件类型筛选 | 复用并扩展 | 复用现有下拉控件的 32 高、6 圆角与 12 号字，把描边色从 `--line` 扩展为 `--muted`，满足 1.4.11 的非文本 3:1 |
| `COMP-F04-003` | 会话文件列表 | 新建 | 右栏没有行式文件列表；任务卡与 30 高单行的交付物行都不承担「两行四字段、只读、长名可省略」的语义，不能复用 |
| `COMP-F04-004` | 会话文件行 | 新建 | 两行式只读行，行内含文件名、大小、类型与时间四个字段节点 |
| `COMP-F04-005` | 会话文件状态块 | 复用并扩展 | 复用右栏状态块的间距与字号，新增首次为空、筛选为空、可恢复错误、会话不存在四个变体 |
| `COMP-F04-006` | 状态块主按钮 | 复用并扩展 | 复用现有描边按钮样式，尺寸扩为最小 88×44，满足 2.5.8 的触控目标 |

组件八态与视觉差异如下。某组件不该有某态时写「不适用」并给理由，不留空。

| 组件 | 默认 | 悬停 | 聚焦 | 按下 | 禁用 | 加载 | 空 | 错误 |
|---|---|---|---|---|---|---|---|---|
| `COMP-F04-001` 标签项 | 32×32、圆角 6、图标 20×20、颜色 `--faint`、透明底 | 不适用：既有竖条按钮不定义悬停反馈，本次与三项保持一致，避免四项观感分裂 | `:focus-visible` 轮廓 2px `--accent`、偏移 2px | 不适用：点击后立即进入选中态，选中态就是按下反馈，不叠第二层样式 | 不适用：会话不存在时仍可点击进入面板并看到「会话不存在」，不禁用 | 不适用：标签本身不加载数据 | 不适用：空态在面板内呈现 | 不适用：错误在面板内呈现 |
| `COMP-F04-002` 类型筛选 | 宽 252、高 32、1px `--muted` 描边、圆角 6、底 `--surface`、文字 12px `--ink`，默认选「全部」 | 描边改 `--accent` | `:focus-visible` 轮廓 2px `--accent`、偏移 2px | 底 `--surface-2`、描边 `--accent`，表示原生下拉展开中的指针态 | 加载、可恢复错误、会话不存在三态置 disabled，文字 `--muted`、底 `--surface-2`、光标 not-allowed | 用禁用表达，不再叠第二种视觉 | 不适用 | 不适用 |
| `COMP-F04-003` 文件列表 | 渲染 N 行，纵向滚动，横向裁切 | 不适用：容器无悬停反馈，行不响应悬停 | 不适用：容器不进入 Tab 序列 | 不适用 | 不适用 | `[data-file-page][data-state="loading"]`，3 行骨架，`aria-busy="true"` | `[data-file-page][data-state="empty"]` 或 `data-state="empty-filtered"` | `[data-file-page][data-state="error"]` 或 `data-state="not-found"` |
| `COMP-F04-004` 文件行 | 两行；文件名 13px/18px `--ink` 单行省略；元信息 11px/14px `--muted`，依次为大小、类型、时间；行高 48、内边距上下 8 左右 12、下边框 1px `--line-soft` | 不适用：行只读，不做悬停高亮，避免误导可点击 | 不适用：行不获焦，不进入 Tab 序列 | 不适用 | 不适用 | 不适用：加载由骨架行表示 | 不适用 | 不适用 |
| `COMP-F04-005` 状态块 | 四个变体各有标题、说明与一个主行动；内边距上下 24 左右 12；标题 13px `--ink`，说明 12px `--muted` | 不适用 | 不适用：块本身不获焦 | 不适用 | 不适用 | 不适用：加载态用骨架行，不用状态块 | 首次为空与筛选为空两个变体就是本块的空态 | 可恢复错误与会话不存在两个变体就是本块的错误态 |
| `COMP-F04-006` 状态块主按钮 | 1px `--accent` 描边、底 `--surface`、文字 `--accent` 12px、最小 88×44、圆角 6 | 底 `--accent-soft`、文字 `--accent` | `:focus-visible` 轮廓 2px `--accent`、偏移 2px | 底 `--accent-soft`，叠加 1px `--accent` 内描边，视觉边框 2px | 不适用：点击后状态整体切到加载态，按钮从 DOM 移除，没有禁用渲染 | 不适用：同上 | 不适用 | 不适用 |

状态转移关系逐行写事件、前置状态、目标状态与副作用，未定义的事件一律保持原状态。

| 事件 | 前置状态 | 目标状态 | 副作用 |
|---|---|---|---|
| 点击「文件」标签，本会话首次进入 | 未挂载 | 加载 | 请求计数加 1；筛选为「全部」；滚动置顶 |
| 点击「文件」标签，本会话已加载过 | 未挂载 | 上次结果 | 不发请求，保留筛选与滚动位置 |
| 请求成功且 total 大于 0 | 加载 | 就绪 | 写入文件行，显示「共 N 个」 |
| 请求成功且 total 为 0 且筛选为「全部」 | 加载 | 首次为空 | 文件行 0，不渲染总数节点 |
| 请求成功且 total 为 0 且筛选非「全部」 | 加载 | 筛选为空 | 文件行 0，不渲染总数节点 |
| 请求失败为 500、网络失败或超过 10 秒 | 加载 | 可恢复错误 | 文件行 0，不渲染总数节点，筛选禁用，重试按钮可聚焦 |
| 请求失败为 404 | 加载 | 会话不存在 | 标题「会话不存在」，不渲染空态节点，返回按钮可聚焦 |
| 点击「重试」 | 可恢复错误 | 加载 | 请求计数加 1 |
| 点击「刷新列表」 | 首次为空 | 加载 | 请求计数加 1 |
| 点击「查看全部文件」 | 筛选为空 | 加载 | 筛选回到「全部」，请求计数加 1 |
| 更改类型筛选 | 就绪、首次为空或筛选为空 | 加载 | 请求计数加 1 |
| 更改类型筛选 | 可恢复错误、会话不存在 | 保持原状态 | 控件已禁用，非法事件不改变界面 |
| 切换会话 | 任意 | 加载 | 筛选重置为「全部」，滚动置顶，旧响应按序号丢弃 |
| 切换到其它标签或收起右栏 | 任意 | 保持原状态 | 停止渲染，已加载数据保留 |
| 点击「返回概览」 | 会话不存在 | 离开文件页 | 切到概览标签；抽屉存在时焦点先回竖条的「文件」按钮 |

界面断言用于前端取证与验收复看，状态切换后按选择器逐条核对。

- `A-01` 加载态：`[data-file-page][data-state="loading"]` 出现 1 个，`[data-file-skeleton]` 为 3 个，`[data-file-row]` 为 0 个，`[data-file-filter]` 的 disabled 为 true。
- `A-02` 就绪态：`[data-file-row]` 数量等于本次响应的 files 长度，每行同时存在 `[data-file-name]`、`[data-file-meta]`、`[data-file-size]`、`[data-file-kind]`、`[data-file-time]`。
- `A-03` 计数：就绪且 total 大于 0 时 `[data-file-total]` 文本匹配 `^共 \d+ 个$`；首次为空、筛选为空、加载、可恢复错误与会话不存在五态该节点不存在。
- `A-04` 首次为空：`[data-file-page][data-state="empty"]` 出现 1 个，`[data-file-empty][data-variant="first"]` 的标题文本精确等于「这个会话还没有文件」，`[data-file-row]` 为 0 个，`[data-file-total]` 不存在。
- `A-05` 筛选为空：`[data-file-page][data-state="empty-filtered"]` 出现 1 个，`[data-file-empty][data-variant="filtered"]` 存在，`[data-file-clear]` 存在，`[data-file-row]` 为 0 个。
- `A-06` 可恢复错误：`[data-file-error]` 出现 1 个，标题文本精确等于「文件加载失败」，`[data-file-retry]` 存在且可聚焦，`[data-file-row]` 为 0 个。
- `A-07` 会话不存在：`[data-file-not-found]` 出现 1 个，标题文本精确等于「会话不存在」，`[data-file-empty]` 不存在，`[data-file-back]` 存在。
- `A-08` 筛选选项：`[data-file-filter] option` 的 value 集合等于空字符串、artifact、upload、workspace 四个值，可见文本依次为「全部」「产物」「上传」「工作区文件」，不出现 docx 或其它值。
- `A-09` 大小：`[data-file-size]` 文本匹配 `^\d+\.\d (B|KB|MB)$`，与接口 size 的换算值之差不超过 0.1。
- `A-10` 时间：`[data-file-time]` 与当前同年时匹配 `^\d{2}-\d{2} \d{2}:\d{2}$`，跨年时匹配 `^\d{4}-\d{2}-\d{2} \d{2}:\d{2}$`。
- `A-11` 选中态：点击「文件」后 `nav[aria-label="右栏导航"] button[aria-label="文件"]` 的 `aria-current` 为 page，其余三个竖条按钮不带 `aria-current`。
- `A-12` 焦点顺序：按 Tab 依次经过四个竖条按钮、收起按钮、`[data-file-filter]` 与当前状态的主按钮，文件行不停留。
- `A-13` 无横向滚动：`[data-file-list]` 的 scrollWidth 不大于 clientWidth。
- `A-14` 请求次数：进入文件页后列表接口计数为 1，点击「重试」后为 2。

### 空态、加载、错误与权限

- 空态（首次为空）：触发条件为请求成功、筛选为「全部」、total 为 0。渲染 `[data-file-empty][data-variant="first"]`，标题「这个会话还没有文件」，说明「产物、上传与工作区文件会出现在这里。」，主行动「刷新列表」；文件行 0，`[data-file-total]` 不渲染。主行动来自 `docs/framework/domains/product-design.md` 第七节对空态的要求。
- 空态（筛选为空）：触发条件为请求成功、筛选不是「全部」、total 为 0。渲染 `[data-file-empty][data-variant="filtered"]`，标题「该类型下暂无文件」，说明为「当前筛选：」后接当前中文类型名，主行动「查看全部文件」；文件行 0，不渲染总数。
- 空态（无权限）：不涉及。产品 spec 的验收标准与约束没有权限场景，本次不替产品补；重新评估条件为产品补权限验收标准、或架构在 `backend.md` 定义权限分支，任一成立时按 403 与 404 分开处理并补本状态。
- 加载（首屏）：触发条件为面板首次挂载或切换会话后的首次请求。渲染 `[data-file-loading]`，3 行骨架，每行高 48，骨架条用 `--surface-3`、圆角 4、无动画；容器 `aria-busy="true"`，`role="status"` 文本「文件加载中…」。
- 加载（区块）：触发条件为更改筛选、点击重试、点击刷新列表或点击查看全部文件。列表区整体换成骨架，筛选禁用，总数节点隐藏，响应到达后按结果进入对应态。
- 加载（操作）：触发条件为重试或主行动被点击。点击后按钮从 DOM 移除、状态整体切到加载态，因此不出现持久 busy 按钮，也不会重复提交。
- 错误（可恢复）：触发条件为 HTTP 500、网络失败或请求超过 10 秒未返回。渲染 `[data-file-error]`，标题「文件加载失败」，说明「请求没有成功，请稍后重试。」，行动「重试」；文件行 0，不渲染总数，不展示服务端错误码与原文。容器 `role="alert"`。
- 错误（不可恢复）：触发条件为 HTTP 404。渲染 `[data-file-not-found]`，标题逐字为「会话不存在」，说明「该会话可能已被删除。」，行动「返回概览」；文件行 0，不渲染空态节点，容器 `role="alert"`。
- 非法 kind：界面的类型筛选只提供「全部」与三个 kind 值，用户构造不出其它取值，界面不为它新增状态；若接口仍返回 400（例如缓存了旧筛选），按可恢复错误处理，不展示服务端原文。`AC-FILE-001-05` 的 400 与文案由接口判定。
- 四类状态与组件八态的关系：八态描述单个组件可取的状态，四类状态描述面板整体的结果；两处使用同一套词（空、加载、错误、权限），不改名。404 不给重试、给返回入口，可恢复错误给重试，两者标题与说明不同。
- 固定文案如下，实现与验收逐字对照。

| 节点 | 文案 |
|---|---|
| 标签项 | 文件 |
| 类型筛选选项 | 全部、产物、上传、工作区文件 |
| 计数 | 共 N 个 |
| 空态标题 | 这个会话还没有文件 |
| 空态说明 | 产物、上传与工作区文件会出现在这里。 |
| 空态主行动 | 刷新列表 |
| 筛选为空标题 | 该类型下暂无文件 |
| 筛选为空说明 | 当前筛选：产物 |
| 筛选为空主行动 | 查看全部文件 |
| 可恢复错误标题 | 文件加载失败 |
| 可恢复错误说明 | 请求没有成功，请稍后重试。 |
| 可恢复错误行动 | 重试 |
| 会话不存在标题 | 会话不存在 |
| 会话不存在说明 | 该会话可能已被删除。 |
| 会话不存在行动 | 返回概览 |
| 加载播报 | 文件加载中… |

### 令牌与可访问性

令牌来源为 `frontend/src/styles/tokens.css`。下表按 DTCG 的 `$type` 与 `$value` 镜像本次用到的 29 个令牌，来源列写该文件行号。本次字号与断点不引入变化值，四档下的字号相同。

| 令牌名 | `$type` | `$value` | 来源 |
|---|---|---|---|
| `--surface` | `color` | `#FFFFFF` | `tokens.css:5` |
| `--surface-2` | `color` | `#F4F3EF` | `tokens.css:6` |
| `--surface-3` | `color` | `#EFEDE8` | `tokens.css:7` |
| `--line-soft` | `color` | `#EFEDE8` | `tokens.css:11` |
| `--ink` | `color` | `#16171B` | `tokens.css:14` |
| `--muted` | `color` | `#686B73` | `tokens.css:16` |
| `--faint` | `color` | `#9A9CA4` | `tokens.css:17` |
| `--accent` | `color` | `#3D3DE0` | `tokens.css:20` |
| `--accent-soft` | `color` | `#EEEEFC` | `tokens.css:21` |
| `--danger` | `color` | `#C43D49` | `tokens.css:27` |
| `--font-10` | `dimension` | `10px` | `tokens.css:99` |
| `--font-11` | `dimension` | `11px` | `tokens.css:101` |
| `--font-12` | `dimension` | `12px` | `tokens.css:102` |
| `--font-13` | `dimension` | `13px` | `tokens.css:104` |
| `--sp-4` | `dimension` | `4px` | `tokens.css:64` |
| `--sp-8` | `dimension` | `8px` | `tokens.css:65` |
| `--sp-12` | `dimension` | `12px` | `tokens.css:66` |
| `--sp-24` | `dimension` | `24px` | `tokens.css:69` |
| `--space-14` | `dimension` | `14px` | `tokens.css:157` |
| `--size-2` | `dimension` | `2px` | `tokens.css:110` |
| `--border-2` | `dimension` | `2px` | `tokens.css:153` |
| `--size-32` | `dimension` | `32px` | `tokens.css:123` |
| `--size-48` | `dimension` | `48px` | `tokens.css:126` |
| `--icon-20` | `dimension` | `20px` | `tokens.css:77` |
| `--r-4` | `dimension` | `4px` | `tokens.css:38` |
| `--r-6` | `dimension` | `6px` | `tokens.css:39` |
| `--rail` | `dimension` | `320px` | `tokens.css:175` |
| `--rail-task-panel` | `dimension` | `280px` | `tokens.css:176` |
| `--rail-strip` | `dimension` | `40px` | `tokens.css:177` |

令牌变更结论：本次不新增、不改值、不改作用域、不废弃，四项均不成立。按 `docs/framework/templates/engineering/token-change.md` 第 1 节的使用条件，四项都不成立时要在变更目录写 `N/A：<理由>` 与批准人；本节结论为 `N/A：界面全部沿用 tokens.css 现有令牌，没有令牌新增、改值、改作用域或废弃，因此没有需要评审的令牌变更`，批准人为设计 owner，批准形式为授权设计决定，令牌口径按同模板第 7 节由设计 owner 自证。据此不产出 `token-change.md`，判定记录在本节。影响面三句：受影响组件为 `COMP-F04-001` 至 `COMP-F04-006`，全部引用现有令牌，引用关系不变；受影响页面为会话页右栏文件标签面板，不新增路由；视觉基线不需要重采，因为没有令牌取值变化。

对比度按相对亮度公式计算，不按目视判断。下表 9 组中 7 组达标，1 组登记为既有壳缺口，1 组为装饰性占位不参与判定。

| 组合 | 前景 | 背景 | 用途 | 计算值 | 阈值 | WCAG 2.2 | 结论 |
|---|---|---|---|---|---|---|---|
| 1 | `--ink` | `--surface` | 文件名、状态块标题 | 17.91:1 | 4.5:1 | 1.4.3 | 达标 |
| 2 | `--muted` | `--surface` | 行元信息、状态块说明、面板计数 | 5.33:1 | 4.5:1 | 1.4.3 | 达标 |
| 3 | `--danger` | `--surface` | 可恢复错误标题 | 5.11:1 | 4.5:1 | 1.4.3 | 达标 |
| 4 | `--accent` | `--surface` | 主按钮文字 | 7.14:1 | 4.5:1 | 1.4.3 | 达标 |
| 5 | `--accent` | `--accent-soft` | 选中标签图标、按钮悬停文字 | 6.21:1 | 4.5:1（文字）、3:1（图标） | 1.4.3、1.4.11 | 达标 |
| 6 | `--accent` | `--surface` | 主按钮描边、焦点轮廓 | 7.14:1 | 3:1 | 1.4.11 | 达标 |
| 7 | `--muted` | `--surface` | 类型筛选描边 | 5.33:1 | 3:1 | 1.4.11 | 达标 |
| 8 | `--faint` | `--surface` | 竖条未选中图标，沿用既有三项同值 | 2.74:1 | 3:1 | 1.4.11 | 未达标，登记为既有壳缺口，本次不改 |
| 9 | `--surface-3` | `--surface` | 骨架条占位 | 1.17:1 | — | 1.4.11 | 装饰性占位，`aria-hidden`，不参与判定 |

可访问性七项逐项给结论与证据落点。未产出实测证据的项标「待验证」，不写「通过」。

| 项 | 结论 | 证据落点 | WCAG 2.2 |
|---|---|---|---|
| 键盘操作 | 焦点顺序与按键表已定；焦点序列实测待验证 | 本节键盘表；前端走查时补焦点序列记录 | 2.1.1、2.1.2、2.4.3 |
| 焦点可见 | 轮廓 2px、偏移 2px、`--accent` 对 `--surface` 7.14:1 已计算；可见面积不小于 90% 待验证 | 本节对比度表与几何规则 `G-14`、`G-15`；前端计算样式截图待补 | 2.4.7、2.4.11 |
| 可访问名称 | 四组可访问名称已定（竖条按钮、类型筛选、主按钮、加载播报）；无障碍树快照待验证 | 本节名称清单 | 4.1.2 |
| 对比度 | 正文最低 5.11:1；非文本项除 `--faint` 2.74:1 这一处既有壳缺口外最低 5.33:1，`--faint` 只用于竖条未选中图标且本次不改 | 本节对比度表与自证日志 | 1.4.3、1.4.11 |
| 错误识别 | 文案含原因与改法，`role="alert"` 播报，不靠颜色；DOM 与读屏实测待验证 | 本节固定文案表；前端无障碍树快照待补 | 3.3.1、3.3.3 |
| 减少动效 | 文件页无非必要动画，骨架静态、无过渡；计算样式实测待验证 | 几何规则 `G-57` 与断点表 | 2.3.3 |
| 目标尺寸 | 竖条 32×32、筛选高 32、主按钮 88×44，均不小于 24×24；桌面竖条未达 44×44，粗指针档由既有 `@media (pointer: coarse)` 规则放大到 44×44，登记为既有壳例外；实现后尺寸实测待验证 | 几何规则 `G-09`、`G-10`、`G-21`、`G-22`、`G-48`、`G-49`、`G-61` | 2.5.8 |

可访问名称清单：

- 竖条按钮：「文件」。
- 类型筛选：`aria-label="文件类型筛选"`。
- 主按钮：按所在状态取「重试」「刷新列表」「查看全部文件」「返回概览」。
- 加载播报：`role="status"` 加 `aria-live="polite"`，文本「文件加载中…」。

键盘与焦点顺序：

| 按键 | 焦点位置 | 行为 |
|---|---|---|
| Tab | 竖条 | 按 DOM 顺序经过「概览」「任务」「交付物」「文件」四个按钮，再进入收起按钮 |
| Tab | 面板 | 经过类型筛选，再经过当前状态的主按钮；文件行不停留 |
| Enter、Space | 竖条按钮或主按钮 | 激活当前元素；竖条按钮切换标签并展开面板 |
| 上、下方向键 | 类型筛选聚焦时 | 原生下拉在「全部」「产物」「上传」「工作区文件」之间选择，选择即发起请求 |
| Shift+Tab | 面板内 | 反向经过主按钮与类型筛选，回到竖条 |
| Esc | 抽屉档（760 至 1023） | 关闭抽屉，焦点回到竖条的「文件」按钮 |
| Esc | 常驻档（1024 及以上） | 不处理，保持原状态 |

屏幕阅读器结构：竖条为 `nav[aria-label="右栏导航"]`；「文件」按钮带 `aria-label="文件"`，选中时带 `aria-current="page"` 与 `aria-expanded="true"`；面板体沿用右栏的 `role="region"` 与 `aria-label`。加载态用 `role="status"` 与 `aria-live="polite"`，骨架节点 `aria-hidden="true"`；可恢复错误与会话不存在用 `role="alert"`。文件行按 `ul` 与 `li` 组织，文件名与元信息在同一条目内依次读出。

### 设计约束

- 约束一：右栏总宽 320 等于竖条 40 加面板 280，两者取自 `tokens.css` 的 `--rail-task-panel` 与 `--rail-strip`；竖条按钮 32×32 与面板头、面板脚沿用右栏壳（`FP-F01-009`）的现有尺寸，本次不改。
- 约束二：既有「概览」「任务」「交付物」三标签的名称、顺序、样式与行为不改，「文件」追加为第 4 项。
- 约束三：文件页只读，不实现预览、下载、上传、生成与分页（产品 spec 的非目标）。
- 约束四：所有颜色、字号、间距与圆角取自 `tokens.css`，不新增十六进制色值；`--faint` 只用于竖条未选中图标，不作正文文字色。
- 约束五：面板内不出现横向滚动；长文件名单行省略；200% 字号下文字不截断、不重叠，行高随文字放大。
- 约束六：竖条按钮 32×32 满足 2.5.8 的 24×24，未达 44×44；粗指针档由既有的 `@media (pointer: coarse)` 规则放大到 44×44，本次不改右栏壳尺寸。
- 兼容要求：概览四块折叠、任务卡详情、交付物截断规则不受影响；竖条新增一项后四项纵向排列，40 宽竖条不发生横向溢出。

四档断点登记如下。档位名取框架的 375、768、1180、1600 四个名称，分界取右栏壳现有实现（760 与 1024），断点之间只做流式收缩，不新增临时档位。

| 断点 | 视口范围 | 右栏呈现 | 布局变化 |
|---|---|---|---|
| `375` | 375 至 759 | 右栏整块不渲染，文件页入口在该档不可达 | 单列布局，无右栏导航，可见主操作 0 个 |
| `768` | 760 至 1023 | 竖条 40 常驻，面板以 280 浮层覆盖中栏，遮罩遮盖剩余区域，Esc 关闭 | 单列列表，导航为浮层，可见主操作 1 个 |
| `1180` | 1024 至 1599 | 常驻展开，320 等于 40 加 280，无遮罩 | 单列列表，导航常驻，可见主操作 1 个 |
| `1600` | 1600 及以上 | 同 1180，面板宽仍 280，不随视口加宽 | 单列列表，导航常驻，可见主操作 1 个 |

界面几何与视觉规则逐条给选择器、属性、数值、单位、断点、采样点与容差七项。选择器只用 `role` 与可访问名称或 `data-*` 属性，不用类名、ID 与结构位置。文件页元素在 375 档不渲染，因此断点列写 768、1180、1600。

| 规则编号 | 选择器 | 属性 | 数值 | 单位 | 断点 | 采样点 | 容差 |
|---|---|---|---|---|---|---|---|
| `G-01` | `aside[aria-label="会话右栏"]` | display | none | 关键字 | 375 | 计算样式 display | 完全相等 |
| `G-02` | `aside[aria-label="会话右栏"]` | width | 320 | px | 1180、1600 | 元素外框 rect.width | ±1px |
| `G-03` | `aside[aria-label="会话右栏"]` | width | 40 | px | 768 | 元素外框 rect.width | ±1px |
| `G-04` | `nav[aria-label="右栏导航"]` | width | 40 | px | 768、1180、1600 | 元素外框 rect.width | ±1px |
| `G-05` | `[data-rail-panel]` | width | 280 | px | 768、1180、1600 | 元素外框 rect.width | ±1px |
| `G-06` | `[data-rail-panel]` | position | fixed | 关键字 | 768 | 计算样式 position | 完全相等 |
| `G-07` | `[data-rail-panel]` | position | static | 关键字 | 1180、1600 | 计算样式 position | 完全相等 |
| `G-08` | `[data-file-page]` | display | block | 关键字 | 768、1180、1600 | 计算样式 display | 完全相等 |
| `G-09` | `nav[aria-label="右栏导航"] button[aria-label="文件"]` | width | 32 | px | 768、1180、1600 | 元素外框 rect.width | ±1px |
| `G-10` | `nav[aria-label="右栏导航"] button[aria-label="文件"]` | height | 32 | px | 768、1180、1600 | 元素外框 rect.height | ±1px |
| `G-11` | `nav[aria-label="右栏导航"] button[aria-label="文件"]` | color | #9A9CA4 | 色值 | 768、1180、1600 | 计算样式 color | 完全相等 |
| `G-12` | `nav[aria-label="右栏导航"] button[aria-label="文件"] svg` | width | 20 | px | 768、1180、1600 | 元素外框 rect.width | ±1px |
| `G-13` | `nav[aria-label="右栏导航"] button[aria-label="文件"] svg` | height | 20 | px | 768、1180、1600 | 元素外框 rect.height | ±1px |
| `G-14` | `nav[aria-label="右栏导航"] button[aria-label="文件"]:focus-visible` | outline-width | 2 | px | 768、1180、1600 | 计算样式 outline-width | ±0.5px |
| `G-15` | `nav[aria-label="右栏导航"] button[aria-label="文件"]:focus-visible` | outline-offset | 2 | px | 768、1180、1600 | 计算样式 outline-offset | ±0.5px |
| `G-16` | `nav[aria-label="右栏导航"] button[aria-label="文件"][aria-current="page"]` | background-color | #EEEEFC | 色值 | 768、1180、1600 | 计算样式 background-color | 完全相等 |
| `G-17` | `nav[aria-label="右栏导航"] button[aria-label="文件"][aria-current="page"]` | color | #3D3DE0 | 色值 | 768、1180、1600 | 计算样式 color | 完全相等 |
| `G-18` | `[data-file-filter-row]` | height | 40 | px | 768、1180、1600 | 元素外框 rect.height | ±1px |
| `G-19` | `[data-file-filter-row]` | border-bottom-width | 1 | px | 768、1180、1600 | 计算样式 border-bottom-width | 0 |
| `G-20` | `[data-file-filter-row]` | border-bottom-color | #EFEDE8 | 色值 | 768、1180、1600 | 计算样式 border-bottom-color | 完全相等 |
| `G-21` | `[data-file-filter]` | width | 252 | px | 768、1180、1600 | 元素外框 rect.width | ±2px |
| `G-22` | `[data-file-filter]` | height | 32 | px | 768、1180、1600 | 元素外框 rect.height | ±1px |
| `G-23` | `[data-file-filter]` | border-top-width | 1 | px | 768、1180、1600 | 计算样式 border-top-width | 0 |
| `G-24` | `[data-file-filter]` | border-top-color | #686B73 | 色值 | 768、1180、1600 | 计算样式 border-top-color | 完全相等 |
| `G-25` | `[data-file-filter]` | font-size | 12 | px | 768、1180、1600 | 计算样式 font-size | 0 |
| `G-26` | `[data-file-filter]:focus-visible` | outline-width | 2 | px | 768、1180、1600 | 计算样式 outline-width | ±0.5px |
| `G-27` | `[data-file-filter]:focus-visible` | outline-offset | 2 | px | 768、1180、1600 | 计算样式 outline-offset | ±0.5px |
| `G-28` | `[data-file-total]` | font-size | 10 | px | 768、1180、1600 | 计算样式 font-size | 0 |
| `G-29` | `[data-file-total]` | color | #686B73 | 色值 | 768、1180、1600 | 计算样式 color | 完全相等 |
| `G-30` | `[data-file-list]` | overflow-x | hidden | 关键字 | 768、1180、1600 | 计算样式 overflow-x | 完全相等 |
| `G-31` | `[data-file-list]` | overflow-y | auto | 关键字 | 768、1180、1600 | 计算样式 overflow-y | 完全相等 |
| `G-32` | `[data-file-row]` | height | 48 | px | 768、1180、1600 | 元素外框 rect.height | ±1px |
| `G-33` | `[data-file-row]` | padding-top | 8 | px | 768、1180、1600 | 计算样式 padding-top | ±1px |
| `G-34` | `[data-file-row]` | padding-left | 12 | px | 768、1180、1600 | 计算样式 padding-left | ±1px |
| `G-35` | `[data-file-row]` | border-bottom-width | 1 | px | 768、1180、1600 | 计算样式 border-bottom-width | 0 |
| `G-36` | `[data-file-row]` | border-bottom-color | #EFEDE8 | 色值 | 768、1180、1600 | 计算样式 border-bottom-color | 完全相等 |
| `G-37` | `[data-file-name]` | font-size | 13 | px | 768、1180、1600 | 计算样式 font-size | 0 |
| `G-38` | `[data-file-name]` | line-height | 18 | px | 768、1180、1600 | 计算样式 line-height | ±1px |
| `G-39` | `[data-file-name]` | text-overflow | ellipsis | 关键字 | 768、1180、1600 | 计算样式 text-overflow | 完全相等 |
| `G-40` | `[data-file-name]` | white-space | nowrap | 关键字 | 768、1180、1600 | 计算样式 white-space | 完全相等 |
| `G-41` | `[data-file-meta]` | font-size | 11 | px | 768、1180、1600 | 计算样式 font-size | 0 |
| `G-42` | `[data-file-meta]` | line-height | 14 | px | 768、1180、1600 | 计算样式 line-height | ±1px |
| `G-43` | `[data-file-meta]` | color | #686B73 | 色值 | 768、1180、1600 | 计算样式 color | 完全相等 |
| `G-44` | `[data-file-size]` | font-variant-numeric | tabular-nums | 关键字 | 768、1180、1600 | 计算样式 font-variant-numeric | 完全相等 |
| `G-45` | `[data-file-state-title]` | font-size | 13 | px | 768、1180、1600 | 计算样式 font-size | 0 |
| `G-46` | `[data-file-state-desc]` | font-size | 12 | px | 768、1180、1600 | 计算样式 font-size | 0 |
| `G-47` | `[data-file-state-desc]` | color | #686B73 | 色值 | 768、1180、1600 | 计算样式 color | 完全相等 |
| `G-48` | `[data-file-state-action]` | min-width | 88 | px | 768、1180、1600 | 元素外框 rect.width | ±1px |
| `G-49` | `[data-file-state-action]` | min-height | 44 | px | 768、1180、1600 | 元素外框 rect.height | ±1px |
| `G-50` | `[data-file-state-action]` | border-top-width | 1 | px | 768、1180、1600 | 计算样式 border-top-width | 0 |
| `G-51` | `[data-file-state-action]` | border-top-color | #3D3DE0 | 色值 | 768、1180、1600 | 计算样式 border-top-color | 完全相等 |
| `G-52` | `[data-file-state-action]` | color | #3D3DE0 | 色值 | 768、1180、1600 | 计算样式 color | 完全相等 |
| `G-53` | `[data-file-state-action]:focus-visible` | outline-width | 2 | px | 768、1180、1600 | 计算样式 outline-width | ±0.5px |
| `G-54` | `[data-file-skeleton]` | height | 48 | px | 768、1180、1600 | 元素外框 rect.height | ±1px |
| `G-55` | `[data-file-skeleton-bar]` | height | 12 | px | 768、1180、1600 | 元素外框 rect.height | ±1px |
| `G-56` | `[data-file-skeleton-bar]` | background-color | #EFEDE8 | 色值 | 768、1180、1600 | 计算样式 background-color | 完全相等 |
| `G-57` | `[data-file-skeleton-bar]` | animation-name | none | 关键字 | 768、1180、1600 | 计算样式 animation-name | 完全相等 |
| `G-58` | `[data-file-error] [data-file-state-title]` | color | #C43D49 | 色值 | 768、1180、1600 | 计算样式 color | 完全相等 |
| `G-59` | `[data-file-empty]` | padding-top | 24 | px | 768、1180、1600 | 计算样式 padding-top | ±1px |
| `G-60` | `[data-file-empty]` | padding-left | 12 | px | 768、1180、1600 | 计算样式 padding-left | ±1px |
| `G-61` | `nav[aria-label="右栏导航"] button[aria-label="文件"]` | width、height | 44 | px | 768、1180、1600（粗指针） | 元素外框 rect 配合 `matchMedia('(pointer: coarse)')` | ±1px |

大小与时间按下表渲染，同一列表只有一种精度与一种时间格式。

| 字段 | 条件 | 规则 | 示例 |
|---|---|---|---|
| 大小 | 小于 1024 字节 | 数值保留一位小数，单位 B | 512 显示为 `512.0 B` |
| 大小 | 1024 至 1048575 字节 | 除以 1024，保留一位小数，单位 KB | 1536 显示为 `1.5 KB` |
| 大小 | 不小于 1048576 字节 | 除以 1048576，保留一位小数，单位 MB | 1572864 显示为 `1.5 MB` |
| 大小 | 缺失或非数值 | 显示一个短横线，不中断列表 | 空值显示为 `—` |
| 类型 | kind 为 artifact、upload、workspace | 分别显示「产物」「上传」「工作区文件」 | artifact 显示为 `产物` |
| 类型 | kind 为其它取值 | 按原样显示，不中断列表 | 原值 |
| 时间 | createdAt 可解析且与当前同年 | 本地时区，格式 MM-DD HH:mm | `12-11 09:05` |
| 时间 | createdAt 可解析且跨年 | 本地时区，格式 YYYY-MM-DD HH:mm | `2025-12-11 09:05` |
| 时间 | createdAt 缺失或不可解析 | 显示一个短横线 | `—` |

## 二、设计点与页面、交互说明

### 设计点承接表

| 需求点编号 | 设计点 | 页面或组件 | 交互说明 | 依赖 |
|---|---|---|---|---|
| `REQ-F04-001` | `DP-FILE-01` 入口与条数 | `COMP-F04-001`、`COMP-F04-003` | 对应 `AC-FILE-001-01`；竖条第 4 项「文件」，点击进入面板；就绪后文件行数等于本次响应的 files 长度，行数与接口返回一致 | 右栏壳（`FP-F01-009`）与列表接口 |
| `REQ-F04-001` | `DP-FILE-02` 列表字段 | `COMP-F04-003`、`COMP-F04-004` | 对应 `AC-FILE-001-02`；两行式行，第一行文件名，第二行依次为大小、类型与时间；大小与时间按格式化表渲染；九个接口字段中界面消费 id、kind、name、size、createdAt 五个 | 接口九字段与 total |
| `REQ-F04-001` | `DP-FILE-03` 空态 | `COMP-F04-005`、`COMP-F04-006` | 对应 `AC-FILE-001-03`；total 为 0 且筛选为「全部」时渲染首次为空，文件行 0，不渲染总数节点；主行动「刷新列表」重新请求 | 接口 total 与 files |
| `REQ-F04-001` | `DP-FILE-04` 加载失败与重试 | `COMP-F04-005`、`COMP-F04-006` | 对应 `AC-FILE-001-04`；500、网络失败与 10 秒超时进入可恢复错误，文件行 0，筛选禁用；点击「重试」请求计数加 1，接口计数由 1 变 2 | 错误码到状态的映射 |
| `REQ-F04-001` | `DP-FILE-05` 类型筛选与非法 kind | `COMP-F04-002` | 对应 `AC-FILE-001-05`；下拉只有「全部」与三个 kind 值，界面无法产生非法 kind；接口 400 时界面按可恢复错误处理，不展示服务端原文 | 接口 400 与固定文案 |
| `REQ-F04-001` | `DP-FILE-06` 会话不存在 | `COMP-F04-005`、`COMP-F04-006` | 对应 `AC-FILE-001-06`；404 渲染标题「会话不存在」、说明与「返回概览」，不渲染空态节点，文件行 0 | 接口 404 与文案 |

### 交给架构的输入

- `tech.md`：文件页不新增路由，是会话页右栏的标签面板；请求次数语义为进入 1 次，重试、刷新列表、查看全部文件、更改筛选各加 1 次；错误映射为 500、网络失败与 10 秒超时进入可恢复错误，404 进入会话不存在，400 按可恢复错误处理且界面无法构造；kind 取值为空串（全部）或 artifact、upload、workspace；接口不分页时 total 与 files.length 相等，行数取 files.length、计数取 total，若后续分页导致两者不相等，按 `frontend.md` 的约定补加载入口。
- `frontend.md`：组件编号 `COMP-F04-001` 至 `COMP-F04-006`；本 spec 几何规则表的选择器列作为 `data-*` 契约；「组件与状态」的八态矩阵、状态转移表与断言 `A-01` 至 `A-14`；「空态、加载、错误与权限」的固定文案；大小与时间格式化表；键盘表、焦点顺序与 `aria-*` 契约；四档断点的常驻与浮层行为；竖条标签集合增加第 4 项 `files`，既有三项不变。
- `backend.md`：本 spec 不定义接口契约与错误码，只列界面接住现有接口所需的四个确认点。其一，total 与 files.length 是否恒等、是否有分页参数，若不恒等界面要补加载更多。其二，workspace 类的数据来源：产品 spec 要求三类聚合，若后端当前只聚合 artifact 与 upload，kind 取 workspace 会恒为空，需要产品与后端确认是否本次补齐。其三，size 为 0 或缺失、createdAt 缺失时的取值口径，界面按格式化表的短横线兜底。其四，previewUrl 与 downloadUrl 为空时是否影响列表字段完整性，本次界面不消费这两个字段。
- 交付给前端的界面事实只有一条来源：本 spec 与阶段三回写的 `FP-F04-001.md`，不另建组件清单文件。

## 三、回写长期 spec 方案

### 回写目标章节

- `specs/contract/design/F04-文件与交付物/INDEX.md`：功能点清单 `FP-F04-001` 一行由 `N/A：无现有设计材料，批准人：用户` 改为链接 `FP-F04-001.md`；首部版本由 `v1.0` 升为 `v1.1`，最近变更号改为 `CHG-FILE-151`，更新时间取回写当天；变更历史追加一行，三列依次写变更号、日期与摘要。
- 新建 `specs/contract/design/F04-文件与交付物/FP-F04-001.md`，按 `docs/framework/templates/long-term/FP-design.md` 的章节写摘要、页面与流程、交互、组件与状态、令牌与可访问性、验收标准与变更历史。本 spec 的界面几何与视觉规则表并入「组件与状态」一节，DTCG 镜像与七项结论并入「令牌与可访问性」一节，只保留当前有效内容。
- `specs/contract/design/INDEX.md`：分类清单的 F04 行材料由「6 个功能点，全部 N/A」改为「1 个功能点有材料，5 个 N/A」；首部版本由 `v1.0` 升为 `v1.1`，最近变更号与更新时间同上；变更历史追加一行。
- `specs/contract/design/F01-会话与消息/INDEX.md`：`FP-F01-009` 概要补一句「右栏标签由三个增为四个，文件为第 4 项，壳宽 320 与内容区 280 不变」；首部版本由 `v1.0` 升为 `v1.1`，最近变更号与更新时间同上；变更历史追加一行。
- 不新增功能点编号，顶层 `specs/contract/INDEX.md` 不需要注册新功能点。

### 待验证的设计决策

| 设计决策 | 验证方式 | 确认人 | 验证结果落地 | 影响 |
|---|---|---|---|---|
| 类型列显示 kind 的中文名 | 产品与用户视觉确认 | 产品 owner（展示口径）、设计 owner（文案） | `FP-F04-001.md`「组件与状态」的字段条与固定文案表；本 spec 的 `A-02`、`A-08` 同步复核 | 若要求显示 mime 子类型，行元信息、筛选选项与格式化表三处一起改 |
| 大小统一保留一位小数，B 档也写小数 | 与既有 `formatBytes` 的整数 B 档对照，前端确认是否新增页面级格式化 | 前端 owner（现状对照）、设计 owner（格式化口径） | `specs/changes/CHG-FILE-151/frontend.md` 的格式化函数结论与 `test.md` 的大小格式用例；设计口径并入 `FP-F04-001.md` 的大小格式化表 | 若改共享函数，交付物标签的文件大小显示会一起变，需要产品确认 |
| 375 档右栏不渲染导致文件页不可达 | 产品确认是否需要窄屏入口 | 产品 owner | `FP-F04-001.md`「页面与流程」的断点条；确认记录并入阶段三回写验收 | 若需要，另立变更补窄屏入口，本 spec 的断点表与约束六随之改 |
| workspace 类没有后端数据来源 | 后端与产品确认本次是否补齐 | 后端 owner（数据来源）、产品 owner（范围） | `specs/changes/CHG-FILE-151/backend.md` 的聚合确认点与 `FP-F04-001.md` 的筛选口径 | 若不补齐，筛选「工作区文件」恒为空，符合筛选为空态但不满足三类聚合的语义 |
| 竖条未选中图标 `--faint` 的 2.74:1 低于 1.4.11 | 设计评审确认是否随本次统一换色 | 设计 owner（设计评审） | `FP-F04-001.md`「令牌与可访问性」的对比度表与既有壳缺口登记；统一修复时另立变更并重采视觉基线 | 若统一修复，右栏四个图标一起改并重采视觉基线，超出本 spec 的令牌零变更结论 |
| 时间格式 MM-DD HH:mm 与跨年 YYYY-MM-DD HH:mm | 1180 与 1600 档截图走查 | 产品 owner（格式）、前端 owner（实现） | `specs/changes/CHG-FILE-151/test.md` 的时间格式用例与 `A-10`；结论并入 `FP-F04-001.md` 的格式化表 | 若产品要求完整日期，改格式化表一处 |
| 主按钮 44 高与既有 32 高按钮的观感 | 1180 档视觉走查 | 设计 owner（视觉走查）、前端 owner（实现） | `FP-F04-001.md`「组件与状态」的按钮尺寸条；走查记录并入阶段三回写验收 | 若偏高，降到 32 并登记 2.5.8 例外与批准人 |

### 回写验收

- 核对 `FP-F04-001.md` 的页面与流程、交互、组件与状态、令牌与可访问性、验收标准与本 spec 逐项一致，选择器与数值不出现两套。
- 核对 F04 分类 INDEX 与设计角色 INDEX 的版本次版本位加一、最近变更号为 `CHG-FILE-151`、更新时间取回写当天，两份变更历史各追加一行。
- 核对 F01 分类 INDEX 的 `FP-F01-009` 概要出现第 4 个标签，壳宽 320 与内容区 280 未变。
- 核对 `FP-F04-002` 至 `FP-F04-006` 仍为 `N/A`，未被本次回写改动。
- 证据位置：上述四个文件的变更历史表、功能点清单与 `FP-F04-001.md` 正文。

## 自证

- 识别命令：本步只做文档结构核对、令牌镜像比对、对比度计算与返工项核对，不跑构建、不跑测试。命令为工作区随附 Node 运行时执行 `.tmp/CHG-FILE-151/design-selfcheck.mjs`。
- 运行命令（日志以 UTF-8 无 BOM 写入，脚本输出与退出码一并落盘）：

```powershell
$script = "E:\dsh_home\workspaces\agent\.tmp\CHG-FILE-151\design-selfcheck.mjs"
$doc = "E:\dsh_home\workspaces\agent\specs\changes\CHG-FILE-151\design.md"
$log = "E:\dsh_home\workspaces\agent\.tmp\CHG-FILE-151\design-selfcheck.log"
$output = & "E:\dsh_home\dsh-runtimes\dsh-primary-runtime\dependencies\node\bin\node.exe" $script $doc 2>&1 | Out-String
$exit = $LASTEXITCODE
$output += "exitCode=$exit`n"
[System.IO.File]::WriteAllText($log, $output, [System.Text.UTF8Encoding]::new($false))
$output
exit $exit
```

- 实际输出摘要：结构核对 60 项与返工核对 7 项逐项 PASS，覆盖首部六字段与 `product.md` 的 sha256、三部分与十二个小节顺序、八态矩阵与状态转移表、断言 `A-01` 至 `A-14`、固定文案表、DTCG 令牌镜像与 `tokens.css` 同名同值、对比度九组计算、可访问性七项与 WCAG 条目、四档断点、几何规则表的七项与选择器合法性；返工项覆盖令牌 `N/A` 批准人、四组可访问名称、对比度口径与 `--faint` 既有壳缺口、目标尺寸的「待验证」与粗指针几何规则 `G-61`、待验证决策表的确认人与落地位置、自证路径。摘要 `checks=67 pass=67 fail=0`，退出码 0。
- 逐条核对断言：`A-01` 至 `A-14` 已写入「组件与状态」一节，前端取证按选择器逐条执行；对比度表的计算值与脚本输出一致；令牌镜像的来源行号与 `tokens.css` 实际行号一致；`product.md` 的 sha256 与首部登记值一致；几何表 61 行包含 `G-61` 粗指针 44×44 规则，待验证决策表 7 行均写确认人与验证结果落地。
- 证据落点：`.tmp/CHG-FILE-151/design-selfcheck.log`，脚本为同目录 `design-selfcheck.mjs`；日志编码为 UTF-8 无 BOM，无 BOM 前缀，首字节为 `0x50`（`PASS` 的 `P`）。自证脚本与日志放在 `.tmp`，不进变更目录。本轮未产出截图，视觉实测按「待验证的设计决策」在前端阶段补。
