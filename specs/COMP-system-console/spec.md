# COMP-system-console · SettingsAndSystem / ToolsCapabilities

状态：**implemented；组件 A 项按本文件映射，PRD 覆盖按 P8/P9 矩阵独立记录**。
Owner：前端（实现）/ 产品（本契约）/ 验收（同候选浏览器与原生证据）。
实现：[`frontend/src/components/SystemConsole.tsx`](../../frontend/src/components/SystemConsole.tsx)，由应用设置与工具路由挂载。
对应域：[`P8-SET`](../product/P8-SET/spec.md)、[`P9-TOOL`](../product/P9-TOOL/spec.md)。验收入口：[`ten-domain-acceptance`](../test/ten-domain-acceptance.md)。

## 1. 语义

本组件提供“设置与系统”和“工具与能力”两个可导航控制台。前者负责模型、作用域权限、偏好、备份/恢复、运行状态、审计和安装信息；后者负责 capability catalog、MCP、Skills、CLI、联网工具、审批与执行。组件展示服务端真实状态，不用静态或本地 UI 状态伪造服务可用性。

## 1.1 目标

让操作者能在应用内检查和管理实际系统配置及已注册能力，并在空、加载、错误、权限拒绝、恢复等状态下看清当前实际状态。凡由服务端控制的能力，成功结果必须来自服务端读回或已执行结果。

## 1.2 非目标

- 不在前端实现/替代后端授权策略、工具执行、审计持久化、数据恢复或系统包安装。
- 不接受浏览器提交任意可执行文件路径或凭据；MCP 信任配置由 operator 本地配置管理。
- 不翻译、改写用户编写的消息、Skill 内容或工具返回内容。
- 不把界面隐藏操作视为授权控制；后端仍须验证每个请求。

## 1.3 影响范围 / 影响页面

- 页面：设置与系统（模型与权限、外观与快捷键、数据与能力、安全与备份、运维与安装）；工具与能力（目录、MCP、Skills/CLI、审批与运行）。
- 入口：应用顶层设置导航与工具导航；设置的“数据与能力”区可进入能力管理。
- 依赖组件/API：`frontend/src/components/SystemConsole.tsx`、全局 `styles.css`、`/api/settings/model`、`/api/permissions`、`/api/system/*`、`/api/capabilities*`、`/api/approvals`。
- 用户数据边界：偏好按浏览器持久化；权限按选定 session ID；能力操作按确切 capability ID；审计和系统信息只展示服务端返回值。

## 2. 需求

| ID | 级别 | 要求 |
|---|---|---|
| R1 | MUST | 每个独立数据区显示 loading、valid empty、error/forbidden 或成功数据；缺字段不能推断成功或已配置。 |
| R2 | MUST | 失败/畸形响应清除旧数据并禁用依赖旧数据的操作；重试读取服务端当前值，不重复创建或执行。 |
| R3 | MUST | 设置读写使用当前选定 session ID；能力更新/执行保持同一 capability ID；保存后读取真实服务结果。 |
| R4 | MUST | 工具调用展示真实结果或 approval ID；审批结果与能力执行、会话和持久 audit 可关联。 |
| R5 | MUST | 备份恢复前确认并显示待重启状态；下载/安装说明符合真实包、校验信息和平台。 |
| R6 | MUST | 偏好重载后回读；切换语言只翻译界面资源，不更改用户内容。 |
| R7 | MUST | 刷新目录清除旧数据/旧行操作；分页与搜索状态可理解且重复检索可发起真实请求。 |
| R8 | SHOULD | 可用键盘操作主要流程；窄视口导航和操作区不得重叠，组件 CSS 由全局 stylesheet 构建入口加载。 |

## 3. 验收

| ID | 验收标准 | 当前证据状态 |
|---|---|---|
| A1 | 两个页面都可从顶层导航到达，刷新后路由与页面状态可用。 | E2E `p8` / `p9`；P8/P9 域矩阵，见验收索引。 |
| A2 | 系统信息、模型、权限和目录面对有效/空/加载/500/403 时显示相符状态；失败时不残留可编辑旧值，重试恢复真实数据。 | Unit/integration fail-closed 用例；E2E `p8-boundaries`、`p8`、`p9`。 |
| A3 | 模型与权限使用真实保存作用域；模型应用可由重启读回，权限写入只作用于选定会话。 | Integration tests；E2E `p8`、`p8-ops`；同候选 native model lifecycle。 |
| A4 | 备份创建/导入/下载/恢复操作有确认和真实结果；本机重启后数据可读，失败可重试且不产生重复备份。 | Integration tests；E2E `p8-backup-input`、`p8`；原生恢复/迁移证据。 |
| A5 | 注册能力可按 ID 启停、查看详情并执行；审批的工具/会话/approval ID 和结果可由持久审计回读。 | Integration tests；E2E `p9`、`p9-boundaries`；P9 原生结果。 |
| A6 | 中文/英文主要产品交互可切换并重载保留；主题实时应用；焦点、发送/换行及停止快捷键实际生效且不改用户内容。 | E2E `p8`、`p8-entry`；P8 SET-003/005 矩阵。 |
| A7 | 目录、审批、审计、日志、版本和能力刷新中的加载/空/错误/403 均可辨，重试恢复且不保留脏状态。 | Unit/integration tests；E2E `p8-boundaries`、`p8-ops`、`p8-about`、`p9-boundaries`。 |
| A8 | 组件主题样式不会覆盖应用全局 CSS；安装说明和下载包与当前平台/版本一致。 | Build/typecheck + P6/global CSS regression; E2E `p8-about`; native package evidence。Windows 原生安装/升级/回退属于 P8 `AC-SYS-006-01`，当前 partial。 |

组件实现完成不自动代表所有 PRD AC covered。P8 当前资格矩阵为 23/24 full、`AC-SYS-006-01` partial；P9 矩阵见 P9 测试计划和验收索引。
