# 变更设计 spec · CHG-FILE-147

| 字段 | 取值 |
|---|---|
| 变更号 | `CHG-FILE-147` |
| 文件类型 | `design` |
| owner 角色 | 设计 |
| 输入文件 | `specs/changes/CHG-FILE-147/product.md`（SHA256 `90FA520DF8724BFDABD1F0C5549521B6ACBD58F50664668B70FD580820CFCA6E`）、设计角色树入口 `specs/contract/design/INDEX.md`、分类 `specs/contract/design/F04-文件与交付物/INDEX.md` 与 `specs/contract/design/F01-会话与消息/INDEX.md`、变更设计模板 `docs/framework/templates/change/design.md`、令牌来源 `frontend/src/styles/tokens.css` |
| 更新时间 | `2026-12-11` |

## 一、总体方案

### 设计依据

- 产品结论：需求点 `REQ-F04-001` 与六条验收标准 `AC-FILE-001-01` 至 `AC-FILE-001-06`（来源：`specs/changes/CHG-FILE-147/product.md` 第二节）；范围、非目标与四条约束见同文件第一节「范围与非目标」「约束与依赖」。
- 长期设计结论：右栏为 40 宽图标条加 280 宽面板，面板头高 44、面板脚高 28，标签内容区独立滚动；竖条按钮 32×32、间距 4、顶部内边距 8（来源：`specs/contract/design/F01-会话与消息/INDEX.md` 的 `FP-F01-009` 与 `FP-F01-008`，源 spec `specs/design/P1-CONV/spec.md` §17.2）。
- 断点沿用同源 §17.10：视口 ≥1024 面板展开 280 加竖条 40，760–1023 为竖条加抽屉，小于 760 不渲染右栏；本页不新增第五档。
- F04 现状：`specs/contract/design/F04-文件与交付物/INDEX.md` 把 `FP-F04-001` 至 `FP-F04-006` 全部登记为 `N/A`，本次只为 `FP-F04-001` 建立文件页设计，其余 5 个功能点保持 `N/A`。
- 沿用与差异：右栏壳、竖条按钮、面板头脚、断点与切换时长沿用 `FP-F01-009` 的既有结论；差异是竖条按钮由三枚变四枚，第四枚为「文件」，文件页内容为新增。
- 待确认项：无，产品 spec 的「待确认」写为无。

### 设计目标与原则

- 目标：用户从会话右栏进入「文件」标签后，一次请求内看到该会话的产物、上传与工作区文件，每行同时给出文件名、大小、类型与时间，行数等于本次返回的文件条数（`AC-FILE-001-01`、`AC-FILE-001-02`）。
- 目标：空、加载失败、非法类型与会话不存在四种结果各有互斥界面，空态不显示总数，错误态给重试，会话不存在不给重试也不显示空态（`AC-FILE-001-03`、`AC-FILE-001-04`、`AC-FILE-001-06`）。
- 原则一：只扩展右栏壳，不新建页面与路由，不改变右栏 320 宽、断点、收起行为与既有三标签内容，文件页是会话页右栏内的第四个标签页。
- 原则二：列表按接口返回顺序渲染，前端不排序、不分组、不加汇总行，行数始终等于返回条数，避免顺序与时序断言随前端改动漂移。
- 原则三：四态互斥，同一时刻只渲染加载、就绪、空、错误、会话不存在中的一种；错误态不保留空态节点，空态不保留面板头计数与面板脚总数中的任何一处。
- 原则四：页面只读，不提供上传、预览、下载与行点击，不对文件行给悬停底色或手型指针；产品非目标中的上传、预览下载与工作区隔离不在本页出现。
- 原则五：颜色、字号、圆角与右栏几何全部取既有令牌与既有壳层数值，本次不新增、不改值、不改作用域、不废弃任何设计令牌。

### 页面与流程

- 页面：会话页右栏「文件」标签页，DOM 落点为 `div.insp-body#insp-panel[role="region"]` 内的 `section[data-testid="file-page"]`，可访问名称为「文件」。文件页不是独立路由，浏览器地址不随标签切换变化。
- 入口：唯一入口是 `nav.insp-rail[aria-label="右栏导航"]` 中第四枚按钮 `button[aria-label="文件"]`，位于「交付物」按钮之后；不新增顶栏按钮、菜单项、快捷键与 URL 直达入口。入口在右栏渲染的所有会话里都存在，有无文件都不隐藏。
- 主流程：点击「文件」按钮后，面板头显示「文件」与文件总数，面板脚显示「共 N 个文件」与更新时刻，筛选条显示「产物」「上传」「工作区」三枚类型片，列表按接口顺序渲染文件行；用户点击某枚类型片时发出带 `kind` 的请求，再次点击同一枚时清除筛选并发出不带 `kind` 的请求。
- 退出：点击其它标签切走，或点面板头右侧 26×26 收起按钮收起面板；760–1023 档点遮罩、点当前标签或按 Esc 收起抽屉。退出时保留当前筛选、列表滚动位置与已加载结果，不重新请求。
- 中断：请求进行中切走标签不取消请求，返回时已完成则直接渲染，仍在进行则保持骨架；切到另一会话时清空文件页并按新会话重新请求一次；刷新页面后右栏回到既有默认标签，文件标签不单独持久化。
- 返回：会话不存在（404）时显示「会话不存在」块与「返回概览」按钮，点击后切到「概览」标签并清空文件页状态；错误态（5xx）只给「重试」，不给返回入口。
- 断点：视口 ≥1024 时右栏展开为面板 280 加竖条 40，点击第四枚按钮直接切换面板内容；760–1023 时竖条常驻，点击「文件」按钮从右侧滑出抽屉，宽 `min(280, 100vw − 32)`，右贴竖条 40、顶贴 `.context` 下 8、底贴 Composer 顶减 8、圆角 10、阴影 `--shadow-pop`；小于 760 时右栏不渲染，「文件」按钮与文件页都不出现，本次不新增窄屏入口。
- 字号与字段布局在 ≥1024 与 760–1023 两档内一致：文件名 11.5px、元信息与计数 10.5px、类型徽标 10px，列表始终单列，不出现横向滚动。

### 组件与状态

组件按复用、扩展、新建三值登记。本次新建组件 0 个，扩展 4 个既有组件的变体，复用 5 个既有组件。组件编号取 `frontend/src/components/manifest.json` 的组件 `name`，项目组件库未分配数字编号，编号与名称同值且不复用。命中新增变体的四个组件按编号、变体、层级与截图路径四项登记。

| 编号 | 变体 | 选型 | 层级与说明 | 截图路径 |
|---|---|---|---|---|
| `RightPanel` | `files` | 扩展 | 右栏壳内第四个标签页容器，复用面板头、面板脚与独立滚动区 | 实现后补，阶段一记 `missing` |
| `List` | `file` | 扩展 | 文件页单列列表，沿用 `task`、`deliverable` 两个变体的行结构与分隔线 | 实现后补，阶段一记 `missing` |
| `DeliverableItem` | `file` | 扩展 | 文件行沿用 28×18 徽标加 11.5 文件名加 10.5 元信息的解剖结构，徽标语义改为文件类型，右侧操作区为空 | 实现后补，阶段一记 `missing` |
| `EmptyState` | `file` | 扩展 | 首次为空与筛选为空两套文案，含一个主行动 | 实现后补，阶段一记 `missing` |
| `ErrorState` | 不新增 | 复用 | 错误态容器沿用「错误文案加重试」的既有结构，文案与动作由本页传入 | 沿用既有基线 |
| `LoadingState` | 不新增 | 复用 | 加载态容器，文案为「文件列表加载中…」 | 沿用既有基线 |
| `Skeleton` | `line`、`block` | 复用 | 拼装 4 行骨架，不新建骨架组件 | 沿用既有基线 |
| `Button` | `secondary`、`sm` | 复用 | 重试、刷新、清除筛选、返回概览四个动作 | 沿用既有基线 |
| `Icon` | `16`、`18` | 复用 | 竖条「文件」按钮的单页文档图标，18×18、1.5 描边，与「交付物」的文件夹图标区分 | 沿用既有基线 |

