# 你的 Agent（司墨）

> **现状**：本地 Web 应用（Go 单体 + 内嵌 React 前端 + WebSocket + SQLite），**一位司墨 + 一套记忆 + 一段连续对话**。
> 默认只监听本机 `127.0.0.1:8787`。原生便携包把数据保存在应用旁的 `data/`，可通过 `SIMO_HOME` 指定其他目录。本机操作员入口会核验请求身份。
> 版本：**V1 与 V1.1 已交付，其后各版已上线；UI-1 已验收**；**默认真实模型**（离线体验用 `-model mock`）。
> Windows 程序名为 `simo.exe`，macOS 和 Linux 程序名为 `simo`。首次使用可直接运行含前端的原生便携包。
> **目录已拆分**：前端全部在 `frontend/`，可整体交给外部优化；后端全部在 `backend/`。
> **历史数据自动迁移**：旧路径/旧数据库首次启动自动迁移到 `SIMO_HOME`/`simo.db`，**不删旧数据**。

## 项目记录与续接

> 换机器、换会话或隔一段时间回来，先读 **[`docs/CONTINUITY.md`](docs/CONTINUITY.md)**：项目定位、先读顺序、当前真实状态、下一项工作流程与文档当天落盘规则都在这里；不要依赖聊天记录续接。

