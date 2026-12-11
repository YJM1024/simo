# 变更设计 spec · CHG-FILE-145

| 字段 | 取值 |
|---|---|
| 变更号 | `CHG-FILE-145` |
| 文件类型 | `design` |
| owner 角色 | 设计 |
| 输入文件 | `specs/changes/CHG-FILE-145/product.md`、设计角色树入口 `specs/contract/design/INDEX.md`、分类 `specs/contract/design/F04-文件与交付物/INDEX.md`、`specs/contract/design/F01-会话与消息/INDEX.md` |
| 输入校验 | `product.md` 的 sha256 为 `78a05da243315edad33b9753a3f499058dab98eae9ac0e44216df6962f82c2c7` |
| 更新时间 | `2026-12-11` |

## 一、总体方案

### 设计依据

- `specs/changes/CHG-FILE-145/product.md` 第一节「用户可见行为与结果」的七条行为与「范围与非目标」：本次交付右栏入口、三类文件聚合列表、行内字段、空态、失败重试、非法 kind 拒绝与会话不存在拒绝；不做上传校验、预览下载、目录隔离与文件生成。
- 同文件第二节 `REQ-F04-001` 与 `AC-FILE-001-01` 至 `AC-FILE-001-06`：六条验收标准是本次设计的唯一验收口径，本 spec 不改其编号、文案与阈值。
- 长期设计 spec `specs/contract/design/F01-会话与消息/INDEX.md` 的 `FP-F01-008`（右栏 40 宽图标条加 280 宽内容区）与 `FP-F01-009`（右栏多标签共用 280 加 40 壳）：文件页沿用该壳，新增「文件」标签。
- 分类 `specs/contract/design/F04-文件与交付物/INDEX.md`：6 个功能点全部登记为 N/A，本次是 F04 的第一份设计材料，回写后 `FP-F04-001` 脱离 N/A。
- 工程细则 `docs/framework/domains/product-design.md` 第五节「设计契约」、第六节「可访问性与设计准则」、第七节「界面与交互细则」。
- 待确认：`product.md` 的「待确认」为无；设计侧尚未被实现或评审确认的决策集中写在第三节「待验证的设计决策」，总体方案里不留开放问题。

### 设计目标与原则

- 目标一：用户在会话右栏能看到并激活「文件」标签，标签可键盘到达、选中态可见，文件页行数与接口返回条数一致，对应 `AC-FILE-001-01`。
- 目标二：每行显示文件名、大小、类型与时间四项，大小与时间有固定格式，DOM 文本可被脚本逐字断言，对应 `AC-FILE-001-02`。
- 目标三：空、加载、可重试错误、会话不存在四种情况各有唯一界面与稳定标记，恢复出口分别是「刷新」「重试」与「返回会话列表」，彼此不叠加，对应 `AC-FILE-001-03`、`AC-FILE-001-04` 与 `AC-FILE-001-06`。
- 目标四：筛选只提供「全部、产物、上传、工作区」四个固定选项，界面不可能发出非法 kind，对应 `AC-FILE-001-05`。
- 原则一：复用右栏壳，不新增标签形态，不改既有三标签的位置与行为。
- 原则二：同一时刻只渲染五种页面态之一，行数等于接口返回列表长度，页面不本地过滤与排序。
- 原则三：文件页只读，不出现预览、下载、删除、移动与重命名入口。
- 原则四：界面文案逐字固定，颜色不单独承担状态含义。

### 页面与流程

- 页面：会话右栏「文件」标签呈现的文件页，下文统称文件页，只读展示当前会话的产物、上传与工作区三类文件；文件页不设独立路由，路由与承载方式由 `frontend.md` 定，本 spec 只写界面方案。
- 入口：右栏图标条内新增第 4 个标签「文件」，复用既有标签壳，可访问名称为「文件」，激活后内容区渲染文件页。
- 信息架构：文件页与既有「交付物」标签并存。交付物标签按 `FP-F04-003` 展示交付物卡片与列表，不在本次范围；文件页按 `FP-F04-001` 展示三类文件的聚合只读列表，本 spec 不改交付物标签。
- 术语对齐：`product.md` 的 `AC-FILE-001-01` 用「抽屉」描述承载容器，本设计把它落在右栏 280 内容区，承载方式随标签壳；窄屏折叠形态由壳决定，见「设计约束」的断点表。
- 主流程：用户激活「文件」标签，内容区先显示加载骨架，请求成功后显示列表；列表行数等于接口返回的 `files.length`，每行按「装饰图标、文件名、类别徽标、大小、时间」顺序排布。
- 关键分支：接口返回 `total=0` 且 `files=[]` 时进入空态；请求失败进入错误态并提供「重试」；会话不存在时进入不存在态，不渲染空态，并显示「返回会话列表」按钮；筛选切换时中止在途请求并按新类别重新请求。
- 退出：用户切到其它标签或关闭右栏时文件页卸载，在途请求中止，不弹提示；再次进入按入口事件重新请求。
- 中断：请求在途时切换标签或切换筛选，旧请求中止而不进入错误态；筛选值在本次会话内保留，页面刷新后重置为「全部」。

### 组件与状态

组件登记如下，编号按 F04 分类连续编，从 `001` 起。

| 编号 | 组件名 | 选型 | 层级 | 说明 |
|---|---|---|---|---|
| 无新增编号 | 文件标签 | 复用 F01 右栏标签壳，新增实例 | 会话右栏图标条 | 只增加第 4 个标签项，不改壳的尺寸与选中规则 |
| `COMP-F04-001` | 文件页容器 | 新建 | 右栏 280 内容区 | 头部放标题与筛选，内容区承载五种页面态之一 |
| `COMP-F04-002` | 文件列表 | 新建 | 文件页容器内容区 | 静态只读列表，行数为接口返回条数 |
| `COMP-F04-003` | 文件行 | 新建 | 文件列表 | 两行文本加装饰图标，不可点击 |
| `COMP-F04-004` | 类别徽标 | 新建 | 文件行元信息行 | 三类取值，用文字区分，不用颜色单独区分 |
| `COMP-F04-005` | 文件页按钮 | 新建，含 primary 与 ghost 两个变体 | 文件页容器内容区 | primary 用于「重试」，ghost 用于空态「刷新」与不存在态「返回会话列表」 |
| `COMP-F04-006` | 文件类别筛选 | 新建，封装原生 select | 文件页容器头部 | 四个固定选项，不提供非法值 |
| `COMP-F04-007` | 空态块 | 新建 | 文件页容器内容区 | 空态专用，与错误态、不存在态互斥 |
| `COMP-F04-008` | 错误态块 | 新建 | 文件页容器内容区 | 可恢复错误专用，带重试入口 |
| `COMP-F04-009` | 会话不存在块 | 新建 | 文件页容器内容区 | 404 专用，不渲染空态与列表，含标题、说明与返回会话列表入口 |
| `COMP-F04-010` | 加载骨架 | 新建 | 文件页容器内容区 | 加载态专用，占住行高 |

选型理由：设计角色树 F04 分类没有任何既有组件与材料，右栏壳只覆盖标签与内容区容器，列表、行、徽标、筛选、按钮与三种状态块在壳内没有可复用项；新组件的层级都落在文件页容器内部，不进入全局组件层。

八态定义如下，触发条件在状态定义里统一写一次。

| 状态 | 触发条件 |
|---|---|
| 默认 | 组件可操作且没有指针悬停、键盘焦点、按下、请求进行、数据为空或加载失败 |
| 悬停 | 指针停在可交互组件的命中区内且未按下 |
| 聚焦 | 键盘焦点落在组件上（`:focus-visible`）或点击后聚焦 |
| 按下 | 指针在命中区内按下且未释放（`:active`） |
| 禁用 | 组件标记为不可操作（原生 disabled 或 `aria-disabled="true"`），不响应指针与键盘 |
| 加载 | 组件自身承担异步等待，渲染占位并设 `aria-busy="true"` |
| 空 | 组件绑定的数据为空，渲染空态说明 |
| 错误 | 组件绑定的数据加载失败，渲染错误说明与恢复入口 |

组件状态矩阵如下，单元格里的 VR 编号指向「设计约束·界面几何与视觉规则」的对应行。