状态矩阵覆盖默认、悬停、聚焦、按下、禁用、加载、空、错误八态。文件行与页面容器不是交互控件，其不适用的态写明理由，不留空。

「文件」标签按钮：

| 态 | 触发条件 | 可见结果 | 断言 |
|---|---|---|---|
| 默认 | 当前标签不是「文件」 | 透明底，18×18 文档图标取 `--faint`，无左缘竖条 | G-05、G-07、G-27 |
| 悬停 | 指针悬停按钮 | 底 `--surface-2`，图标转 `--ink-2` | G-27 |
| 聚焦 | Tab 聚焦到按钮 | 2px `--accent` 轮廓、偏移 2px，外加 `--focus` 光晕 | G-22 |
| 按下 | 点击后成为当前标签 | 底 `--accent-soft`，图标 `--accent`，左缘内 2px 处 2×18 `--accent` 竖条、上下各缩进 9 | G-26、G-27 |
| 禁用 | 不适用 | 文件标签在会话存在与否两种情况下都可点，会话不存在时进入并显示 404 块 | 不适用：入口始终可用 |
| 加载 | 不适用 | 加载由内容区骨架承担，按钮不显示进度环或禁用样式 | 不适用：加载态在内容区 |
| 空 | 不适用 | 空态由内容区承担 | 不适用：按钮不表达数据状态 |
| 错误 | 不适用 | 错误态由内容区承担 | 不适用：按钮不表达数据状态 |

类型筛选片：

| 态 | 触发条件 | 可见结果 | 断言 |
|---|---|---|---|
| 默认 | 该类型未被选中 | 透明底、1px `--line` 边框、`--ink-2` 文字 10.5px、字重 400、高 24px、圆角 6px、左右内边距 8px | G-14、G-15 |
| 悬停 | 指针悬停 | 底 `--surface-2`，边框保持 `--line` | G-14 |
| 聚焦 | Tab 聚焦 | 同 G-22 的焦点指示 | G-22 |
| 按下 | 点击一枚未选中的片 | 底 `--ink`、文字 `--paper`、边框 0、字重 600、`aria-pressed="true"` | G-15、G-28 |
| 禁用 | 不适用 | 请求在途时筛选片保持可点，避免 280 宽面板内出现禁用闪烁；每次点击只发一次请求，旧响应丢弃 | 不适用：不进入禁用态 |
| 加载 | 不适用 | 筛选片不显示加载态，加载由列表承担 | 不适用：加载态在列表 |
| 空 | 不适用 | 空态下筛选片照常渲染，用来清除或切换筛选 | 不适用：控件不随数据状态变化 |
| 错误 | 不适用 | 错误态下筛选片照常渲染，点片会重新发起请求 | 不适用：控件不随数据状态变化 |

重试按钮：

| 态 | 触发条件 | 可见结果 | 断言 |
|---|---|---|---|
| 默认 | 错误态渲染 | 高 28px、圆角 6px、1px `--line` 边框、`--surface` 底、`--ink-2` 字 10.5px、左右内边距 12px、文案「重试」 | G-20、G-31 |
| 悬停 | 指针悬停 | 底 `--surface-2`，边框转 `--accent-line` | G-20 |
| 聚焦 | Tab 聚焦 | 同 G-22 的焦点指示 | G-22 |
| 按下 | 鼠标按下未释放 | 底 `--surface-3` | G-20 |
| 禁用 | 重试请求在途 | 底 `--surface-2`、字 `--faint`、文案「重试中…」、`aria-disabled="true"`，点击发出 0 次请求 | G-20、G-31 |
| 加载 | 重试请求在途 | 与禁用同态，按钮内不出现旋转图标 | G-20 |
| 空 | 不适用 | 只在错误态出现，空态没有重试入口 | 不适用：空态给刷新或清除筛选 |
| 错误 | 不适用 | 重试再次失败后回到默认态并保留「重试」文案，不换成第二种文案 | G-20 |

文件行：

| 态 | 触发条件 | 可见结果 | 断言 |
|---|---|---|---|
| 默认 | 列表就绪 | 最小高 30px，顶部 1px `--line-soft`（首行无），依次为类型徽标、文件名 11.5px `--ink` 单行省略、元信息 10.5px `--muted` | G-16、G-17、G-18、G-19 |
| 悬停 | 不适用 | 行不可点，不加悬停底色，不出现手型指针 | 不适用：行是只读展示 |
| 聚焦 | 不适用 | 行不可聚焦，不进入 Tab 序列 | 不适用：行没有动作 |
| 按下 | 不适用 | 行没有按下态 | 不适用：行没有动作 |
| 禁用 | 不适用 | 行没有禁用语义 | 不适用：数据本身没有可用与不可用之分 |
| 加载 | 请求在途 | 文件行 0 个，由 4 行骨架替代 | G-23 |
| 空 | 返回 `total` 为 0 | 文件行 0 个，由空态块替代 | G-20 |
| 错误 | 5xx、超时或 404 | 文件行 0 个，由错误块或 404 块替代 | G-20 |

文件页容器：

| 态 | 触发条件 | 可见结果 | 断言 |
|---|---|---|---|
| 默认 | 请求成功且 `total` 大于 0，页面就绪 | 面板头计数、筛选条、列表、面板脚总数同时出现 | G-01 至 G-21 |
| 悬停 | 不适用 | 容器本身无交互，悬停不改变底色 | 不适用：容器不是控件 |
| 聚焦 | 不适用 | 焦点落在容器内控件上，容器不接收焦点 | 不适用：容器不是控件 |
| 按下 | 不适用 | 容器没有按下态 | 不适用：容器不是控件 |
| 禁用 | 不适用 | 容器没有禁用态 | 不适用：只读页面不整体禁用 |
| 加载 | 首屏进入、切换筛选或点击重试后请求在途 | 4 行骨架，`role="status"` 播报「文件列表加载中…」，不显示假 0、不显示计数与总数 | G-23、G-29 |
| 空 | 请求成功且 `total` 为 0 | 空态块加筛选条，文件行 0 个，面板头计数与面板脚总数都不渲染 | G-20、G-29 |
| 错误 | 5xx、网络失败或请求超过 15 秒 | 错误块「文件列表加载失败」加说明与「重试」，`role="alert"`，不渲染空态节点与总数 | G-20、G-29 |

状态之间的转移如下，非法事件保持原状态并至少有一条断言证明不改变。

| 事件 | 前置状态 | 目标状态 | 副作用 |
|---|---|---|---|
| 点击「文件」按钮（该标签尚未加载） | 未加载 | 加载 | 发出 1 次 `GET`，不带 `kind`；面板头计数与脚总数不渲染 |
| 首次请求返回 `total` 大于 0 | 加载 | 就绪 | 渲染 `files.length` 行；面板头计数取 `total`；脚写「共 N 个文件」与本地完成时刻 HH:MM |
| 首次请求返回 `total` 等于 0 | 加载 | 空（首次为空） | 文件行 0 个；计数与总数不渲染 |
| 首次请求失败（5xx、网络、超时） | 加载 | 错误 | 文件行 0 个；空态节点 0 个；重试按钮可用 |
| 点击「重试」 | 错误 | 加载 | 请求次数加 1；按钮转「重试中…」并 `aria-disabled="true"`；在途期间再次点击发出 0 次请求 |
| 点击一枚未选中的类型片 | 就绪、空或错误 | 加载 | 记录 `kind`；发出 1 次带 `kind` 的请求；筛选片不进入禁用态 |
| 点击已选中的类型片 | 就绪、空或错误 | 加载 | 清除 `kind`；发出 1 次不带 `kind` 的请求 |
| 请求返回 404 | 加载 | 会话不存在 | 显示「会话不存在」块与「返回概览」；重试入口 0 个；空态节点 0 个；计数与总数不渲染 |
| 点击「返回概览」 | 会话不存在 | 离开文件页 | 切到「概览」标签；文件页状态清空；不发请求 |
| 点击其它标签、点收起按钮或按 Esc 收起抽屉 | 任意 | 离开 | 保留筛选、滚动位置与结果；不发请求 |
| 切到另一会话 | 任意 | 未加载 | 清空行与状态；按新会话发出 1 次请求；列表回到顶部 |
| 点击当前「文件」标签 | 已展开或已收起 | 展开或收起 | 只切换面板开合，不发请求，不清空筛选 |