| 入口 | 内容 |
|---|---|
| [`docs/CONTINUITY.md`](docs/CONTINUITY.md) | **项目完整记录与续接入口**（当前状态、未完成项、工作流程） |
| [`docs/product/TREE.md`](docs/product/TREE.md) | 10 个一级功能分类、41 个二级功能分类和 73 个功能点的入口、实现与验收依据 |
| [`specs/README.md`](specs/README.md) | 规格总索引：产品域 / 变更包 / 域测试计划 / COMP / 模板 |
| [`docs/framework/README.md`](docs/framework/README.md) | 指针：框架正文已迁至独立仓 [moxian-framework](https://github.com/YJM1024/moxian-framework)（v2.0.0），含获取方式与脚本查找规则 |

## 首次使用便携包
<a id="portable-quick-start"></a>

从本次交付清单中选择与系统及架构一致的应用 ZIP，核对随包 SHA-256 后完整解压到新目录。在该目录打开终端，先用离线模型启动。

| 系统 | 应用包文件名后缀 | 启动命令 |
|---|---|---|
| Windows x64 | `-windows-amd64.zip` | PowerShell 中运行 `.\start.cmd -model mock` |
| macOS，Apple 芯片 | `-darwin-arm64.zip` | `./start.sh -model mock` |
| Ubuntu Linux，x86-64 | `-linux-amd64.zip` | `./start.sh -model mock` |

打开 [本机司墨](http://127.0.0.1:8787)，在会话里发一条消息。离线模式在本机生成模拟回复。要使用真实模型，请配置 `DEEPSEEK_API_KEY` 或本地模型配置，将上表命令中的 `mock` 换成 `real` 后重启。前台运行时按 `Ctrl+C` 停止，继续使用同一数据目录即可读回会话。[首次使用与数据目录](docs/user-guide.md#first-portable-start) · [模型配置](docs/admin-guide.md#41-默认真实模型)

Windows 托管安装、备份、升级和回退使用同版本的维护工具包。macOS 与 Linux 原生升级先停服、备份整个数据目录，把新包解压至另一目录并指向原 `SIMO_HOME`。回退时使用此前程序和匹配的升级前备份。[Windows 安装与维护](deploy/INSTALL.md) · [备份、恢复与迁移](docs/admin-guide.md#10-备份恢复与迁移)

## 文档

| 文档 | 内容 |
|---|---|
| [`docs/user-guide.md`](docs/user-guide.md) | 使用手册：三栏、连续对话、任务/工作流、会话工作台、生成文件、联网、定时任务、权限审批、记忆/团队/视图、UI-1/UI-2 |
| [`docs/admin-guide.md`](docs/admin-guide.md) | 管理员指南：配置、Key、低 token、Chrome/Python、`SIMO_HOME`、stats/agents/owner、CI/容器/Docker、定时任务、备份迁移、故障排查 |
| [`docs/release-notes-v1.md`](docs/release-notes-v1.md) | 当前能力、UI-1/UI-2、测试证据、默认模型、已知限制、P1 |
| [`docs/m21-memory-contract.md`](docs/m21-memory-contract.md) / [`docs/m22-recall-contract.md`](docs/m22-recall-contract.md) | 记忆 v0.3 / 召回层契约 |
| [`docs/team-contract.md`](docs/team-contract.md) | 团队 V0/V1/V2 实现契约 |
| [`docs/m24-view-contract.md`](docs/m24-view-contract.md) | 视图 Schema 契约 |
| [`docs/m23-ui2-contract.md`](docs/m23-ui2-contract.md) | UI-2 深度件实现契约（轨迹/卡片/计划/模型/压缩/通知） |
| [`deploy/INSTALL.md`](deploy/INSTALL.md) | 便携包安装/升级/备份恢复 |
| [`deploy/CI.md`](deploy/CI.md) / [`deploy/CONTAINER.md`](deploy/CONTAINER.md) / [`deploy/DOCKER-INSTALL.md`](deploy/DOCKER-INSTALL.md) | CI / 容器 / Docker 安装 |
| [`docs/m41-card-contract.md`](docs/m41-card-contract.md) | 交互卡片契约（发送/双路由/状态机/幂等/版本/WS/重启） |
| [`docs/visual-language.md`](docs/visual-language.md) | 视觉语言规范 |
| [`docs/tech-stack.md`](docs/tech-stack.md) | 技术栈与运行拓扑（开发参考） |

## 能做什么

- **连续对话**：随时发消息、即时回应；**发消息不打断后台工作**，只有显式"停掉/别做/改成…"才调整；
- **任务与工作流**：一次需求拆成多个任务，按依赖自动推进；**每个任务完成都单独汇报**；支持暂停/恢复/取消；
- **页面与会话**：顶部切换对话、工作台、调度、团队与智能体、设置与系统、工具与能力。会话左栏选工作会话，中间收发消息，右栏查看概览、任务与文件。
- **会话工作台**：文件选项卡（产物/附件聚合、预览/下载）、32px 消息时间轴点击跳转、右栏只读会话概览（最多 6 条/另有 N 项）；
- **文件生成**：PDF / Word / Excel / PPT / 图片（需本机 Chrome/Edge 与 Python 文档库）；
- **Python 执行**：`run_python` 支持代码/workspace 脚本、参数、超时；需审批，环境不继承 Key；
- **联网**：搜索/抓取（审批 + 内网/本机地址拦截 + 来源链接）；
- **权限与工具**：只读/工作区可写/完全访问；read/glob/grep/write/edit/pwsh/run_python；允许一次/本会话允许/拒绝；单次提权；
- **任务/定时任务**：顶部「任务/定时任务」视图；一次/间隔/每天/每周/cron，启停/立即运行；
- **记忆**：顶部「记忆」可按关键词及作用域查条目、看详情，或查看实体关系、争议双方与来源。
- **召回**：「记忆 → 召回」可按问题查看召回结果、评分及引用。管理员可配置 R1/R2 及本地向量检索。
- **记忆维护**：「向量与巩固」可查当前开关、执行巩固和看回执。「迁移与索引」可查迁移状态并重建索引。
- **团队**：从工作会话进入「团队与智能体」，选角色或模板组队、进入成员会话、发送内部消息、配置触发器并向成员并行派发任务。
- **视图**：对话生成自定义页面、13 类块、版本回滚；受控编辑器；表单校验/排序分页/失败保留/搜索删除确认；多步向导/多列排序/行内编辑/批量/图表/看板 WIP 泳道/`$row` 联动；
- **交互卡片**：消息内联卡片（复用 13 块/动作目录，fallbackText 兜底）、route=agent/action 两种交互、幂等提交、版本+WS `card.updated`、R4 不可绕过、重启持久；
- **CI / 容器**：`deploy/ci.ps1` + GitHub Actions；`deploy/CONTAINER.md`/`docker-build.ps1`；Docker 安装见 `deploy/DOCKER-INSTALL.md`；
- **便携包**：package/install/upgrade/backup/restore 脚本；详见 [`deploy/INSTALL.md`](deploy/INSTALL.md)（部分步骤未完整实测）；
- **归档**：只读可恢复，不删数据；
- **富文本 + 上传**：Markdown 消息、文件上传（≤20MiB/条 ≤5 个）；
- **UI-1**：命令面板（`Ctrl/⌘+K`）、斜杠命令、@ 引用、消息复制/引用/重试、会话搜索/置顶、交付物卡片、用量统计（树状表格 + sparkline）、设置中心、首启引导；
- **UI-2（后端未就绪项会降级说明）**：对话/轨迹切换、工具调用卡片、计划与待办、模型/推理偏好、压缩可视化、通知中心；
- **外观**：「设置与系统 → 外观与快捷键」可选浅色、深色、跟随系统，刷新后保留本地选择。

## 技术形态

```
浏览器 ──HTTP/WebSocket──▶ simo（Go 单体，单实例）
                             ├── REST /api/*
                             ├── WebSocket /api/ws（流式）
                             ├── SQLite（SIMO_HOME/simo.db）
                             ├── artifacts/ 产物与生成文件
                             ├── workspace/ 工具工作区 + uploads/
                             └── tmp/ 生成过程临时文件
```

- 单二进制：前端资源由 `//go:embed` 内嵌，运行时不需要 Node；
- 单实例：同一 `SIMO_HOME` 只允许一个进程（文件锁）；
- 单写者：所有写经单一入口串行化，事件先落库再推送；
- 真实模型：DeepSeek `deepseek-flash`（其他 provider 未接入）。

## 外部依赖（按需）

| 能力 | 依赖 |
|---|---|
| 日常对话/任务/定时任务 | 无额外依赖（真实模型需 API Key） |
| 生成 PDF | 本机 Chrome 或 Edge（headless） |
| 生成 Word/Excel/PPT/图片 | 可用的 Python 3 + python-docx/openpyxl/python-pptx/Pillow（helper 已内嵌；Python 需可用） |
| Python 执行（`run_python`） | 可用的 Python 3；可用 `SIMO_PYTHON` 或配置 `tools.python` 指定；需审批 |

未安装时相关工具会返回明确错误，不影响其他功能。

## 关键环境变量

- `SIMO_RECALL_R2`：默认开；`0/false/off/v1/r1` 回退 R1；
- `SIMO_RECALL_VECTOR`：默认关；`1/true/on/yes` 启用本地字符 n-gram TF-IDF 向量（与关键词/图谱融合；无需外部服务）；
- `SIMO_MEMORY_CONSOLIDATE`：默认开；`0/false/off/no` 关闭自动巩固；
- `SIMO_MEMORY_CONSOLIDATE_THRESHOLD`：默认 8；`SIMO_MEMORY_CONSOLIDATE_INTERVAL_SEC`：默认 300；
- `SIMO_MEMORY_V3`：默认开；`0/false/off/v2` 回退旧记忆读路径；
- 并发/执行者：`SIMO_MAX_CONCURRENCY`、`SIMO_WORKFLOW_CONCURRENCY`（默认 3）、`SIMO_TASK_EXECUTOR`（`task-npc`/`simo`）；
- 完整配置见 [`docs/admin-guide.md`](docs/admin-guide.md) §3.2。

## 从源码构建

前置（仅开发/构建需要）：

- Go 1.27（仓库自带 `toolchain/`，可用 `.\toolchain\go.ps1`）；
- Node 20+ 与 pnpm（前端构建/评测）。

```powershell
# 前端：全部在 frontend/；构建产物输出到 frontend/dist/
cd frontend
pnpm install
node build.mjs

# 把前端产物复制到后端 embed 目录（Go embed 只读这里）
Copy-Item .\dist\* ..\backend\internal\webui\dist\ -Recurse -Force

# 后端：全部在 backend/（Go module 仍叫 simo）
cd ..\backend
..\toolchain\go.ps1 build -o simo.exe ./cmd/simo
..\toolchain\go.ps1 test ./...
```

> 前端代码统一在 [`frontend/`](frontend/README.md)，可整体交给外部（如 ChatGPT）优化；后端代码与接口在 [`backend/`](backend/README.md)。构建顺序是 `frontend` → 复制 `frontend/dist/` 到 `backend/internal/webui/dist/` → 编译 `backend`。

> 发布包应包含构建好的 `simo.exe`；从源码构建时用上面的命令生成。旧版二进制可被 `start.ps1` 兼容启动。
> 历史 M41 便携包：`deploy/dist/simo-M41-win-x64.zip`（≈11.61 MB，SHA256 `6b62bf3c2a52baf97fd51017dc0e07e212ca5b5d2219ce26b66af45c421b9753`；包内 exe `4905F6C7C932021EF5EC548C0D14093795617E3BEF6ADE4373412EB8C2D89421`）；安装/升级/备份恢复见 [`deploy/INSTALL.md`](deploy/INSTALL.md)。

## 验证与门禁

- **evals**：当前共 **144 条 case**；最终通过数/分层结果**见 [`evals/RELEASE.md`](evals/RELEASE.md) 终值**（本文不预写未定数字）；
- **后端**：`go vet`、`go test ./...`（环境支持时加 `-race`）；
- **前端**：`tsc --noEmit`、模块度/硬编码颜色扫描、UI-1/UI-2 纯逻辑自测、门禁脚本 + 构建；
- **运行**：独立端口 + 独立 `SIMO_HOME`，mock 模式确定性；真实模型 smoke 单独可选。

## 目录

```
agent/
├── frontend/   React 19 + TypeScript + Tailwind v4 前端源码（产物 frontend/dist/，可外部优化）
├── backend/    Go 单体后端（cmd / internal / 内嵌前端 dist）
├── docs/       用户手册 / 管理员指南 / 发布说明 / 技术栈 / 契约
├── design/     设计文档（10 设计对话记录、12 记忆、13 交互、14 总体、15 路线图…）
├── evals/      评测（mock 套件 + real-smoke + release-smoke）
├── deploy/     容器交付物（Dockerfile / compose；**本机无 Docker，未实测**）
├── toolchain/  自包含 Go 工具链
├── archive/    归档：research / labs / prototype-v3 / 旧设计稿（见 archive/README.md）
└── harness/    DSH 机制地图（参考）
```

## 安全与边界

- **本机单用户**：默认监听 `127.0.0.1:8787`。操作员管理入口会核实来源或配置的操作员凭据。部署方式与访问范围见[管理员指南](docs/admin-guide.md)。
- 不要把 API Key 写进代码/文档/聊天；配置方式见管理员指南；
- 工具执行有沙盒模式与审批（默认工作区可写 + 自动审批：只读自动、写/执行/联网询问）；
- Docker 是可选部署环境。仓库提供 Dockerfile、Compose 文件和静态自检。当前发布记录未核实同版容器服务启动及挂卷重开后的数据保留。[容器状态与操作说明](deploy/CONTAINER.md)
- 团队成员、记忆及文件的访问按会话和作用域限制。视图编辑器使用结构化字段和受控动作。
- PDF、Office 文件生成所需依赖见上方「外部依赖」。Windows 便携包的安装、升级和数据回退见[安装指南](deploy/INSTALL.md)。[功能树](docs/product/TREE.md)与[版本验收索引](specs/test/ten-domain-acceptance.md)列出对应版本的范围。
- 历史 M41 构建包含视图交互、CI、顶部导航和右栏调整。该次 Windows 便携包 `deploy/dist/simo-M41-win-x64.zip`（≈11.61 MB，SHA256 `6b62bf3c2a52baf97fd51017dc0e07e212ca5b5d2219ce26b66af45c421b9753`；包内 exe `4905F6C7C932021EF5EC548C0D14093795617E3BEF6ADE4373412EB8C2D89421`）；最终构建 `backend/simo.exe` 2026-11-09 00:20:56（22,002,688 B），前端 `app.js` 675,939 B；
- 事故留档见 [`evals/incident/incident-2026-11-08.md`](evals/incident/incident-2026-11-08.md)（已止损/归档，仓库与应用数据未受影响）。