| 组件 | 默认 | 悬停 | 聚焦 | 按下 | 禁用 | 加载 | 空 | 错误 |
|---|---|---|---|---|---|---|---|---|
| 文件标签 | 图标 `color.file.text-muted`，无选中标记（VR-03） | 白底、图标 `color.file.text`（VR-04） | 2px 焦点环、偏移 2px（VR-05） | 底 `color.file.subtle`、图标 `color.file.text`（VR-06） | 不适用：数据状态不改变标签可用性，404 时仍需可切换以显示不存在块 | 不适用：加载体现在内容区骨架 | 不适用：标签不承载数据 | 不适用：错误在内容区错误块表达 |
| 文件页容器 `COMP-F04-001` | 列表态，头部与内容区可见（VR-15 至 VR-19） | 不适用：容器不接收指针态 | 不适用：容器不聚焦，焦点进入内部控件 | 不适用：容器不可点击 | 不适用：整页不禁用，404 用不存在块替代 | 骨架可见，筛选禁用，内容区 `aria-busy="true"`（VR-44、VR-45） | 空态块可见，筛选可用（VR-29 至 VR-31） | 错误态块可见，筛选禁用，块 `role="alert"`（VR-32、VR-33） |
| 文件列表 `COMP-F04-002` | 列表可见，行数等于 `files.length`（VR-20 至 VR-23） | 不适用：列表不可交互 | 不适用：列表不聚焦 | 不适用：列表不可点击 | 不适用：列表不整体禁用 | 不适用：加载时列表不渲染，由骨架替代 | 不适用：空态不渲染列表 | 不适用：错误态不渲染列表 |
| 文件行 `COMP-F04-003` | 两行文本布局，名称单行省略（VR-21、VR-24 至 VR-28） | 不适用：行不可点击，不设悬停反馈 | 不适用：行不在聚焦序列 | 不适用：行不可点击 | 不适用：行不单独禁用 | 不适用：加载时行不渲染 | 不适用：空态行数为 0 | 不适用：错误态行数为 0 |
| 类别徽标 `COMP-F04-004` | 文字为产物、上传或工作区，中性底（VR-26） | 不适用：徽标不可交互 | 不适用：徽标不可聚焦 | 不适用：徽标不可点击 | 不适用：徽标不单独禁用 | 不适用：加载时徽标不渲染 | 不适用：徽标只随行出现 | 不适用：徽标只随行出现 |
| 文件页按钮 `COMP-F04-005` | primary 与 ghost 两种默认样式（VR-35、VR-40），ghost 有「刷新」与「返回会话列表」两个实例 | 底与边框变化（VR-36、VR-41） | 2px 焦点环、偏移 2px（VR-38、VR-43） | primary 底加深并位移 1px，ghost 底变浅（VR-37、VR-42） | 重试请求进行中的 primary 禁用并显示「重试中…」（VR-39） | primary 的加载与禁用合并为同一状态（VR-39） | 不适用：按钮不承载数据 | 不适用：按钮是恢复入口，不进入错误态 |
| 文件类别筛选 `COMP-F04-006` | 四个固定选项（VR-09、VR-10） | 边框加深（VR-11） | 2px 焦点环、偏移 2px（VR-12） | 底 `color.file.subtle`（VR-13） | 加载、错误、不存在三态下禁用（VR-14） | 不适用：筛选的等待以禁用表达，不转圈 | 不适用：选项固定四项，不随数据变化 | 不适用：选项是固定枚举，无校验错误 |
| 空态块 `COMP-F04-007` | 不适用：块只在空态渲染 | 不适用：块不可交互，内部按钮另有状态 | 不适用：块不聚焦 | 不适用：块不可点击 | 不适用：块无禁用形态 | 不适用：加载时由骨架替代 | 标题、说明与「刷新」按钮可见（VR-29 至 VR-31、VR-40 至 VR-43），容器 `data-state="empty"` | 不适用：块与错误态互斥 |
| 错误态块 `COMP-F04-008` | 不适用：块只在错误态渲染 | 不适用：块不可交互，内部按钮另有状态 | 不适用：块不聚焦 | 不适用：块不可点击 | 不适用：块无禁用形态 | 不适用：块在请求结束后出现 | 不适用：块与空态互斥 | 标题、说明与「重试」按钮可见，`role="alert"`（VR-32、VR-33、VR-35 至 VR-39） |
| 会话不存在块 `COMP-F04-009` | 不适用：块只在 404 态渲染 | 不适用：块不可交互，内部按钮另有状态 | 不适用：块不聚焦 | 不适用：块不可点击 | 不适用：块无禁用形态 | 不适用：块在请求结束后出现 | 不适用：404 与空态互斥 | 标题「会话不存在」、说明与「返回会话列表」按钮可见，无重试，容器 `data-state="not-found"`；按钮状态见文件页按钮行（VR-29、VR-31、VR-34、VR-40 至 VR-43） |
| 加载骨架 `COMP-F04-010` | 不适用：骨架只在加载态渲染 | 不适用：骨架不可交互 | 不适用：骨架不聚焦 | 不适用：骨架不可点击 | 不适用：骨架无禁用形态 | 三行骨架，占住行高（VR-44、VR-45） | 不适用：骨架只在加载态渲染 | 不适用：骨架只在加载态渲染 |

选中变体：文件标签被选中时显示 2×24 的左侧标记、图标色改为 `color.file.accent`，并设 `aria-selected="true"`；未选中的标签保持默认态（VR-07、VR-08）。

页面状态转移如下，事件编号供 `frontend.md` 的请求层与 `test.md` 的状态用例引用。

| 事件 | 前置状态 | 目标状态 | 副作用 |
|---|---|---|---|
| E1 激活「文件」标签或首次挂载 | 任意 | 加载 | 读取当前会话标识；筛选取默认「全部」或本次会话保留值；发起一次列表请求；筛选禁用；内容区 `aria-busy="true"` |
| E2 筛选变更 | 列表或空 | 加载 | 中止在途请求（若有）；以新类别重发；骨架行数取上次列表行数，无上次列表时取 3 |
| E3 请求成功且 `files.length` 大于 0 | 加载 | 列表 | 渲染行；`aria-busy` 置 false；筛选可用 |
| E4 请求成功且 `files.length` 等于 0 | 加载 | 空 | 渲染空态块；不渲染行，不显示总数 |
| E5 请求失败（网络错误、5xx、10 秒超时） | 加载 | 错误 | 渲染错误块并设 `role="alert"`；行数为 0；筛选禁用；焦点移到错误标题 |
| E6 响应 404 | 加载 | 会话不存在 | 渲染不存在块；不渲染空态与列表；不提供重试；显示「返回会话列表」按钮；筛选禁用；焦点移到不存在块标题 |
| E7 点击「重试」 | 错误 | 加载 | 按钮转「重试中…」并禁用；重发同一筛选；焦点移到内容区状态容器；请求结束后按钮恢复 |
| E8 点击「刷新」 | 空 | 加载 | 重发当前筛选；骨架 3 行；焦点移到内容区状态容器 |
| E9 切到其它标签或关闭右栏 | 加载 | 卸载 | 中止在途请求；不进入错误态；不弹提示 |
| E10 加载中再次变更筛选 | 加载 | 加载 | 中止旧请求并重发；不出现空态或错误态中间帧 |
| E11 程序触发列表态下的「重试」 | 列表 | 列表 | 保持原状态，DOM 与请求计数不变 |
| E12 重试请求进行中再次点击「重试」 | 加载 | 加载 | 按钮禁用，不产生第二次请求 |
| E13 点击「返回会话列表」 | 会话不存在 | 卸载 | 导航到会话列表；文件页卸载；不重发列表请求；不进入错误态 |

E11 与 E12 是非法事件用例，断言非法事件不改变状态；E13 是会话不存在态的显式离开动作，导航目标与方式由 `frontend.md` 定。

### 空态、加载、错误与权限

组件八态描述组件，页面状态描述整块内容区；文件页把组件的加载、空、错误三态组合成页面态，另按 404 单独区分会话不存在态，两处用同一套状态词。

- 空态：触发条件是请求成功且 `files=[]`，展示标题「暂无文件」、说明「会话内产生的产物、上传与工作区文件会显示在这里」与 ghost 按钮「刷新」；行数为 0，不显示总数，容器标记 `data-state="empty"`，筛选保持可用。
- 加载：触发条件是进入标签、筛选变更、点击重试或点击刷新；展示 3 行骨架（筛选变更时取上次行数），筛选禁用，内容区 `aria-busy="true"`，加载态持续到请求 settle，超过 10 秒按请求失败处理。
- 错误：触发条件是网络错误、5xx 响应或超时；展示错误标题「文件列表加载失败」、说明「请检查网络后重试」与 primary 按钮「重试」；行数为 0，容器标记 `data-state="error"`，块上设 `role="alert"`，不展示错误码与接口原文，筛选禁用。
- 会话不存在：触发条件是请求返回 404；展示标题「会话不存在」、说明「请从会话列表重新进入」与 ghost 按钮「返回会话列表」，点击按钮导航到会话列表；不提供重试，不渲染空态与列表，容器标记 `data-state="not-found"`，筛选禁用。
- 权限：不涉及。依据是 `product.md` 限定文件页只读，六条验收标准只定义 404 未定义 403，本页不新增权限态节点。重新评估条件是会话级权限模型上线、接口出现 403 语义、或验收补充无权限场景，任一成立即重评。
- 状态互斥：同一时刻内容区只渲染列表、空态块、错误态块、不存在块、骨架五者之一，任何两个状态节点同时出现即视为实现错误；空态与 404 态互斥，这是 `AC-FILE-001-06` 的观察点。

### 令牌与可访问性

令牌来源与变更项：本次新增 `file.color` 组 11 个颜色令牌，来源是本 spec；不修改既有令牌，不新增尺寸、排版与动效令牌，尺寸与字号写在「设计约束·界面几何与视觉规则」。DTCG 定义如下，令牌路径 `file.color.<名>` 对应 CSS 变量 `--file-color-<名>`。