### 空态、加载、错误与权限

- 首次为空：会话返回 `total` 为 0 且未选类型时触发。空态块写「该会话还没有文件」，说明写「产物、上传与工作区文件会显示在这里」，主行动是「刷新」；刷新只重取同一列表请求，每次点击 1 次请求，不写入任何数据。文件行 0 个，面板头计数与脚总数不渲染。
- 筛选为空：已选类型且返回 `total` 为 0 时触发。空态块写「没有符合条件的文件」，主行动是「清除类型筛选」；点击后清除 `kind` 并发起 1 次不带 `kind` 的请求。文件行 0 个，计数与总数不渲染。
- 加载：首屏进入、切换筛选、点击重试三类触发。列表区显示 4 行骨架，每行 30px，左侧徽标占位 28×18、右侧两条文字线，骨架块静态 `--surface-2`，不做扫光与脉冲；`role="status"` 播报「文件列表加载中…」。请求超过 15 秒未返回按超时处理，转入错误态，不无限显示骨架。
- 错误：5xx、网络失败与超时触发。错误块写「文件列表加载失败」，说明写「请检查网络后重试」，动作为「重试」；错误块出现时文件行 0 个、空态节点 0 个、计数与总数不渲染。重试不自动触发，每次点击 1 次请求，请求在途时按钮禁用并改文案。
- 非法类型：界面不提供非法类型入口，筛选片只产生 `artifact`、`upload`、`workspace` 三个值，`kind=docx` 在界面不可达（`AC-FILE-001-05` 由接口断言）。若前端仍收到 400，按错误态通用文案展示，不把接口原文或错误码展示给用户，排障信息留在控制台。
- 会话不存在：接口返回 404 时触发。块内写「会话不存在」，说明写「该会话可能已被删除」，动作是「返回概览」；不提供重试，不显示空态节点、筛选条、计数与总数（`AC-FILE-001-06`）。
- 权限：本次不涉及。产品未定义文件级权限分支，接口也没有 403 约定；若后续增加 403，按独立的权限提示处理，不与 404 合并，也不冒充「会话不存在」。

### 令牌与可访问性

- 令牌来源：`frontend/src/styles/tokens.css`（`DESIGN.md v2` 的唯一实现来源）。本次变更项为 0 个：不新增、不改值、不改作用域、不废弃任何令牌，`token-change.md` 不适用，理由是无令牌变更，批准人设计 owner。
- 下列 DTCG 片段是本次引用到的颜色与尺寸令牌的镜像，只列需要的子集；`$type` 与 `$value` 与 `tokens.css` 同名同值，名称加 `--` 前缀即 CSS 变量名。`success-ink` 在 CSS 中写作 `rgba(42, 115, 84, 1)`，与 `#2A7354` 等值；`--focus` 与 `--shadow-pop` 是复合阴影值，按 `tokens.css` 原样引用，不拆成 DTCG 子项。

```json
{
  "color": {
    "$type": "color",
    "paper": { "$value": "#FAF9F6" },
    "surface": { "$value": "#FFFFFF" },
    "surface-2": { "$value": "#F4F3EF" },
    "surface-3": { "$value": "#EFEDE8" },
    "line": { "$value": "#E6E4DE" },
    "line-soft": { "$value": "#EFEDE8" },
    "ink": { "$value": "#16171B" },
    "ink-2": { "$value": "#3A3C43" },
    "muted": { "$value": "#686B73" },
    "faint": { "$value": "#9A9CA4" },
    "accent": { "$value": "#3D3DE0" },
    "accent-soft": { "$value": "#EEEEFC" },
    "accent-line": { "$value": "#D6D6FA" },
    "success-soft": { "$value": "#EAF3EE" },
    "success-ink": { "$value": "#2A7354" },
    "danger": { "$value": "#C43D49" }
  },
  "dimension": {
    "$type": "dimension",
    "rail-strip": { "$value": "40px" },
    "rail-task-panel": { "$value": "280px" },
    "space-18": { "$value": "18px" },
    "size-24": { "$value": "24px" },
    "size-28": { "$value": "28px" },
    "size-32": { "$value": "32px" },
    "font-10": { "$value": "10px" },
    "font-10-5": { "$value": "10.5px" },
    "font-12-5": { "$value": "12.5px" },
    "r-4": { "$value": "4px" },
    "r-6": { "$value": "6px" }
  }
}
```

- 18px 的图标尺寸与徽标高取 `--space-18`（18px）；`tokens.css` 没有 `--size-18`，本文件不使用该名称。
- 字号 11.5px 的文件名与 10.5px 的元信息是既有文件行的排版取值（源 spec §17.3.2、§17.7），不新立令牌，按界面几何表逐个登记。
- 对比度按 WCAG 相对亮度公式计算，阈值取 WCAG 2.2 的 1.4.3（正文不低于 4.5:1）与 1.4.11（非文本不低于 3:1）。下表 10 组的计算值由本文件「四、自证」的对比度命令复核（命令退出码 0）；结论列在实现并用截图像素取样前统一记「待验证」，不以计算值代替渲染证据。

| 组合 | 前景 | 背景 | 计算值 | 阈值 | 结论 | 证据落点 |
|---|---|---|---|---|---|---|
| 文件名 | `--ink` `#16171B` | `--surface` `#FFFFFF` | 17.91:1 | ≥4.5:1 | 待验证 | 本文件「四、自证」对比度命令输出；实现后出 `docs/testing/accept-file147-contrast-name.png` |
| 元信息、计数、面板脚 | `--muted` `#686B73` | `--surface` `#FFFFFF` | 5.33:1 | ≥4.5:1 | 待验证 | 本文件「四、自证」对比度命令输出；实现后出 `docs/testing/accept-file147-contrast-meta.png` |
| 面板头标题 | `--ink` `#16171B` | `--surface` `#FFFFFF` | 17.91:1 | ≥4.5:1 | 待验证 | 本文件「四、自证」对比度命令输出；实现后出 `docs/testing/accept-file147-contrast-head.png` |
| 产物徽标 | `--accent` `#3D3DE0` | `--accent-soft` `#EEEEFC` | 6.21:1 | ≥4.5:1 | 待验证 | 本文件「四、自证」对比度命令输出；实现后出 `docs/testing/accept-file147-contrast-badge-artifact.png` |
| 上传徽标 | `--ink-2` `#3A3C43` | `--surface-2` `#F4F3EF` | 9.92:1 | ≥4.5:1 | 待验证 | 本文件「四、自证」对比度命令输出；实现后出 `docs/testing/accept-file147-contrast-badge-upload.png` |
| 工作区徽标 | `--success-ink` `#2A7354` | `--success-soft` `#EAF3EE` | 5.04:1 | ≥4.5:1 | 待验证 | 本文件「四、自证」对比度命令输出；实现后出 `docs/testing/accept-file147-contrast-badge-workspace.png` |
| 选中筛选片 | `--paper` `#FAF9F6` | `--ink` `#16171B` | 17.01:1 | ≥4.5:1 | 待验证 | 本文件「四、自证」对比度命令输出；实现后出 `docs/testing/accept-file147-contrast-chip-selected.png` |
| 未选筛选片文字 | `--ink-2` `#3A3C43` | `--surface` `#FFFFFF` | 11.01:1 | ≥4.5:1 | 待验证 | 本文件「四、自证」对比度命令输出；实现后出 `docs/testing/accept-file147-contrast-chip-default.png` |
| 错误块标题 | `--danger` `#C43D49` | `--surface` `#FFFFFF` | 5.11:1 | ≥4.5:1 | 待验证 | 本文件「四、自证」对比度命令输出；实现后出 `docs/testing/accept-file147-contrast-error-title.png` |
| 焦点轮廓 | `--accent` `#3D3DE0` | `--surface` `#FFFFFF` | 7.14:1 | ≥3:1 | 待验证 | 本文件「四、自证」对比度命令输出；实现后出 `docs/testing/accept-file147-contrast-focus.png` |