```json
{
  "file": {
    "$description": "会话右栏文件页（FP-F04-001）颜色令牌",
    "color": {
      "$type": "color",
      "panel-bg":      { "$value": "#F7F3EA", "$description": "文件页面板底色" },
      "surface":       { "$value": "#FFFFFF", "$description": "列表、行与输入控件的白底" },
      "text":          { "$value": "#2B241A", "$description": "标题与主文本" },
      "text-muted":    { "$value": "#6B5F4E", "$description": "辅助文本、默认图标与禁用文字" },
      "border":        { "$value": "#8F8069", "$description": "列表边框、行分隔线、次按钮边框与输入框边框" },
      "focus":         { "$value": "#6B3F16", "$description": "键盘焦点环" },
      "accent":        { "$value": "#7A4A1E", "$description": "选中标记、选中图标与 primary 按钮底" },
      "accent-strong": { "$value": "#4A2A0E", "$description": "primary 按钮悬停与按下底" },
      "danger":        { "$value": "#8C2F1B", "$description": "错误标题与错误块边框" },
      "subtle":        { "$value": "#EFE7D8", "$description": "徽标底、骨架填充与按下态底" },
      "badge-text":    { "$value": "#4A3F2E", "$description": "类别徽标文字" }
    }
  }
}
```

令牌影响面的三句结论：受影响组件是 `COMP-F04-001` 至 `COMP-F04-010` 共 10 个，另有复用标签壳的「文件」标签实例不新增编号；受影响页面是会话右栏文件页 1 个，既有三标签与其它页面不受影响；视觉基线需新建 1180 与 1600 两档，1280 条件档按同宽复测，375 档不渲染，768 档随壳折叠待裁，暂不登记基线。令牌变更记录见 `specs/changes/CHG-FILE-145/token-change.md`，状态为草稿，待前端应用后置完成。

令牌与视觉规则的对应：面板底 VR-16、白底 VR-20、正文色 VR-19 与 VR-24、辅助色 VR-25 与 VR-31、边框 VR-20、VR-22 与 VR-40、焦点环 VR-05、VR-12、VR-38、VR-43、强调色 VR-07、VR-08、VR-35、强调深色 VR-36 与 VR-37、错误色 VR-32 与 VR-33、浅底 VR-06、VR-13、VR-26、VR-39、VR-42、徽标文字 VR-26。

语义与 ARIA 登记如下。

| 元素 | 角色与属性 | 名称与取值 |
|---|---|---|
| 文件页区域 | `role="region"`、`aria-labelledby` | 名称取面板标题文本「文件」 |
| 面板标题 | `h2` | 文本「文件」 |
| 文件标签 | 沿用壳的标签语义（`role="tab"` 与 `aria-selected`，具体以壳为准），补 `aria-controls` | 名称「文件」，`title="文件"` |
| 文件类别筛选 | 原生 `<select>`、`aria-label` | 名称「文件类别筛选」，选项「全部、产物、上传、工作区」 |
| 文件列表 | `<ul>` 与 `<li>` | 行数等于 `files.length` |
| 加载区域 | `role="status"`、`aria-busy="true"`、`aria-label` | 名称「正在加载文件列表」 |
| 错误态块 | `role="alert"` | 文本标题与说明 |
| 返回会话列表按钮 | 原生 `<button type="button">` | 名称「返回会话列表」（C-13） |
| 装饰图标 | `aria-hidden="true"` | 不参与播报 |

焦点管理规则：请求失败时焦点移到错误块标题（标题可聚焦并设 `tabindex="-1"`）；点击重试或刷新后焦点移到内容区状态容器（`role="status"`、`tabindex="-1"`），加载完成不主动移动焦点；404 时焦点移到不存在块标题，Tab 下一站为「返回会话列表」按钮，激活按钮后离开文件页；筛选变更时焦点留在筛选控件，加载与结果由 `aria-busy` 与状态播报区通知；标签切换后焦点留在新激活的标签。

可访问性七项与文案、语义结构、键盘路径自检如下。结论分为设计阶段核对通过、按计算值成立、例外登记与待验证四类，待验证项的证据尚未产出，不判通过；实现后由前端与验收复验。

| 检查项 | 结论 | 数值与 WCAG 条目 | 证据位置 |
|---|---|---|---|
| 键盘操作 | 待验证（设计规则已定） | 主路径只用 Tab、Shift+Tab、Enter、Space 完成激活标签、切换筛选、激活状态块按钮与返回会话列表；Esc 不适用，因为本页没有浮层；焦点可从头走到尾，不存在键盘陷阱，标签组内部移动沿用壳；对应 2.1.1、2.1.2 与 2.4.3 | 焦点管理规则；阶段二键盘走查记录未产出（阶段二未开始），计划落点 `docs/testing/ACCEPT-CHG-FILE-145-<验收日期>.md` 证据节，待验证 |
| 焦点可见 | 通过（设计核对） | 环宽 2px、偏移 2px、环色对面板底 8.08:1、对白底 8.94:1，可见面积 100%，对应 2.4.7 与 2.4.11 | VR-05、VR-12、VR-38、VR-43、VR-48 |
| 可访问名称 | 通过（设计核对） | 标签「文件」、筛选「文件类别筛选」、按钮「重试」「重试中…」「刷新」「返回会话列表」、区域「文件」，对应 4.1.2；装饰图标对辅助技术隐藏 | 文案表与语义与 ARIA 登记表 |
| 对比度 | 通过（计算值） | 正文 13.84:1 与 15.33:1、辅助 5.62:1 与 6.23:1、徽标 8.37:1、按钮 7.43:1、边框 3.47:1 与 3.85:1、焦点环 8.08:1、错误 7.47:1，对应 1.4.3 与 1.4.11；禁用态 5.07:1 单独登记；「刷新」与「返回会话列表」同为 ghost 按钮，按 VR-40 至 VR-43 的同一组值判定 | VR-03 至 VR-43 各行的对比度项，按 WCAG 相对亮度公式计算 |
| 错误识别 | 通过（设计核对） | 错误块给出原因「请检查网络后重试」与恢复入口「重试」，`role="alert"`，颜色之外有文字；会话不存在属不可恢复错误，给出原因「请从会话列表重新进入」与恢复入口「返回会话列表」，两类恢复入口分开，对应 3.3.1 与 3.3.3；不展示错误码 | 文案表 C-07 至 C-09、C-11、C-13、VR-32、VR-33、VR-40 至 VR-43 |
| 减少动效 | 通过（设计核对） | 非必要过渡仅 120ms，减少动效偏好下为 0ms，对应 2.3.3；骨架静态无脉冲 | VR-46、VR-47 |
| 目标尺寸 | 例外登记 | 按钮 88×44、筛选 96×32，对应 2.5.8；标签 32×44 低于 44×44，作为壳约束例外登记，批准人用户 | VR-01、VR-09、VR-35、VR-40；待验证的设计决策第一条 |
| 文案 | 通过（设计核对） | 固定文案见文案表，本轮中文单语，译法为 N/A | 文案表 |
| 语义结构 | 通过（设计核对） | 区域 `role="region"` 与 `aria-labelledby`，列表 `ul` 与 `li`，标题 `h2` 不跳级，异步结果进入状态播报区 | 语义与 ARIA 登记表 |
| 键盘路径 | 待验证（设计规则已定） | Tab 顺序为文件标签、筛选、状态块内按钮；错误出现时焦点移到错误标题，重试后焦点移到加载区域；404 时焦点移到不存在块标题，下一站为「返回会话列表」按钮；标签组内部方向键移动沿用壳 | 焦点管理规则；阶段二键盘走查记录未产出（阶段二未开始），计划落点同上，待验证 |

文案逐字固定如下，测试断言以本表为准。

| 标识 | 文案 | 出现位置 | 裁定人 |
|---|---|---|---|
| C-01 | 文件 | 标签名称与面板标题 | 产品（`product.md` 入口名称） |
| C-02 | 文件类别筛选 | 筛选可访问名称 | 设计 |
| C-03 | 全部、产物、上传、工作区 | 筛选四个选项 | 产品（`AC-FILE-001-05` 的三类名称）与设计（「全部」） |
| C-04 | 暂无文件 | 空态标题 | 设计 |
| C-05 | 会话内产生的产物、上传与工作区文件会显示在这里 | 空态说明 | 设计 |
| C-06 | 刷新 | 空态按钮 | 设计 |
| C-07 | 文件列表加载失败 | 错误态标题 | 设计 |
| C-08 | 请检查网络后重试 | 错误态说明 | 设计 |
| C-09 | 重试、重试中… | 错误态 primary 按钮的默认与加载文案 | 设计 |
| C-10 | 会话不存在 | 不存在态标题 | 产品（`AC-FILE-001-06`） |
| C-11 | 请从会话列表重新进入 | 不存在态说明 | 设计 |
| C-12 | 正在加载文件列表 | 加载区域可访问名称 | 设计 |
| C-13 | 返回会话列表 | 不存在态 ghost 按钮 | 设计 |

译法：本轮只交付中文，译法登记为 N/A；重新评估条件是界面进入多语言交付，任一非中文语言上线即补译法列。术语：「文件页」指会话右栏「文件」标签呈现的只读文件列表，全文只用这一个说法；「会话不存在」指接口 404 对应的页面态，与空态、错误态分开命名。

### 设计约束

- 组件体系：右栏壳几何（40 宽图标条与 280 宽内容区）与标签结构以 `F01` 的 `FP-F01-008`、`FP-F01-009` 为准，本次只在图标条追加第 4 个标签，不改壳的尺寸、顺序与前三个标签；新组件层级都落在文件页容器内部，不进入全局组件层。
- 视觉基调：沿用 `FP-F01-004` 的暖纸底加白卡基调，文件页底色与白卡分别取 `color.file.panel-bg` 与 `color.file.surface`。
- 性能预算：一次进入文件页只发一次列表请求，重试与刷新是仅有的重发入口，不做轮询、预取与本地缓存；该约束来自 `AC-FILE-001-04` 对请求计数的观察口径。
- 分页与总数：不渲染分页控件，不显示总数，行数取接口返回列表长度；分页参数与默认页由 `frontend.md` 定，本次不改接口契约。
- 只读边界：不出现预览、下载、删除、移动、重命名与上传入口，依据是 `product.md` 的「范围与非目标」。
- 文案边界：六条验收标准涉及的文案逐字固定，界面不展示接口错误码与英文原文。
- 单列窄栏：内容区单列排布，不出现横向滚动，文件名超出时单行省略，完整名称放在 `title`。
- 404 返回入口：会话不存在块提供「返回会话列表」按钮，按钮只做导航，不重发列表请求，也不清除本次会话保留的筛选值；导航目标与方式由 `frontend.md` 定。
- 标题层级：面板标题取 `h2`，与所在会话页的一级标题 `h1` 构成两级；若壳内已有同级标题，由 `frontend.md` 统一层级，不跨级。
- 兼容：375 档右栏不渲染，文件页不可达（`FP-F01-008`）；768 至 1179 档随壳折叠，本页不新增断点与形态，折叠后的承载几何由 `F01` 的待裁项决定。

断点登记如下，字号在四档之间没有变化。

| 断点 | 内容区宽度 | 文件页形态 | 标签位置 | 字号变化 |
|---|---|---|---|---|
| 375 | 0 | 不渲染，文件页不可达（`FP-F01-008`） | 不渲染 | 无 |
| 768 至 1179 | 随壳 | 折叠态，内容区宽度取壳提供的承载宽度，不小于 280px | 图标条 | 无 |
| 1180 至 1599 | 280px | 常驻 40 宽图标条加 280 宽内容区 | 图标条第 4 位 | 无 |
| 1600 及以上 | 280px | 同 1180 档，不随视口拉宽 | 图标条第 4 位 | 无 |

界面几何与视觉规则如下。采样方式 S1 取计算样式（`getComputedStyle`），S2 取元素矩形（`getBoundingClientRect`），S3 按 WCAG 相对亮度公式计算前景与背景的比，S4 取截图中心 8×8 像素区域的颜色。容差 T1 逐字相等，T2 为 ±0.5px，T3 为不低于表中阈值（比值四舍五入保留两位），T4 为 0 毫秒。断点一列写「可渲染档」，指 768 及以上且右栏实际渲染的档位。