- 未选筛选片的 1px `--line` 边框对 `--surface` 的对比度为 1.27:1，低于非文本 3:1，作为例外登记：控件的可辨识性由文字与填充反转共同承担，选中态另有字重 400 到 600 的非颜色冗余；该边框与既有任务筛选条一致，批准人设计 owner，到期日无，改为常态。计算值由「四、自证」的对比度命令复核。
- 禁用态「重试中…」的 `--faint` 文字对 `--surface-2` 为 2.47:1，按 WCAG 1.4.3 的禁用态豁免登记，不按正文阈值判定。计算值由「四、自证」的对比度命令复核。
- 可访问性七项以 `docs/framework/domains/product-design.md` 第六节为唯一定义处，本节逐项写本次结论与证据落点。实现与测试取证前，结论列统一记「待验证」，不以设计要求代替验证结果。

| 项 | WCAG 2.2 准则 | 本次结论 | 证据落点 |
|---|---|---|---|
| 键盘操作 | 2.1.1、2.1.2、2.4.3 | 待验证 | `specs/changes/CHG-FILE-147/test.md` 的键盘路径用例；焦点序列输出 `docs/testing/accept-file147-focus-sequence.json` |
| 焦点可见 | 2.4.7、2.4.11 | 待验证 | 计算样式输出 `docs/testing/accept-file147-focus-style.json`，截图 `docs/testing/accept-file147-focus.png` |
| 可访问名称 | 4.1.2 | 待验证 | 无障碍树快照 `docs/testing/accept-file147-ax-tree.json` |
| 对比度 | 1.4.3、1.4.11 | 待验证 | 计算值见本文件「四、自证」对比度命令输出；渲染取样 `docs/testing/accept-file147-contrast-*.png` |
| 错误识别 | 3.3.1、3.3.3 | 待验证 | 错误态截图 `docs/testing/accept-file147-error.png` 与 `docs/testing/accept-file147-ax-tree.json` |
| 减少动效 | 2.3.3 | 待验证 | 减少动效模拟下的计算样式输出 `docs/testing/accept-file147-reduced-motion.json` |
| 目标尺寸 | 2.5.8 | 待验证 | 元素 rect 采样输出 `docs/testing/accept-file147-targets.json` |

- 键盘与焦点：Tab 进入右栏的顺序为四枚竖条按钮、面板头收起按钮、筛选片三枚、错误或空态里的主行动按钮，离开右栏后进入下一区域；Enter 与 Space 激活按钮，Esc 在 760–1023 抽屉打开时收起抽屉，其余情况不收起面板。焦点指示统一为 2px `--accent` 轮廓、偏移 2px，外加 `--focus` 光晕，轮廓对 `--surface` 的计算值 7.14:1，达到 2.4.7 与 2.4.11 的 3:1 要求；实际可见面积与遮挡情况按上表在实现后取证。
- 可访问名称：竖条第四枚按钮「文件」；筛选片「产物」「上传」「工作区」并带 `aria-pressed`；重试「重试」；刷新「刷新」；清除筛选「清除类型筛选」；返回「返回概览」；列表 `role="list"` 且名称为「会话文件列表」，每行 `aria-label` 由完整文件名、类型、大小、时间拼成。文件名视觉上单行省略，完整名称由 `aria-label` 与 `title` 提供；名称清单按上表在实现后由无障碍树快照逐项核对。
- 错误识别：错误块与 404 块分别用 `role="alert"`，加载用 `role="status"`，文案写清原因与下一步，不只靠颜色；重试失败后保留「重试」文案与错误原因，不清空用户已选的筛选。错误文案与 `role="alert"` 的关联、恢复入口的可点状态按上表在实现后核对。
- 减少动效：开启减少动效偏好后，标签内容替换、悬停底色与骨架全部为 0s，骨架不做动画；动效时长不写死在组件内，沿用既有 120ms 与 100ms 两处令牌外常量并受媒体查询覆盖。偏好模拟下的计算样式按上表在实现后取证。
- 目标尺寸：竖条按钮 32×32、筛选片 24 高、重试按钮 28 高，均满足 WCAG 2.5.8 的 24×24 下限；重试是主操作，命中区通过伪元素扩展到至少 80×44，满足本项目 44×44 的要求。筛选片与标签沿用右栏已签收的密集尺寸，不新增例外；命中区 rect 按上表在实现后采样。
- 文本放大到 200% 时文件名继续单行省略，行高与列间距不重叠、页面不出现横向滚动，完整信息由 `aria-label` 提供；固定 280 宽面板不随字号放大，属于既有壳层约束。

### 设计约束

- 壳层尺寸固定：右栏总占 320 等于面板 280 加竖条 40，面板头 44、面板脚 28，竖条按钮 32×32、间距 4、顶部内边距 8，内容区独立滚动（来源：源 spec §17.2.1 至 §17.2.3）。
- 断点固定为三档：≥1024 面板展开，760–1023 抽屉，小于 760 不渲染；不新增 375 档入口，也不改变 1180、1280、1600 三档的面板宽度（来源：源 spec §17.10，产品 375 档右栏不渲染的既有结论）。
- 视觉基线固定：颜色、字号、圆角只取 `tokens.css` 的既有令牌，不写裸色值；本次令牌变更 0 个。
- 组件边界固定：只给 `RightPanel`、`List`、`DeliverableItem`、`EmptyState` 增加变体，不新建组件、不改任何组件的公开 API；既有概览、任务、交付物三标签的结构、样式与行为不变。
- 内容宽度固定：面板内容宽 260px（280 减左右内边距各 10），文件名按 `minmax(0, 1fr)` 截断，行不换行、不出现横向滚动；徽标宽度随文案自适应，最小 28px。
- 交互边界固定：页面只读，文件行不进入 Tab 序列、不可点击、没有悬停反馈；不提供分页器与「加载更多」，内容区连续滚动（来源：`FP-F01-009` 的面板无分页器结论，`V-CONV-009-9`）。
- 术语固定：本页的「类型」指 `kind`，取值为产物、上传、工作区三类；「大小」指 `size`，按 B、KB、MB 显示并保留 1 位小数；「时间」指 `createdAt`，当天显示 HH:MM、非当天显示 MM-DD HH:MM。spec、界面文案与测试用例三处用同一套词。
- 数据边界固定：列表项保留接口返回的九个字段 `id`、`kind`、`name`、`mime`、`size`、`createdAt`、`source`、`previewUrl`、`downloadUrl`，界面消费其中四个，其余字段不裁剪、不展示。
- 性能边界固定：标签切换在 120ms 内完成内容替换，筛选切换在 100ms 内完成列表重绘（沿用源 spec §17.2.4 与 §17.4.1 的既有取值），骨架与首屏请求不叠加动画。

界面几何逐项登记如下，每条写选择器、断点、属性、数值、单位、采样点与容差七项，采样点可在浏览器控制台直接取值。断点取 ≥1024 与 760–1023 两档，同一元素在不同档取值不同时逐档写一行；小于 760 不渲染右栏，不登记几何行，核对方式是 375 视口下 `document.querySelector('aside.inspector')` 返回 null。

| 编号 | 选择器 | 断点 | 属性 | 数值 | 单位 | 采样点 | 容差 |
|---|---|---|---|---|---|---|---|
| G-01 | `aside.inspector` | ≥1024 | width | 320 | px | `getBoundingClientRect().width` | ±1px |
| G-02 | `div#insp-panel` | ≥1024 | width | 280 | px | `getBoundingClientRect().width` | ±1px |
| G-03 | `nav.insp-rail` | ≥1024、760–1023 | width | 40 | px | `getBoundingClientRect().width` | ±1px |
| G-04 | `nav.insp-rail` 首枚按钮 | ≥1024、760–1023 | 顶部内边距 | 8 | px | 首按钮 `top` 减 rail `top` | ±1px |
| G-05 | `nav.insp-rail button` | ≥1024、760–1023 | width、height | 32、32 | px | 按钮 rect | ±1px |
| G-06 | `nav.insp-rail` 相邻按钮 | ≥1024、760–1023 | 间距 | 4 | px | 后一按钮 `top` 减前一按钮 `bottom` | ±1px |
| G-07 | `button[aria-label="文件"] svg` | ≥1024、760–1023 | width、height | 18、18 | px | 图标 rect | ±1px |
| G-08 | `div.insp-head` | ≥1024、760–1023 | height | 44 | px | rect.height | ±1px |
| G-09 | `div.insp-head` | ≥1024、760–1023 | 左、右内边距 | 14、10 | px | 标题左缘减 head 左缘、收起按钮右缘减 head 右缘 | ±1px |
| G-10 | `[data-testid="file-total"]` | ≥1024、760–1023 | font-size、color、与标题间距 | 10.5、`--muted`、6 | px、颜色、px | 计算样式与两个 rect 间距 | 0、0、±1px |
| G-11 | `div.insp-head` 标题 | ≥1024、760–1023 | font-size、font-weight、color | 12.5、650、`--ink` | px、不适用、颜色 | 计算样式 | 0 |
| G-12 | `section[data-testid="file-page"]` | ≥1024、760–1023 | 列表左、右、上、下内边距 | 10、10、9、10 | px | 首行左缘减 panel 左缘、行顶减筛选条底 | ±1px |
| G-13 | `div[data-testid="file-filter"]` | ≥1024、760–1023 | height、padding、gap、下边框 | 40、8 10、4、1px `--line-soft` | px | 计算样式与 rect | ±1px |
| G-14 | `button[data-kind]` | ≥1024、760–1023 | height、border-radius、font-size、padding | 24、6、10.5、0 8 | px | 计算样式 | ±1px（字号 0） |
| G-15 | `button[data-kind][aria-pressed="true"]` | ≥1024、760–1023 | font-weight | 600 | 不适用（字重） | 计算样式 | 0 |
| G-16 | `li[data-testid="file-row"]` | ≥1024、760–1023 | min-height、上边框 | 30、1px `--line-soft` | px | rect 与计算样式 | ±1px |
| G-17 | `[data-testid="file-kind-badge"]` | ≥1024、760–1023 | min-width、height、border-radius、font-size、padding | 28、18、4、10、0 4 | px | rect 与计算样式 | ±1px（字号 0） |
| G-18 | `[data-testid="file-name"]` | ≥1024、760–1023 | font-size、color、white-space | 11.5、`--ink`、nowrap 加省略 | px、颜色、不适用 | 计算样式 | 0 |
| G-19 | `[data-testid="file-meta"]` | ≥1024、760–1023 | font-size、color、字体特性、格式 | 10.5、`--muted`、tabular-nums、「4.2 KB · 15:41」 | px、颜色、不适用、不适用 | 计算样式与文本正则 | 0 |
| G-20 | `[data-testid="file-empty"]`、`[data-testid="file-error"]`、`[data-testid="file-notfound"]` | ≥1024、760–1023 | padding、标题字号、说明字号、按钮高 | 24 16、11、10.5、28 | px | rect 与计算样式（按钮高取块内 `button`） | ±1px |
| G-21 | `div.insp-foot` | ≥1024、760–1023 | height、上边框、font-size、padding | 28、1px `--line-soft`、10.5、0 14 | px | rect 与计算样式 | ±1px |
| G-22 | `:is(nav.insp-rail button[aria-label], [data-testid="file-filter"] button[data-kind], [data-testid="file-page"] button):focus-visible` | ≥1024、760–1023 | outline-width、outline-offset、outline-color | 2、2、`--accent` | px | 计算样式 | 0 |
| G-23 | `ul[data-testid="file-skeleton"] li` | ≥1024、760–1023 | 行数、行高、徽标占位 | 4、30、28×18 | 行、px、px | DOM 计数与 rect | ±1 |
| G-24 | `div#insp-panel` 内容替换 | ≥1024、760–1023 | 时长 | 120 | ms | `PerformanceObserver` 的两次绘制间隔 | ≤120ms |
| G-25 | `ul[data-testid="file-list"]` | ≥1024、760–1023 | 筛选切换后的重绘时长 | 100 | ms | 同上 | ≤100ms |
| G-26 | `nav.insp-rail button[aria-current="page"]::before` | ≥1024、760–1023 | 宽、高、内距、上下缩进 | 2、18、2、9 | px | 伪元素 rect | ±1px |
| G-27 | `nav.insp-rail button[aria-label] svg` | ≥1024、760–1023 | color | 默认 `--faint`、悬停 `--ink-2`、当前 `--accent` | 颜色 | 计算样式解析值 | 0 |
| G-28 | `button[data-kind][aria-pressed="true"]` | ≥1024、760–1023 | background-color、color | `--ink`、`--paper` | 颜色 | 计算样式解析值 | 0 |
| G-29 | `[data-testid="file-page"] [role="status"]`、`[data-testid="file-page"] [role="alert"]` | ≥1024、760–1023 | role、aria-live | `status` 与 `alert` | 不适用（属性） | 无障碍树快照 | 0 |
| G-30 | `li[data-testid="file-row"]` | ≥1024、760–1023 | grid-template-columns | `auto minmax(0, 1fr) auto` | 不适用（布局） | 计算样式 | 0 |
| G-31 | `button[data-testid="file-retry"]` | ≥1024、760–1023 | background-color、border-color、color | 默认 `--surface`、`--line`、`--ink-2`；禁用 `--surface-2`、`--line`、`--faint` | 颜色 | 计算样式解析值 | 0 |
| G-32 | `div#insp-panel` | 760–1023 | width | 280（公式 `min(280, 100vw − 32)`，本档视口下限 760 时恒取 280） | px | 768 视口 `getBoundingClientRect().width` | ±1px |
| G-33 | `div#insp-panel` | 760–1023 | 右侧偏移（面板右缘到视口右缘） | 40 | px | 768 视口 `window.innerWidth` 减 panel 右缘 | ±1px |
| G-34 | `div#insp-panel` | 760–1023 | 顶部偏移（面板顶到 `.context` 底） | 8 | px | 768 视口 panel 顶减 `.context` 底 | ±1px |
| G-35 | `div#insp-panel` | 760–1023 | 底部偏移（Composer 顶到面板底） | 8 | px | 768 视口 Composer 顶减 panel 底 | ±1px |
| G-36 | `div#insp-panel` | 760–1023 | border-radius | 10 | px | 计算样式 `borderRadius` | 0 |
| G-37 | `div#insp-panel` | 760–1023 | box-shadow | `--shadow-pop` | 不适用（阴影） | 计算样式 `boxShadow` 与令牌解析值逐字相等 | 0 |
| G-38 | `div#insp-panel` | 760–1023 | position | fixed | 不适用（定位） | 计算样式 `position` | 0 |