| 编号 | 选择器 | 属性 | 数值 | 单位 | 断点 | 采样点 | 容差 |
|---|---|---|---|---|---|---|---|
| VR-01 | `[data-testid="file-tab"]` | width；height | 32；44 | px | 可渲染档 | S2 | T2 |
| VR-02 | `[data-testid="file-tab"] [data-icon]` | width；height | 20；20 | px | 可渲染档 | S2 | T2 |
| VR-03 | `[data-testid="file-tab"]` | color；对比度（图标与面板底） | #6B5F4E；5.62 | sRGB；:1 | 可渲染档 | S1；S3 | T1；T3（不低于 3:1） |
| VR-04 | `[data-testid="file-tab"]:hover` | background-color；color；对比度（图标与白底） | #FFFFFF；#2B241A；15.33 | sRGB；sRGB；:1 | 可渲染档 | S1；S3 | T1；T1；T3（不低于 3:1） |
| VR-05 | `[data-testid="file-tab"]:focus-visible` | outline-width；outline-offset；outline-color；对比度（环与面板底） | 2；2；#6B3F16；8.08 | px；px；sRGB；:1 | 可渲染档 | S1；S3 | T1；T1；T1；T3（不低于 3:1） |
| VR-06 | `[data-testid="file-tab"]:active` | background-color；color；对比度（图标与浅底） | #EFE7D8；#2B241A；12.48 | sRGB；sRGB；:1 | 可渲染档 | S1；S3 | T1；T1；T3（不低于 3:1） |
| VR-07 | `[data-testid="file-tab"][aria-selected="true"]::before` | width；height；background-color；inset-inline-start；对比度（标记与面板底） | 2；24；#7A4A1E；0；6.71 | px；px；sRGB；px；:1 | 可渲染档 | S2；S1；S3 | T2；T2；T1；T2；T3（不低于 3:1） |
| VR-08 | `[data-testid="file-tab"][aria-selected="true"]` | color；对比度（图标与面板底） | #7A4A1E；6.71 | sRGB；:1 | 可渲染档 | S1；S3 | T1；T3（不低于 3:1） |
| VR-09 | `[data-testid="file-filter"]` | width；height | 96；32 | px | 可渲染档 | S2 | T2 |
| VR-10 | `[data-testid="file-filter"]` | border-width；border-style；border-color；border-radius；background-color；color；font-size；line-height；对比度（边框与白底） | 1；solid；#8F8069；4；#FFFFFF；#2B241A；12；16；3.85 | px；无；sRGB；px；sRGB；sRGB；px；px；:1 | 可渲染档 | S1；S3 | T1；T1；T1；T1；T1；T1；T1；T1；T3（不低于 3:1） |
| VR-11 | `[data-testid="file-filter"]:hover` | border-color；对比度（边框与白底） | #2B241A；15.33 | sRGB；:1 | 可渲染档 | S1；S3 | T1；T3（不低于 3:1） |
| VR-12 | `[data-testid="file-filter"]:focus-visible` | outline-width；outline-offset；outline-color；对比度（环与面板底） | 2；2；#6B3F16；8.08 | px；px；sRGB；:1 | 可渲染档 | S1；S3 | T1；T1；T1；T3（不低于 3:1） |
| VR-13 | `[data-testid="file-filter"]:active` | background-color | #EFE7D8 | sRGB | 可渲染档 | S1 | T1 |
| VR-14 | `[data-testid="file-filter"]:disabled` | background-color；color；border-color；cursor；对比度（文字与面板底） | #F7F3EA；#6B5F4E；#8F8069；default；5.62 | sRGB；sRGB；sRGB；无；:1 | 可渲染档 | S1；S3 | T1；T1；T1；T1；T3（不低于 4.5:1） |
| VR-15 | `[data-testid="file-panel"]` | width | 280 | px | 1180 及以上 | S2 | T2 |
| VR-16 | `[data-testid="file-panel"]` | background-color | #F7F3EA | sRGB | 可渲染档 | S1；S4 | T1 |
| VR-17 | `[data-testid="file-panel"]` | padding | 12 | px | 可渲染档 | S1 | T1 |
| VR-18 | `[data-testid="file-panel"] [data-testid="file-panel-header"]` | height；column-gap | 32；12 | px；px | 可渲染档 | S2；S1 | T2；T1 |
| VR-19 | `[data-testid="file-panel-title"]` | font-size；line-height；font-weight；color；对比度（文字与面板底） | 14；20；600；#2B241A；13.84 | px；px；数值；sRGB；:1 | 可渲染档 | S1；S3 | T1；T1；T1；T1；T3（不低于 4.5:1） |
| VR-20 | `[data-testid="file-list"]` | border-width；border-style；border-color；border-radius；background-color；对比度（边框与白底、面板底） | 1；solid；#8F8069；4；#FFFFFF；3.85 与 3.47 | px；无；sRGB；px；sRGB；:1 | 可渲染档 | S1；S3 | T1；T1；T1；T1；T1；T3（不低于 3:1） |
| VR-21 | `[data-testid="file-row"]` | height；padding；column-gap；grid-template-columns | 56；8 12；8；20px 1fr | px；px；px；px | 可渲染档 | S2；S1 | T2；T2；T1；T1 |
| VR-22 | `[data-testid="file-row"] + [data-testid="file-row"]` | border-top-width；border-top-style；border-top-color；对比度（分隔线与白底） | 1；solid；#8F8069；3.85 | px；无；sRGB；:1 | 可渲染档 | S1；S3 | T1；T1；T1；T3（不低于 3:1） |
| VR-23 | `[data-testid="file-panel"]` 与 `[data-testid="file-list"]` | overflow-x；scrollWidth 与 clientWidth 的比较 | hidden；scrollWidth 不大于 clientWidth | 无；px | 可渲染档 | S1；S2 | T1；T1 |
| VR-24 | `[data-testid="file-name"]` | font-size；line-height；color；white-space；overflow；text-overflow；对比度（文字与白底） | 13；18；#2B241A；nowrap；hidden；ellipsis；15.33 | px；px；sRGB；无；无；无；:1 | 可渲染档 | S1；S3 | T1；T1；T1；T1；T1；T1；T3（不低于 4.5:1） |
| VR-25 | `[data-testid="file-meta"]` | font-size；line-height；color；对比度（文字与白底） | 12；16；#6B5F4E；6.23 | px；px；sRGB；:1 | 可渲染档 | S1；S3 | T1；T1；T1；T3（不低于 4.5:1） |
| VR-26 | `[data-testid="file-badge"]` | font-size；line-height；padding；border-radius；background-color；color；对比度（文字与徽标底） | 11；16；1 6；4；#EFE7D8；#4A3F2E；8.37 | px；px；px；px；sRGB；sRGB；:1 | 可渲染档 | S1；S3 | T1；T1；T1；T1；T1；T1；T3（不低于 4.5:1） |
| VR-27 | `[data-testid="file-row"] [data-icon]` | width；height；aria-hidden | 20；20；true | px；px；无 | 可渲染档 | S2；S1 | T2；T2；T1 |
| VR-28 | `[data-testid="file-meta-separator"]` | font-size；line-height；color；margin-inline | 12；16；#6B5F4E；4 | px；px；sRGB；px | 可渲染档 | S1 | T1 |
| VR-29 | `[data-testid="file-state"]` | min-height；padding；align-items；text-align | 168；24 16；center；center | px；px；无；无 | 可渲染档 | S2；S1 | T2；T2；T1；T1 |
| VR-30 | `[data-testid="file-state-title"]` | font-size；line-height；font-weight | 13；20；600 | px；px；数值 | 可渲染档 | S1 | T1 |
| VR-31 | `[data-testid="file-state-desc"]` | font-size；line-height；color；对比度（文字与面板底） | 12；18；#6B5F4E；5.62 | px；px；sRGB；:1 | 可渲染档 | S1；S3 | T1；T1；T1；T3（不低于 4.5:1） |
| VR-32 | `[data-testid="file-state"][data-state="error"] [data-testid="file-state-title"]` | color；对比度（文字与面板底） | #8C2F1B；7.47 | sRGB；:1 | 可渲染档 | S1；S3 | T1；T3（不低于 4.5:1） |
| VR-33 | `[data-testid="file-state"][data-state="error"]` | border-width；border-style；border-color；border-radius；对比度（边框与面板底） | 1；solid；#8C2F1B；4；7.47 | px；无；sRGB；px；:1 | 可渲染档 | S1；S3 | T1；T1；T1；T1；T3（不低于 3:1） |
| VR-34 | `[data-testid="file-state"][data-state="not-found"] [data-testid="file-state-title"]` | color | #2B241A | sRGB | 可渲染档 | S1 | T1 |
| VR-35 | `[data-testid="file-retry"]` | min-width；height；border-radius；background-color；color；font-size；line-height；font-weight；padding；对比度（文字与按钮底） | 88；44；4；#7A4A1E；#FFFFFF；13；20；500；0 12；7.43 | px；px；px；sRGB；sRGB；px；px；数值；px；:1 | 可渲染档 | S2；S1；S3 | T2；T2；T1；T1；T1；T1；T1；T1；T1；T3（不低于 4.5:1） |
| VR-36 | `[data-testid="file-retry"]:hover` | background-color；对比度（文字与按钮底） | #4A2A0E；12.89 | sRGB；:1 | 可渲染档 | S1；S3 | T1；T3（不低于 4.5:1） |
| VR-37 | `[data-testid="file-retry"]:active` | background-color；transform | #4A2A0E；translateY(1px) | sRGB；px | 可渲染档 | S1；S2 | T1；T2 |
| VR-38 | `[data-testid="file-retry"]:focus-visible` | outline-width；outline-offset；outline-color；对比度（环与面板底） | 2；2；#6B3F16；8.08 | px；px；sRGB；:1 | 可渲染档 | S1；S3 | T1；T1；T1；T3（不低于 3:1） |
| VR-39 | `[data-testid="file-retry"][aria-busy="true"]` | background-color；color；cursor；对比度（文字与浅底） | #EFE7D8；#6B5F4E；default；5.07 | sRGB；sRGB；无；:1 | 可渲染档 | S1；S3 | T1；T1；T1；T3（禁用态例外，实测 5.07:1） |
| VR-40 | `[data-testid="file-refresh"]`、`[data-testid="file-return"]` | min-width；height；border-width；border-style；border-color；border-radius；background-color；color；font-size；line-height；font-weight；padding；对比度（边框与面板底） | 88；44；1；solid；#8F8069；4；transparent；#2B241A；13；20；500；0 12；3.47 | px；px；px；无；sRGB；px；sRGB；sRGB；px；px；数值；px；:1 | 可渲染档 | S2；S1；S3 | T2；T2；T1；T1；T1；T1；T1；T1；T1；T1；T1；T1；T3（不低于 3:1） |
| VR-41 | `[data-testid="file-refresh"]:hover`、`[data-testid="file-return"]:hover` | background-color；border-color | #FFFFFF；#2B241A | sRGB；sRGB | 可渲染档 | S1 | T1 |
| VR-42 | `[data-testid="file-refresh"]:active`、`[data-testid="file-return"]:active` | background-color | #EFE7D8 | sRGB | 可渲染档 | S1 | T1 |
| VR-43 | `[data-testid="file-refresh"]:focus-visible`、`[data-testid="file-return"]:focus-visible` | outline-width；outline-offset；outline-color；对比度（环与面板底） | 2；2；#6B3F16；8.08 | px；px；sRGB；:1 | 可渲染档 | S1；S3 | T1；T1；T1；T3（不低于 3:1） |
| VR-44 | `[data-testid="file-skeleton"]` | 行数；行高；块的 background-color；border-radius | 3；56；#EFE7D8；2 | 行；px；sRGB；px | 可渲染档 | S2；S1 | T1；T2；T1；T1 |
| VR-45 | `[data-testid="file-skeleton"] [data-skeleton-block]` | 图标块宽高；首行条宽高；次行条宽高 | 20 与 20；140 与 12；96 与 10 | px | 可渲染档 | S2 | T2 |
| VR-46 | `[data-testid="file-tab"]`、`[data-testid="file-filter"]`、`[data-testid="file-retry"]`、`[data-testid="file-refresh"]`、`[data-testid="file-return"]` | transition-property；transition-duration；transition-timing-function | background-color、border-color、color、transform；120；ease-out | 无；ms；无 | 可渲染档 | S1 | T1；T4；T1 |
| VR-47 | 上列五个选择器在 `prefers-reduced-motion: reduce` 下 | transition-duration | 0 | ms | 可渲染档（媒体模拟） | S1 | T4 |
| VR-48 | 图标条与聚焦控件 | overflow（父容器）；焦点环可见面积 | 非 hidden；100 | 无；百分比 | 可渲染档 | S2 与截图 | T1；可见面积不低于 90% |
| VR-49 | `[data-testid="file-panel-title"]` 与 `[data-testid="file-name"]`、`[data-testid="file-meta"]`、`[data-testid="file-badge"]` | font-size | 14、13、12、11 | px | 768、1180、1600 三档 | S1 | T1 |

内容格式规则如下，测试断言以本表为准。

| 编号 | 对象 | 规则 | 样例 | 断言与容差 |
|---|---|---|---|---|
| FR-01 | 大小 | 按 1024 进制换算；小于 1024 用 B，小于 1048576 用 KB，其余用 MB；保留 1 位小数并四舍五入；数值与单位之间 1 个半角空格；四舍五入后数值达到 1024 且单位不是 MB 时升一级重算 | 0 显示 0.0 B；1023 显示 1023.0 B；1536 显示 1.5 KB；1048575 显示 1.0 MB；1048576 显示 1.0 MB；1572864 显示 1.5 MB | 展示值与规则计算值之差不超过 0.1，单位只取 B、KB、MB |
| FR-02 | 类别 | artifact 显示产物，upload 显示上传，workspace 显示工作区；三类以外不预期，收到未知值时显示原值文本 | 三类各一条 | 文本逐字相等；筛选选项只含「全部」与三类 |
| FR-03 | 时间 | 本地时区的同自然日显示「今天 HH:mm」，同自然年非本日显示「MM-DD HH:mm」，其它年显示「YYYY-MM-DD」；`datetime` 属性写含时区偏移的 ISO 8601；`title` 写 `YYYY-MM-DD HH:mm:ss` | 2026-12-11T09:05+08:00 显示 今天 09:05；2026-03-02T10:00+08:00 显示 03-02 10:00；2025-12-11T17:33+08:00 显示 2025-12-11 | 与注入时钟的期望值逐字相等；跨日边界按渲染时刻的自然日判定 |
| FR-04 | 页面态标记 | 内容区容器 `data-state` 取 loading、list、empty、error、not-found 五值之一；空态、错误态、不存在态的标题与说明用文案表 C-04 至 C-11；同一时刻只出现一个状态节点 | 五态各一条 | `data-state` 取值唯一；empty 与 not-found 不同时出现 |
| FR-05 | 行数与顺序 | 行按接口返回顺序渲染，不本地过滤、不重排、不截断；行数等于 `files.length`；不显示总数与分页控件 | 接口返回 3 条时显示 3 行 | 行数与列表长度之差为 0 |
| FR-06 | 文件名 | 按纯文本渲染，不解析标记；完整名称写入 `title`；超宽时单行省略 | 名称含尖括号与长文本时原样显示 | 文本与 `name` 逐字相等；省略后仍可从 `title` 读到完整名称 |
| FR-07 | 不存在态返回入口 | 会话不存在态显示 ghost 按钮「返回会话列表」，文案逐字取 C-13；点击后导航到会话列表；错误态与空态不显示该按钮，不存在态不提供重试 | 会话不存在态显示按钮；空态与错误态无该节点 | `[data-testid="file-return"]` 在不存在态存在且文案为「返回会话列表」；在空态与错误态不存在 |