## 二、设计点与页面、交互说明

### 设计点承接表

| 需求点编号 | 设计点 | 页面或组件 | 交互说明 | 依赖 |
|---|---|---|---|---|
| `REQ-F04-001` | 右栏第四标签与只读文件页：三类聚合列表、四字段行、三枚类型筛选片、空、加载、错误、会话不存在四态 | `RightPanel`（`files` 变体）、`List`（`file` 变体）、`DeliverableItem`（`file` 变体）、`EmptyState`（`file` 变体）、`ErrorState`、`LoadingState`、`Skeleton`、`Button`、`Icon` | 点击「文件」按钮进入并发出首屏 1 次请求；行展示文件名、大小、类型、时间；筛选片只产生三个合法 `kind`，再次点击同一片清除；错误态「重试」每次 1 次请求且在途禁用；404 显示「会话不存在」并给「返回概览」 | `product.md` 第二节 `REQ-F04-001` 与 `AC-FILE-001-01` 至 `AC-FILE-001-06`；`FP-F01-009` 右栏壳；`tokens.css` |

### 交给架构的输入

- 组件与文件：本文件是文件页的页面结构、组件变体、文案、几何与令牌取值的唯一来源；`tech.md` 负责接口字段、请求时序与错误码，`frontend.md` 负责路由、组件实现与请求去重。
- 接口字段：列表项九个字段全部保留；界面只消费 `id`、`kind`、`name`、`size`、`createdAt`，`mime`、`source`、`previewUrl`、`downloadUrl` 本次不展示。筛选参数 `kind` 只接受 `artifact`、`upload`、`workspace`，非法值返回 400 与固定文案「kind 只支持 artifact|upload|workspace」。
- 列表与顺序：按接口返回顺序渲染，前端不排序、不分组、不加汇总行；行数等于 `files` 数组长度；`total` 只用于面板头计数与脚部总数，不进入列表。
- 请求语义：首屏进入 1 次；点击重试每次 1 次且在途禁用；切换筛选每次 1 次并在响应过期时丢弃旧结果；不自动重试；切走标签不取消请求也不重复发起；切换会话重新请求 1 次；组件重复渲染不得触发重复请求。
- 错误映射：404 映射「会话不存在」块并禁用重试；400 在界面不可达，若收到按通用错误态处理；5xx、网络失败与超过 15 秒的超时映射错误块；403 本次未定义，后续出现时单独补文案，不与 404 合并。
- 空态判定：以 `total` 为 0 且 `files` 为空判定为空态；`total` 大于 0 而 `files` 为空按接口异常转入错误态，避免把异常渲染成空会话。
- 断点与抽屉：≥1024 面板 280 加竖条 40；760–1023 竖条 40 常驻，抽屉宽 `min(280, 100vw − 32)`、右贴竖条 40、顶贴 `.context` 下 8、底贴 Composer 顶减 8、圆角 10、阴影 `--shadow-pop`；小于 760 不渲染文件页与入口。
- DOM 锚点：`button[aria-label="文件"]`、`section[data-testid="file-page"]`、`[data-testid="file-total"]`、`div[data-testid="file-filter"]` 内的 `button[data-kind][aria-pressed]`、`ul[data-testid="file-list"] li[data-testid="file-row"]`、`ul[data-testid="file-skeleton"] li`、`[data-testid="file-kind-badge"]`、`[data-testid="file-name"]`、`[data-testid="file-meta"]`、`[data-testid="file-empty"]`、`[data-testid="file-error"]`、`button[data-testid="file-retry"]`、`[data-testid="file-notfound"]`、`button[data-testid="file-back"]`。
- 可访问性：焦点指示、Tab 顺序、`role="status"` 与 `role="alert"` 的播报、行 `aria-label` 拼装规则按本文件「令牌与可访问性」一节实现；四枚竖条按钮的名称顺序为「概览」「任务」「交付物」「文件」。
- 文案清单逐字：面板头「文件」；面板脚「共 N 个文件」与「更新 HH:MM」；筛选片「产物」「上传」「工作区」；空态「该会话还没有文件」「产物、上传与工作区文件会显示在这里」「刷新」；筛选为空「没有符合条件的文件」「清除类型筛选」；加载「文件列表加载中…」；错误「文件列表加载失败」「请检查网络后重试」「重试」「重试中…」；404「会话不存在」「该会话可能已被删除」「返回概览」。
- 令牌：本次 0 个令牌变更，前端不得为文件页新造裸色值或新令牌；需要的颜色与尺寸从 `tokens.css` 既有令牌取值，字号 11.5px 的例外按界面几何表 G-18 直接实现。

## 三、回写长期 spec 方案

### 回写目标章节

- `specs/contract/design/F04-文件与交付物/INDEX.md`：功能点清单中 `FP-F04-001` 的「本角色材料」由 `N/A：无现有设计材料，批准人：用户` 改为「设计材料见本文件 `FP-F04-001` 功能点概要」；新增「功能点概要」小节，写 `FP-F04-001` 的设计目标、页面与入口、组件与状态、令牌与可访问性四条，数值只保留当前有效结论，不抄本变更 spec 的过程说明。
- 同文件首部：版本由 `v1.0` 升为 `v1.1`，最近变更号写 `CHG-FILE-147`，更新时间写阶段三回写当天；变更历史追加一行，写变更号、日期与「`FP-F04-001` 由 N/A 转为文件页设计材料」。
- `specs/contract/design/INDEX.md`：分类清单中 `F04` 一行的本角色材料由「6 个功能点，全部 N/A（无现有设计材料）」改为「`FP-F04-001` 有设计材料，其余 5 个 N/A」；首部版本升 `v1.1`、最近变更号 `CHG-FILE-147`、更新时间同回写当天；变更历史追加一行。
- `specs/contract/design/F01-会话与消息/INDEX.md`：`FP-F01-008` 的「右栏由 40 宽图标条与 280 内容区组成」与 `FP-F01-009` 的「右栏扩为概览、任务、交付物三标签」「三标签共用 280 加 40 壳」三处改四标签，补充第四枚「文件」按钮及其结论指向 F04；首部版本升 `v1.1`、最近变更号 `CHG-FILE-147`、更新时间同回写当天；变更历史追加一行并注明文件标签的设计结论落在 F04。
- 回写只改上述三份 INDEX 的对应行与新增小节，概览、任务、交付物三标签的其余结论、F04 其余 5 个功能点的 `N/A` 与其它分类保持原样。

### 待验证的设计决策

- 筛选片不设「全部」项，默认全部不选即显示三类全部，再次点击已选片清除筛选。确认人：产品 owner。验证结果落地：`AC-FILE-001-05` 的选项集合核对记入 `specs/changes/CHG-FILE-147/test.md` 的用例矩阵，界面元素快照输出到 `docs/testing/accept-file147-filter-options.json`；设计结论在阶段三并入 `specs/contract/design/F04-文件与交付物/INDEX.md` 的 `FP-F04-001` 概要。若产品补「全部」选项，回产品改 spec 后同步本页。
- 文件页只渲染接口当前返回的一页，不提供翻页器与「加载更多」，沿用面板内容区连续滚动的既有约束。确认人：架构 owner。验证结果落地：页大小与 `total` 语义写进 `specs/changes/CHG-FILE-147/tech.md` 的列表分页结论；文件数超过页大小后的静默截断复核输出 `docs/testing/accept-file147-page-overflow.json`，设计结论回写 `specs/contract/design/F04-文件与交付物/INDEX.md` 的 `FP-F04-001` 概要。需要翻页时另立变更并回产品补验收标准。
- 空态主行动「刷新」、筛选为空「清除类型筛选」、404「返回概览」由设计补足，产品六条验收标准未覆盖这三个按钮。确认人：产品 owner（范围裁定）与设计 owner（文案与动作取值）。验证结果落地：三者的走查记录与请求次数输出 `docs/testing/accept-file147-empty-actions.json`，用例映射写进 `specs/changes/CHG-FILE-147/test.md`；长期文案并入 `specs/contract/design/F04-文件与交付物/INDEX.md` 的 `FP-F04-001` 概要。若评审判定超出产品范围，改为无按钮空态并回产品确认。
- 760–1023 抽屉内的文件页与 280 宽面板同构，入口仍只有竖条第四枚按钮。确认人：架构 owner（抽屉定位）与前端 owner（768 视口实测）。验证结果落地：768 视口截图 `docs/testing/accept-file147-drawer-768.png` 与尺寸采样 `docs/testing/accept-file147-drawer-metrics.json`，结论回写 `specs/contract/design/F04-文件与交付物/INDEX.md` 的 `FP-F04-001` 概要「断点」条。

### 回写验收

- `specs/contract/design/F04-文件与交付物/INDEX.md` 中 `FP-F04-001` 的清单行与新增概要一致，`FP-F04-001` 不再出现 `N/A`，其余 5 个功能点仍为 `N/A`。
- F04 INDEX 的首部四项互相一致：版本 `v1.1`、最近变更号 `CHG-FILE-147`、更新时间、变更历史一行，日期与阶段三回写当天相同。
- `specs/contract/design/INDEX.md` 的 F04 行描述与新状态一致，首部三项与变更历史一行齐全。
- `specs/contract/design/F01-会话与消息/INDEX.md` 不再出现「三标签」「三个按钮」「三枚」（指竖条按钮）的表述，四标签结论只出现一处定义并指向 F04。
- 长期 spec 与变更 spec 的令牌名、色值、几何数值逐项一致，同一事实不出现在两处且取值相同；证据位置为上述三份 INDEX 的首部、变更历史与 F04 新增小节。

## 四、自证

本节记录设计自证的命令、实际输出与退出码，模板前三部分的章节与顺序未改。命令在 Windows PowerShell 7 下于工作区根 `E:\dsh_home\workspaces\agent` 执行，两条命令都只读文件、不写文件，可原样复跑。结构核对覆盖首部字段与 sha256、章节齐全性、几何表断点与选择器、令牌镜像、可访问性条目与四条待验证决策；对比度计算复核本文件列的 10 组表内比值与 2 组例外比值。

### 结构核对

命令：