本次不适用的界面细则与理由如下。

- RTL：不适用，目标语言只有中文；重新评估条件是界面进入阿拉伯语或希伯来语市场，或合作方要求 RTL。
- 深色主题：不适用，现有界面只有暖纸底单主题；重新评估条件是产品上线深色模式，届时按语义令牌映射重算本页对比度。
- 打印与导出：不适用，`product.md` 的非目标包含不做下载与交付导出；重新评估条件是文件页提供打印或导出入口。
- 图表与手势：不适用，本页没有图表与触控手势；重新评估条件是列表加入可视化或滑动手势。

## 二、设计点与页面、交互说明

### 设计点承接表

| 需求点编号 | 设计点 | 页面或组件 | 交互说明 | 依赖 |
|---|---|---|---|---|
| `REQ-F04-001` | 右栏入口、三类聚合列表与四字段行、四种页面态、四项固定筛选、焦点与状态播报 | 文件页（`COMP-F04-001` 至 `COMP-F04-010`，复用「文件」标签） | 激活标签发起一次请求；有数据显示列表，无数据显示空态，失败显示错误与重试，404 显示不存在块与「返回会话列表」；筛选变更中止旧请求并重发；切走标签中止请求 | `product.md` 的六条验收标准；`F01` 的 `FP-F01-008`、`FP-F01-009` 壳几何 |

验收标准与设计承接的对应如下。

| 验收标准 | 设计承接 |
|---|---|
| `AC-FILE-001-01` | 文件标签与行数一致：VR-01 至 VR-08、状态转移 E1 与 E3、FR-05 |
| `AC-FILE-001-02` | 行内四字段：VR-24 至 VR-28、FR-01、FR-02、FR-03 |
| `AC-FILE-001-03` | 空态：状态转移 E4、VR-29 至 VR-31、VR-40 至 VR-43、FR-04 |
| `AC-FILE-001-04` | 失败与重试：状态转移 E5、E7 与 E12、VR-32、VR-33、VR-35 至 VR-39、FR-04 |
| `AC-FILE-001-05` | 非法 kind：筛选四项固定枚举（VR-09、VR-10、FR-02）；界面不发出非法值，接口 400 由产品验收标准在接口层断言，界面不新增 400 态 |
| `AC-FILE-001-06` | 会话不存在：状态转移 E6 与 E13、VR-29、VR-31、VR-34、VR-40 至 VR-43、FR-04、FR-07、C-13 |

### 交给架构的输入

- 组件树与编号：右栏标签壳之下的 `COMP-F04-001` 至 `COMP-F04-010` 的层级与职责，供 `frontend.md` 定义组件目录与文件。
- 页面状态机：五种页面态与 E1 至 E13 的状态转移，供 `frontend.md` 定义请求层与焦点管理，供 `test.md` 写状态用例。
- 字段消费：`name`、`size`、`kind`、`createdAt` 用于展示，`id` 作列表键，`mime` 只用于图标分组，`source`、`previewUrl`、`downloadUrl` 本页不消费；分页参数不传或按默认页处理，由 `frontend.md` 定。
- 错误映射：404 进入不存在态并提供「返回会话列表」入口，导航目标与方式由 `frontend.md` 定；网络错误、5xx 与 10 秒超时进入错误态并可重试；400 在界面不可达，筛选值只来自四项固定枚举且不写入 URL。
- 请求策略：进入、筛选变更、重试、刷新各发一次请求，卸载时中止，无轮询与预取；「返回会话列表」只做导航，不重发列表请求。
- 令牌：`file.color` 组 11 个颜色令牌与 DTCG 定义，令牌变更记录为 `token-change.md` 草稿，供 `tech.md` 与 `frontend.md` 落令牌文件。
- 可访问性：语义与 ARIA 登记表、焦点管理规则与播报规则、键盘操作 2.1.1、2.1.2、2.4.3 的待验证标记，供 `frontend.md` 实现与 `test.md` 断言。
- 需架构确认：接口分页默认参数、10 秒超时与后端超时口径的关系、标签壳的键盘模型（沿用 `F01` 既有实现，本 spec 不新增按键）、会话列表路由与「返回会话列表」的导航方式。

## 三、回写长期 spec 方案

### 回写目标章节

- 新建 `specs/contract/design/F04-文件与交付物/FP-F04-001.md`，照 `docs/framework/templates/long-term/FP-design.md` 的章节写本次设计结论：设计目标、页面与流程、组件与状态（`COMP-F04-001` 至 `COMP-F04-010`、八态结论、E1 至 E13 的状态转移摘要与 404「返回会话列表」入口）、令牌与可访问性（`file.color` 11 个令牌、七项结论与键盘操作 2.1.1、2.1.2、2.4.3 的待验证标记）、设计约束与界面几何摘要、来源写 `CHG-FILE-145`。
- `specs/contract/design/F04-文件与交付物/INDEX.md`：功能点清单里 `FP-F04-001` 行的本角色材料由 N/A 改为指向 `FP-F04-001.md`；「本层范围」补一句「`FP-F04-001` 已有设计材料，其余 5 个仍为 N/A，批准人：用户」；首部版本由 `v1.0` 升到 `v1.1`，最近变更号写 `CHG-FILE-145`，更新时间写回写当天；变更历史追加一行。
- `specs/contract/design/INDEX.md`：分类清单 `F04` 行的本角色材料由「6 个功能点，全部 N/A」改为「1 个功能点有材料（`FP-F04-001`），5 个 N/A」；首部版本由 `v1.0` 升到 `v1.1`，最近变更号写 `CHG-FILE-145`，更新时间写回写当天；变更历史追加一行。
- `specs/contract/design/F01-会话与消息/INDEX.md`：`FP-F01-009` 概要里「右栏扩为概览、任务、交付物三标签」改为「四标签，依次为概览、任务、交付物与文件，文件页见 `FP-F04-001`」；首部版本由 `v1.0` 升到 `v1.1`，最近变更号写 `CHG-FILE-145`，更新时间写回写当天；变更历史追加一行；其余 12 个功能点内容不动。

### 待验证的设计决策

- 标签命中区 32×44 低于主操作 44×44 的目标尺寸要求，理由是右栏图标条固定 40 宽且焦点环需要 8 宽的外扩空间（VR-01、VR-48）。验证方式是实现后测量命中区并请用户确认；不批准时改为 40×44 并把焦点环改为内描边，同步回写 `F01` 壳。
- 10 秒前端超时由设计提出，`product.md` 没有规定超时值。验证方式是在慢网与悬挂请求下确认 10 秒进入错误态且「重试」可用；若后端已有更短的超时口径，以其为准并改本行。
- 768 至 1179 档的折叠形态沿用 `F01` 的待裁项，本页不新增档位。验证方式是壳裁决后按同一规则继承并补该档基线；若壳给出覆盖宽度，文件页按该宽度重排且不小于 280。
- 「文件」标签作为第 4 个标签与其前的「交付物」标签并存，依据是 `FP-F04-003` 与本页 `FP-F04-001` 是两个功能点。验证方式是实现后走查两标签首屏内容，出现重复内容时回产品裁决是否合并。
- 空态「刷新」按钮由设计新增，`product.md` 的六条验收标准没有这个入口。验证方式是验收走查确认它不影响 `AC-FILE-001-03` 的行数为 0 与不显示总数，并请用户确认入口必要性；不批准时删除按钮，空态只留标题与说明。
- 会话不存在块的「返回会话列表」按钮由设计新增，`product.md` 的 `AC-FILE-001-06` 只要求显示同文案且不渲染空态，没有定义离开路径。验证方式是验收走查确认按钮可点击并回到会话列表，导航目标与方式由 `frontend.md` 定；请用户确认入口必要性，不批准时删除按钮，说明文字保留会话列表指引。
- 时间显示采用相对格式（FR-03）而接口给的是绝对时间。验证方式是脚本用固定时钟与固定时区断言三段样例，跨年样例取 2025-12-11。

### 回写验收

- 四份文件核对：F04 分类 INDEX 首部三个字段为 `v1.1`、`CHG-FILE-145`、回写当天；`FP-F04-001` 行不再出现「N/A：无现有设计材料」；`FP-F04-001.md` 路径可达。
- 新建的功能点文件照 `FP-design.md` 模板章节齐全，组件编号、令牌名与取值、八态结论、状态转移 E1 至 E13、404 返回入口、键盘待验证标记与本次 spec 逐项一致；`file.color` 11 个令牌名在角色树、`design.md` 与 `token-change.md` 三处一致。
- F01 分类 INDEX 的 `FP-F01-009` 文字为四标签，文本检索「三标签」不再指向右栏标签集合；其余 12 个功能点文字未改动。
- 角色树入口 INDEX 的 F04 材料列与变更历史一致，未新增分类与功能点。
- 回写证据：四份回写后文件路径、文本检索命令输出、与本次 `design.md` 的逐项对照记录；检索命令与输出由阶段三执行时留档。

## 四、自证

本步按五步自证执行：识别命令、真跑、读完整输出、逐条核对断言、把命令与结果留档。自证范围是本文档可离线判定的两类内容：文档结构与令牌一致性、对比度计算值。键盘走查、截图与浏览器计算样式测量在阶段二产出，可访问性表与第三节的「待验证的设计决策」已把未产出证据标为待验证。

结构核对的断言共 12 条：首部五字段、输入校验哈希、章节与子节齐全、组件编号 `COMP-F04-001` 至 `COMP-F04-010`、视觉规则编号 `VR-01` 至 `VR-49` 各出现一次、文案编号 `C-01` 至 `C-13`、六条验收标准覆盖、`file.color` 11 个令牌名与取值和 `token-change.md` 一致、键盘操作行含 2.1.1、2.1.2、2.4.3 与待验证标记、404 返回入口的组件与事件与文案与规则齐全、自证落点与命令块存在、文件编码为 UTF-8 无 BOM 且 LF 换行。

### 结构与令牌核对

命令原文，在工作区根目录 `E:\dsh_home\workspaces\agent` 下用 Windows PowerShell 5.1 运行。日志采用覆盖写入，随后运行的对比度核对追加写入；两项按顺序执行可得到完整日志。