```powershell
$ErrorActionPreference = 'Stop'
$root = 'E:/dsh_home/workspaces/agent'
$designPath = "$root/specs/changes/CHG-FILE-147/design.md"
$productPath = "$root/specs/changes/CHG-FILE-147/product.md"
$tokensPath = "$root/frontend/src/styles/tokens.css"
$d = Get-Content -Raw -Encoding UTF8 $designPath
$main = $d.Substring(0, $d.IndexOf('## 四、自证'))
$global:pass = 0
$global:fail = 0
function Check([string]$name, [bool]$ok) {
  if ($ok) { Write-Output "[PASS] $name"; $global:pass++ }
  else { Write-Output "[FAIL] $name"; $global:fail++ }
}
$sha = (Get-FileHash -Algorithm SHA256 $productPath).Hash
Check '首部五字段齐全' ($main -match '\| 变更号 \| `CHG-FILE-147` \|' -and $main -match '\| 文件类型 \| `design` \|' -and $main -match '\| owner 角色 \| 设计 \|' -and $main -match '\| 输入文件 \|' -and $main -match '\| 更新时间 \| `2026-12-11` \|')
Check "product.md SHA256 与首部一致（$sha）" ($sha -eq '90FA520DF8724BFDABD1F0C5549521B6ACBD58F50664668B70FD580820CFCA6E' -and $main.Contains($sha))
Check '三部分与自证节齐全' ($main.Contains('## 一、总体方案') -and $main.Contains('## 二、设计点与页面、交互说明') -and $main.Contains('## 三、回写长期 spec 方案') -and $d.Contains('## 四、自证'))
$geoLines = @($main -split "`n" | Where-Object { $_ -match '^\| G-\d{2} \|' })
Check '几何表 38 行（G-01 至 G-38）' ($geoLines.Count -eq 38)
$ids = @($geoLines | ForEach-Object { ($_ -split '\|')[1].Trim() })
$expect = @(1..38 | ForEach-Object { 'G-{0:D2}' -f $_ })
Check '几何编号 G-01 至 G-38 连续且不重复' (($ids -join ',') -eq ($expect -join ','))
$badCols = @($geoLines | Where-Object { (($_ -split '\|').Count - 2) -ne 8 })
Check '每行 8 列（编号加选择器、断点、属性、数值、单位、采样点、容差）' ($badCols.Count -eq 0)
$ge = [char]0x2265
$dash = [char]0x2013
$sep = [char]0x3001
$validBp = @("${ge}1024", "760${dash}1023", "${ge}1024${sep}760${dash}1023")
$badBp = @($geoLines | Where-Object { $p = $_ -split '\|'; $validBp -notcontains $p[3].Trim() })
Check '断点列只取 ≥1024、760–1023 及两者' ($badBp.Count -eq 0)
$fixed = @('G-15','G-20','G-22','G-23','G-25','G-26','G-27','G-28','G-29','G-30','G-31')
$badSel = @()
foreach ($id in $fixed) {
  $line = @($geoLines | Where-Object { ($_ -split '\|')[1].Trim() -eq $id })[0]
  $sel = ($line -split '\|')[2].Trim()
  if ($sel -match '[\u4e00-\u9fff]' -or $sel -notmatch '[\[\.#]') { $badSel += $id }
}
Check '11 行选择器列均为选择器而非中文说明' ($badSel.Count -eq 0)
$drawer = @($geoLines | Where-Object { $p = $_ -split '\|'; $p[3].Trim() -eq $validBp[1] -and $p[1].Trim() -in @('G-32','G-33','G-34','G-35','G-36','G-37','G-38') })
Check '760–1023 抽屉几何 G-32 至 G-38 共 7 行' ($drawer.Count -eq 7)
$jsonMatch = [regex]::Match($main, '(?s)\x60{3}json\s*(?<json>\{.*?\})\s*\x60{3}')
$mirror = $jsonMatch.Groups['json'].Value | ConvertFrom-Json
$css = @{}
foreach ($m in [regex]::Matches((Get-Content -Raw -Encoding UTF8 $tokensPath), '(?m)^\s*--([a-z0-9-]+):\s*([^;]+);')) {
  $css[$m.Groups[1].Value] = $m.Groups[2].Value.Trim()
}
$mismatch = @()
$mirrorTotal = 0
foreach ($group in @('color','dimension')) {
  $section = $mirror.$group
  foreach ($prop in $section.PSObject.Properties) {
    if ($prop.Name -eq '$type') { continue }
    $mirrorTotal++
    $name = $prop.Name
    $val = [string]$prop.Value.'$value'
    if (-not $css.ContainsKey($name)) { $mismatch += "$name 缺失"; continue }
    $cssVal = $css[$name]
    if ($cssVal -match '^rgba\((\d+),\s*(\d+),\s*(\d+),\s*1\)$') {
      $cssVal = '#' + ('{0:X2}{1:X2}{2:X2}' -f [int]$Matches[1], [int]$Matches[2], [int]$Matches[3])
    }
    if ($cssVal.ToUpper() -ne $val.ToUpper()) { $mismatch += "$name 值不一致：镜像 $val / tokens.css $cssVal" }
  }
}
Check "令牌镜像 $mirrorTotal 项与 tokens.css 同名同值" ($mismatch.Count -eq 0)
Check 'tokens.css 无 --size-18，镜像改用 --space-18' (-not $css.ContainsKey('size-18') -and $css.ContainsKey('space-18') -and -not ($mirror.dimension.PSObject.Properties.Name -contains 'size-18'))
$wcag = @('2.1.1','2.1.2','2.4.3','2.4.7','2.4.11','4.1.2','1.4.3','1.4.11','3.3.1','3.3.3','2.3.3','2.5.8')
$missing = @($wcag | Where-Object { $main -notmatch [regex]::Escape($_) })
Check 'WCAG 12 条条目齐全（含本次补的 8 条）' ($missing.Count -eq 0)
$cLines = @($main -split "`n" | Where-Object { $_ -match '^\| .+ \| `--[a-z0-9-]+` `#[0-9A-F]{6}` \| `--[a-z0-9-]+` `#[0-9A-F]{6}` \| [\d.]+:1 \|' })
$badConclusion = @($cLines | Where-Object { (($_ -split '\|')[6]).Trim() -ne '待验证' })
Check "对比度表 $($cLines.Count) 行结论均为待验证" ($cLines.Count -eq 10 -and $badConclusion.Count -eq 0)
$decisionCount = ([regex]::Matches($main, '确认人：')).Count
$landingCount = ([regex]::Matches($main, '验证结果落地：')).Count
Check "四条待验证决策均有确认人（$decisionCount 处）与验证结果落地（$landingCount 处）" ($decisionCount -ge 4 -and $landingCount -ge 4)
Write-Output "结构核对：$global:pass 项通过，$global:fail 项失败"
if ($global:fail -eq 0) { exit 0 } else { exit 1 }
```

实际输出：

```text
[PASS] 首部五字段齐全
[PASS] product.md SHA256 与首部一致（90FA520DF8724BFDABD1F0C5549521B6ACBD58F50664668B70FD580820CFCA6E）
[PASS] 三部分与自证节齐全
[PASS] 几何表 38 行（G-01 至 G-38）
[PASS] 几何编号 G-01 至 G-38 连续且不重复
[PASS] 每行 8 列（编号加选择器、断点、属性、数值、单位、采样点、容差）
[PASS] 断点列只取 ≥1024、760–1023 及两者
[PASS] 11 行选择器列均为选择器而非中文说明
[PASS] 760–1023 抽屉几何 G-32 至 G-38 共 7 行
[PASS] 令牌镜像 27 项与 tokens.css 同名同值
[PASS] tokens.css 无 --size-18，镜像改用 --space-18
[PASS] WCAG 12 条条目齐全（含本次补的 8 条）
[PASS] 对比度表 10 行结论均为待验证
[PASS] 四条待验证决策均有确认人（4 处）与验证结果落地（4 处）
结构核对：14 项通过，0 项失败
```

退出码：0

### 对比度计算

命令：

```powershell
$ErrorActionPreference = 'Stop'
$designPath = 'E:/dsh_home/workspaces/agent/specs/changes/CHG-FILE-147/design.md'
$d = Get-Content -Raw -Encoding UTF8 $designPath
$main = $d.Substring(0, $d.IndexOf('## 四、自证'))
function Lum([string]$hex) {
  $h = $hex.TrimStart('#')
  $v = @(0,2,4) | ForEach-Object { [Convert]::ToInt32($h.Substring($_,2),16) / 255 }
  $l = $v | ForEach-Object { if ($_ -le 0.03928) { $_ / 12.92 } else { [Math]::Pow(($_ + 0.055) / 1.055, 2.4) } }
  0.2126*$l[0] + 0.7152*$l[1] + 0.0722*$l[2]
}
function Ratio([string]$f,[string]$b) {
  $a = Lum $f
  $c = Lum $b
  ([Math]::Max($a,$c) + 0.05) / ([Math]::Min($a,$c) + 0.05)
}
$rows = @($main -split "`n" | Where-Object { $_ -match '^\| .+ \| `--[a-z0-9-]+` `#[0-9A-F]{6}` \| `--[a-z0-9-]+` `#[0-9A-F]{6}` \| [\d.]+:1 \|' })
$fail = 0
foreach ($row in $rows) {
  $p = $row -split '\|'
  $name = $p[1].Trim()
  $fg = [regex]::Match($p[2], '#[0-9A-F]{6}').Value
  $bg = [regex]::Match($p[3], '#[0-9A-F]{6}').Value
  $expected = [double]([regex]::Match($p[4], '[\d.]+').Value)
  $actual = [Math]::Round((Ratio $fg $bg), 2)
  if ([Math]::Abs($actual - $expected) -le 0.01) {
    Write-Output "[PASS] $name $fg on $bg = $($actual.ToString('0.00')):1（本文件 $($expected.ToString('0.00')):1）"
  } else {
    Write-Output "[FAIL] $name 计算 $($actual.ToString('0.00')):1，本文件 $($expected.ToString('0.00')):1"
    $fail++
  }
}
$exceptions = @(
  @('未选筛选片边框','#E6E4DE','#FFFFFF',1.27),
  @('禁用重试文字','#9A9CA4','#F4F3EF',2.47)
)
foreach ($e in $exceptions) {
  $actual = [Math]::Round((Ratio $e[1] $e[2]), 2)
  if ([Math]::Abs($actual - $e[3]) -le 0.01) {
    Write-Output "[PASS] $($e[0]) $($e[1]) on $($e[2]) = $($actual.ToString('0.00')):1（例外登记 $($e[3].ToString('0.00')):1）"
  } else {
    Write-Output "[FAIL] $($e[0]) 计算 $($actual.ToString('0.00')):1，例外登记 $($e[3].ToString('0.00')):1"
    $fail++
  }
}
Write-Output "对比度核对：$($rows.Count + $exceptions.Count - $fail) 组通过，$fail 组失败"
if ($fail -eq 0) { exit 0 } else { exit 1 }
```

实际输出：

```text
[PASS] 文件名 #16171B on #FFFFFF = 17.91:1（本文件 17.91:1）
[PASS] 元信息、计数、面板脚 #686B73 on #FFFFFF = 5.33:1（本文件 5.33:1）
[PASS] 面板头标题 #16171B on #FFFFFF = 17.91:1（本文件 17.91:1）
[PASS] 产物徽标 #3D3DE0 on #EEEEFC = 6.21:1（本文件 6.21:1）
[PASS] 上传徽标 #3A3C43 on #F4F3EF = 9.92:1（本文件 9.92:1）
[PASS] 工作区徽标 #2A7354 on #EAF3EE = 5.04:1（本文件 5.04:1）
[PASS] 选中筛选片 #FAF9F6 on #16171B = 17.01:1（本文件 17.01:1）
[PASS] 未选筛选片文字 #3A3C43 on #FFFFFF = 11.01:1（本文件 11.01:1）
[PASS] 错误块标题 #C43D49 on #FFFFFF = 5.11:1（本文件 5.11:1）
[PASS] 焦点轮廓 #3D3DE0 on #FFFFFF = 7.14:1（本文件 7.14:1）
[PASS] 未选筛选片边框 #E6E4DE on #FFFFFF = 1.27:1（例外登记 1.27:1）
[PASS] 禁用重试文字 #9A9CA4 on #F4F3EF = 2.47:1（例外登记 2.47:1）
对比度核对：12 组通过，0 组失败
```

退出码：0

### 核对结论

- 结构核对逐项输出 `[PASS]`，覆盖首部字段与 sha256、三部分与自证节、几何表 38 行与断点列、11 行选择器、抽屉 7 行、令牌镜像 27 项、WCAG 12 条、对比度表 10 行结论、四条决策的确认人与落地位置。
- 对比度计算覆盖表内 10 组与例外 2 组，计算值与文件取值逐组一致，阈值判定按 WCAG 2.2 的 1.4.3 与 1.4.11。
- 结论列仍为「待验证」的可访问性条目，证据落点已写在对应表格的末列，实现与测试阶段按落点产出，不在本节声称通过。