```powershell
$root = 'E:\dsh_home\workspaces\agent'
$design = Join-Path $root 'specs\changes\CHG-FILE-145\design.md'
$token = Join-Path $root 'specs\changes\CHG-FILE-145\token-change.md'
$product = Join-Path $root 'specs\changes\CHG-FILE-145\product.md'
$log = Join-Path $root '.tmp\CHG-FILE-145\design-selfcheck.log'
$t = Get-Content -LiteralPath $design -Raw -Encoding UTF8
$m = Get-Content -LiteralPath $token -Raw -Encoding UTF8
$checks = @()
function Add-Check([string]$name, [bool]$ok, [string]$evidence) {
    $script:checks += [pscustomobject]@{ Name = $name; Ok = $ok; Evidence = $evidence }
}
# 1 首部五字段
$head = ($t -split '(?m)^## ')[0]
$fields = @('变更号', '文件类型', 'owner 角色', '输入文件', '更新时间')
$missFields = @($fields | Where-Object { $head -notmatch ('\|\s*' + [regex]::Escape($_) + '\s*\|') })
Add-Check '1 首部五字段' ($missFields.Count -eq 0) ('缺失=' + $(if ($missFields.Count) { $missFields -join '、' } else { '无' }))
# 2 输入校验哈希
$sha = (Get-FileHash -LiteralPath $product -Algorithm SHA256).Hash.ToLowerInvariant()
$hasSha = $t.Contains($sha)
Add-Check '2 输入校验哈希' $hasSha ('product.md sha256=' + $sha + '；design.md 含同值=' + $hasSha)
# 3 章节与子节
$heads = @('## 一、总体方案', '## 二、设计点与页面、交互说明', '## 三、回写长期 spec 方案', '## 四、自证')
$subs = @('### 设计依据', '### 设计目标与原则', '### 页面与流程', '### 组件与状态', '### 空态、加载、错误与权限', '### 令牌与可访问性', '### 设计约束', '### 设计点承接表', '### 交给架构的输入', '### 回写目标章节', '### 待验证的设计决策', '### 回写验收', '### 结构与令牌核对', '### 对比度核对', '### 结论')
$missHeads = @($heads + $subs | Where-Object { -not $t.Contains($_) })
Add-Check '3 章节与子节' ($missHeads.Count -eq 0) ('应有=' + ($heads.Count + $subs.Count) + '；缺失=' + $(if ($missHeads.Count) { $missHeads -join '、' } else { '无' }))
# 4 组件编号
$comps = @([regex]::Matches($t, 'COMP-F04-(\d{3})') | ForEach-Object { $_.Groups[1].Value } | Sort-Object -Unique)
$wantComps = 1..10 | ForEach-Object { $_.ToString('000') }
Add-Check '4 组件编号' (($comps -join ',') -eq ($wantComps -join ',')) ('编号=' + ($comps -join ','))
# 5 视觉规则编号
$vr = @([regex]::Matches($t, '(?m)^\| (VR-\d{2}) \|') | ForEach-Object { $_.Groups[1].Value })
$vrUnique = @($vr | Sort-Object -Unique)
$vrDup = @($vr | Group-Object | Where-Object { $_.Count -gt 1 } | ForEach-Object { $_.Name })
$wantVr = 1..49 | ForEach-Object { 'VR-' + $_.ToString('00') }
Add-Check '5 视觉规则编号' (($vrUnique -join ',') -eq ($wantVr -join ',') -and $vrDup.Count -eq 0) ('行=' + $vr.Count + '；唯一=' + $vrUnique.Count + '；重复=' + $(if ($vrDup.Count) { $vrDup -join ',' } else { '无' }))
# 6 文案编号
$copy = @([regex]::Matches($t, '(?m)^\| (C-\d{2}) \|') | ForEach-Object { $_.Groups[1].Value })
$copyUnique = @($copy | Sort-Object -Unique)
$copyDup = @($copy | Group-Object | Where-Object { $_.Count -gt 1 } | ForEach-Object { $_.Name })
$wantCopy = 1..13 | ForEach-Object { 'C-' + $_.ToString('00') }
Add-Check '6 文案编号' (($copyUnique -join ',') -eq ($wantCopy -join ',') -and $copyDup.Count -eq 0) ('行=' + $copy.Count + '；编号=' + ($copyUnique -join ','))
# 7 验收标准覆盖
$acMiss = @(1..6 | ForEach-Object { 'AC-FILE-001-' + $_.ToString('00') } | Where-Object { -not $t.Contains($_) })
Add-Check '7 验收标准覆盖' ($acMiss.Count -eq 0) ('AC-FILE-001-01 至 06；缺失=' + $(if ($acMiss.Count) { $acMiss -join ',' } else { '无' }))
# 8 令牌名与取值
$dt = @{}
foreach ($x in [regex]::Matches($t, '"(?<n>[a-z][a-z0-9-]*)"\s*:\s*\{\s*"\$value"\s*:\s*"(?<v>#[0-9A-Fa-f]{6})"')) { $dt[$x.Groups['n'].Value.ToLower()] = $x.Groups['v'].Value.ToUpper() }
$ct = @{}
foreach ($x in [regex]::Matches($m, '\|\s*`--file-color-(?<n>[a-z0-9-]+)`\s*\|[^\r\n]*?\|\s*`(?<v>#[0-9A-Fa-f]{6})`\s*\|')) { $ct[$x.Groups['n'].Value.ToLower()] = $x.Groups['v'].Value.ToUpper() }
$nameDiff = @((@($dt.Keys) + @($ct.Keys)) | Sort-Object -Unique | Where-Object { -not $dt.ContainsKey($_) -or -not $ct.ContainsKey($_) })
$valueDiff = @($dt.Keys | Where-Object { $ct.ContainsKey($_) -and $dt[$_] -ne $ct[$_] })
Add-Check '8 令牌名与取值' (($dt.Count -eq 11) -and ($ct.Count -eq 11) -and ($nameDiff.Count -eq 0) -and ($valueDiff.Count -eq 0)) ('design=' + $dt.Count + '；token-change=' + $ct.Count + '；名差异=' + $(if ($nameDiff.Count) { $nameDiff -join ',' } else { '无' }) + '；值差异=' + $(if ($valueDiff.Count) { $valueDiff -join ',' } else { '无' }))
# 9 键盘 WCAG 与待验证
$lines = @($t -split '\r?\n')
$kbLines = @($lines | Where-Object { $_ -match '^\| 键盘操作 \|' })
$kbPathLines = @($lines | Where-Object { $_ -match '^\| 键盘路径 \|' })
$kbOk = ($kbLines.Count -eq 1) -and $kbLines[0].Contains('2.1.1') -and $kbLines[0].Contains('2.1.2') -and $kbLines[0].Contains('2.4.3') -and $kbLines[0].Contains('待验证')
$kbPathOk = ($kbPathLines.Count -eq 1) -and $kbPathLines[0].Contains('待验证')
Add-Check '9 键盘 WCAG 与待验证' ($kbOk -and $kbPathOk) ('键盘操作行=' + $kbLines.Count + '；含 2.1.1/2.1.2/2.4.3 与待验证=' + $kbOk + '；键盘路径行含待验证=' + $kbPathOk)
# 10 404 返回入口
$hasReturn = $t.Contains('返回会话列表')
$hasTestId = $t.Contains('file-return')
$hasC13 = [bool]($t -match '(?m)^\| C-13 \| 返回会话列表 \|')
$hasE13 = [bool]($t -match '(?m)^\| E13 ')
$hasFr07 = [bool]($t -match '(?m)^\| FR-07 \|')
Add-Check '10 404 返回入口' ($hasReturn -and $hasTestId -and $hasC13 -and $hasE13 -and $hasFr07) ('含返回会话列表=' + $hasReturn + '；含 file-return=' + $hasTestId + '；C-13=' + $hasC13 + '；E13=' + $hasE13 + '；FR-07=' + $hasFr07)
# 11 自证落点
$relLog = '.tmp/CHG-FILE-145/design-selfcheck.log'
$cmdBlocks = [regex]::Matches($t, '(?m)^```powershell').Count
Add-Check '11 自证落点' ($t.Contains($relLog) -and $cmdBlocks -ge 2) ('落点=' + $relLog + '；命令块=' + $cmdBlocks)
# 12 文件编码
$bytes = [System.IO.File]::ReadAllBytes($design)
$bom = ($bytes.Length -ge 3 -and $bytes[0] -eq 239 -and $bytes[1] -eq 187 -and $bytes[2] -eq 191)
$strict = New-Object System.Text.UTF8Encoding($false, $true)
$utf8 = $true
try { $null = $strict.GetString($bytes) } catch { $utf8 = $false }
$lf = -not $t.Contains([string][char]13)
Add-Check '12 文件编码' ((-not $bom) -and $utf8 -and $lf) ('BOM=' + $bom + '；UTF-8=' + $utf8 + '；LF=' + $lf)
# 输出与日志
$out = @('【结构核对】')
foreach ($c in $checks) { $out += ($c.Name + '：' + $c.Evidence + '；结论：' + $(if ($c.Ok) { '通过' } else { '不通过' })) }
$pass = @($checks | Where-Object { $_.Ok }).Count
$fail = @($checks | Where-Object { -not $_.Ok }).Count
$out += ('【结果】通过 ' + $pass + ' 项、不通过 ' + $fail + ' 项')
$out += ('【exit code】' + $(if ($fail -gt 0) { 1 } else { 0 }))
$out | Write-Output
$utf8NoBom = New-Object System.Text.UTF8Encoding($false)
[System.IO.File]::WriteAllText($log, (($out -join "`n") + "`n"), $utf8NoBom)
if ($fail -gt 0) { exit 1 } else { exit 0 }
```

实际输出摘要：`【结果】通过 12 项、不通过 0 项`，`【exit code】0`。逐项输出中，组件编号为 `001,002,003,004,005,006,007,008,009,010`；视觉规则 `VR-01` 至 `VR-49` 共 49 行、无重复；文案 `C-01` 至 `C-13` 共 13 行；令牌核对为 `design=11；token-change=11；名差异=无；值差异=无`；键盘操作行 `含 2.1.1/2.1.2/2.4.3 与待验证=True`，键盘路径行 `含待验证=True`。完整逐项输出见落点日志。

### 对比度核对

命令原文，在结构核对之后运行，追加写入同一日志。命令里的期望值逐条抄自本文 VR 规则表与可访问性表的对比度项，改动任一比值时同步改命令。

```powershell
$log = 'E:\dsh_home\workspaces\agent\.tmp\CHG-FILE-145\design-selfcheck.log'
function Get-Luminance([string]$hex) {
    $h = $hex.TrimStart('#')
    $rgb = @(0, 2, 4 | ForEach-Object { [Convert]::ToInt32($h.Substring($_, 2), 16) / 255 })
    $lin = @($rgb | ForEach-Object { if ($_ -le 0.03928) { $_ / 12.92 } else { [Math]::Pow((($_ + 0.055) / 1.055), 2.4) } })
    return 0.2126 * $lin[0] + 0.7152 * $lin[1] + 0.0722 * $lin[2]
}
function Get-Contrast([string]$fg, [string]$bg) {
    $a = Get-Luminance $fg
    $b = Get-Luminance $bg
    if ($a -lt $b) { $tmp = $a; $a = $b; $b = $tmp }
    return ($a + 0.05) / ($b + 0.05)
}
$pairs = @(
    [pscustomobject]@{ Fg = '#6B5F4E'; Bg = '#F7F3EA'; Want = 5.62; Ref = 'VR-03、VR-14、VR-31' },
    [pscustomobject]@{ Fg = '#2B241A'; Bg = '#FFFFFF'; Want = 15.33; Ref = 'VR-04、VR-11、VR-24' },
    [pscustomobject]@{ Fg = '#6B3F16'; Bg = '#F7F3EA'; Want = 8.08; Ref = 'VR-05、VR-12、VR-38、VR-43' },
    [pscustomobject]@{ Fg = '#2B241A'; Bg = '#EFE7D8'; Want = 12.48; Ref = 'VR-06' },
    [pscustomobject]@{ Fg = '#7A4A1E'; Bg = '#F7F3EA'; Want = 6.71; Ref = 'VR-07、VR-08' },
    [pscustomobject]@{ Fg = '#8F8069'; Bg = '#FFFFFF'; Want = 3.85; Ref = 'VR-10、VR-20、VR-22' },
    [pscustomobject]@{ Fg = '#6B5F4E'; Bg = '#FFFFFF'; Want = 6.23; Ref = 'VR-25' },
    [pscustomobject]@{ Fg = '#4A3F2E'; Bg = '#EFE7D8'; Want = 8.37; Ref = 'VR-26' },
    [pscustomobject]@{ Fg = '#8F8069'; Bg = '#F7F3EA'; Want = 3.47; Ref = 'VR-20、VR-40' },
    [pscustomobject]@{ Fg = '#8C2F1B'; Bg = '#F7F3EA'; Want = 7.47; Ref = 'VR-32、VR-33' },
    [pscustomobject]@{ Fg = '#FFFFFF'; Bg = '#7A4A1E'; Want = 7.43; Ref = 'VR-35' },
    [pscustomobject]@{ Fg = '#FFFFFF'; Bg = '#4A2A0E'; Want = 12.89; Ref = 'VR-36' },
    [pscustomobject]@{ Fg = '#6B5F4E'; Bg = '#EFE7D8'; Want = 5.07; Ref = 'VR-39' },
    [pscustomobject]@{ Fg = '#6B3F16'; Bg = '#FFFFFF'; Want = 8.94; Ref = '可访问性-焦点环白底' },
    [pscustomobject]@{ Fg = '#2B241A'; Bg = '#F7F3EA'; Want = 13.84; Ref = 'VR-19' }
)
$out = @('【对比度核对】')
$pass = 0
$fail = 0
foreach ($p in $pairs) {
    $raw = Get-Contrast $p.Fg $p.Bg
    $rounded = [Math]::Round($raw, 2, [System.MidpointRounding]::AwayFromZero)
    $ok = ([Math]::Abs($rounded - $p.Want) -lt 0.005)
    if ($ok) { $pass++ } else { $fail++ }
    $out += ('{0} 对 {1}：raw={2:F4}，取两位={3:F2}，文档={4:F2}，{5}（{6}）' -f $p.Fg, $p.Bg, $raw, $rounded, $p.Want, $(if ($ok) { '一致' } else { '不一致' }), $p.Ref)
}
$out += ('【结果】通过 ' + $pass + ' 组、不通过 ' + $fail + ' 组')
$out += ('【exit code】' + $(if ($fail -gt 0) { 1 } else { 0 }))
$out | Write-Output
$utf8NoBom = New-Object System.Text.UTF8Encoding($false)
[System.IO.File]::AppendAllText($log, (($out -join "`n") + "`n"), $utf8NoBom)
if ($fail -gt 0) { exit 1 } else { exit 0 }
```

实际输出摘要：15 组前景与背景比值全部与文档取值一致，`【结果】通过 15 组、不通过 0 组`，`【exit code】0`。覆盖的比值为正文 13.84 与 15.33、辅助 5.62 与 6.23、徽标 8.37、按钮 7.43、边框 3.47 与 3.85、焦点环 8.08 与 8.94、错误 7.47、禁用 5.07、按下底 12.48、悬停底 12.89、标记 6.71，均按 WCAG 相对亮度公式计算后四舍五入保留两位。

### 结论

| 自证项 | 命令 | 实际输出摘要 | 退出码 | 落点 |
|---|---|---|---|---|
| 结构与令牌核对 | 见「结构与令牌核对」的 powershell 命令块 | 通过 12 项、不通过 0 项 | 0 | `.tmp/CHG-FILE-145/design-selfcheck.log`（覆盖写入） |
| 对比度核对 | 见「对比度核对」的 powershell 命令块 | 通过 15 组、不通过 0 组 | 0 | 同上（追加写入） |

两项自证均通过，证据落点为 `.tmp/CHG-FILE-145/design-selfcheck.log`，日志含结构核对与对比度两段完整输出及各自退出码。未验证项为键盘走查记录、实现后的计算样式与截图，已在可访问性表标为待验证，阶段二补齐后回填。
