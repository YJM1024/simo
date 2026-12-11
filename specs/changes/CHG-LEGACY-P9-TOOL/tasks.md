# TASKS · CHG-LEGACY-P9-TOOL

下方 T1–T6 是 docs-only 历史归档任务，未实现工具/MCP/Skills；后续产品实现任务列在 2026-12-04 增补中。

## 2026-12-04 当前 P9 交付任务

以下增补记录后续实现任务；上文 T1–T6 保留为 2026-11-20 历史归档工作单。

| 卡 | 任务 | 范围 | 验收与证据 | 状态 |
|---|---|---|---|---|
| P9-D1 | 前端工具控制台 | `SystemConsole.tsx` 的 `ToolsCapabilities`，权限页 `SettingsAndSystem`；契约 [`COMP-system-console`](../../COMP-system-console/spec.md) | P9 14 条产品 AC；独立 Chrome `p9.mjs` 14/14 full | done |
| P9-D2 | 服务端能力目录与执行 | `chat/capabilities*.go`、`tools.go`、`approval.go`、`permissions.go` | catalog、MCP/Skill/CLI、服务端 fail-closed、approval/receipt/audit 读回 | done |
| P9-D3 | 异常/权限恢复矩阵 | `frontend/e2e/five/p9.mjs` AC-TOOL-001-02 | 空/在途、目录 500/403、真实 echo `never` 403、ask 重试一次、唯一持久回执与新增审计 | done；`1a8c67c2`；QA Chrome 8 张图 |
| P9-D4 | 文档与验收归档 | P9 产品 spec / test plan / 当前 CHANGE 契约与 QA 记录 | 7 PRD、14 AC 映射；六类产品工件与 TEST/执行证据分开列明 | 文档回填中；最终 Windows 结果待 QA |

最终冻结验收由 QA 维护；实现者不自签。

## T1 工具面/执行器盘点

- Owner：backend
- Scope：只读 `chat/tools.go`、`approval.go`、`actions.go`
- AC：列出 16 个工具、审批/沙箱/风险规则、执行限制；明确工具无公开 HTTP 执行入口。
- Evidence：`backend.md` 第 2–4 节；`TestM20ActionRegistryAndExecute`、`TestM20NativeActionTools`、`TestM20ToolNamesValidForProvider`。
- 状态：done

## T2 权限/审批/沙箱核验

- Owner：backend
- Scope：`platform/permission` 及 M5/M9 精确测试
- AC：记录默认值、ask/auto/never、提权、read-only、会话授权；不把 blocklist 当白名单。
- Evidence：`TestM9PermissionsDefaultAndFullConfirmation`、`TestM9PwshApprovalAndExitCode`、`TestM9EscalationWritesOutsideAndNeverRejects`、`TestM9AllowSessionGrant`、`TestM9ApprovalResultReportMessage`、`TestM9PwshEnvTimeoutAndSpill`、`TestM5MockWriteDeletePermissionFlow`、`TestM5WriteAskApprovalExecutes`、`TestDefaultPolicy`、`TestCanUseToolOnlyWhenNotAutoApproved`、`TestHookDenyAndAskRule`。
- 状态：done

## T3 生成/Web 工具核验

- Owner：backend
- Scope：`m12_test.go`、`m17_test.go`
- AC：记录 PDF/DOCX/XLSX/图片、web mock、SSRF、python 路径/超时/环境。
- Evidence：`TestM12PDFGenerationApprovalAndPreview`、`TestM12DocxAndXlsxHelpers`、`TestM12WebSearchAndFetchMock`、`TestM12WebFetchSSRFDenied`；`TestM17RunPythonEchoAndFile`、`TestM17RunPythonPathAndOutside`、`TestM17RunPythonTimeoutSpillEnv`、`TestM17RunPythonMissing`。
- 状态：done

## T4 MCP/Skills/能力目录/CLI 白名单缺口登记

- Owner：backend
- Scope：`spec.md`、`evidence.md`
- AC：明确 backend 无实现/无测试；不得写成 covered。
- Evidence：`spec.md` R3/R4/R5/R7。
- 状态：done

## T5 全量测试与证据

- Owner：backend
- Scope：`backend/` 全量 `go test ./... -count=1 -json`，环境变量指向 `../.tmp`
- AC：包数/测试数/失败/耗时完整；失败不得 PASS。
- Evidence：`docs/testing/BACKEND-EVIDENCE-20261120.md`。
- 状态：done（26 包 / 223 / 0 fail / 283.33s）

## T6 验收交接

- Owner：backend → 验收 Agent
- Scope：本包文档与证据
- AC：独立复核测试名/状态/缺口；实现者不自签。
- Evidence：交接消息 + 文件清单。
- 状态：pending

## 任务表

| 卡 | 任务 | owner | scope | 依赖 | AC | 证据 | 状态 | 评审人 | 禁止项 |
|---|---|---|---|---|---|---|---|---|---|
| T1 | 工具面/执行器盘点 | backend | 只读 `chat/tools.go`、`approval.go`、`actions.go` | 无 | 列出 16 个工具、审批/沙箱/风险规则、执行限制；明确工具无公开 HTTP 执行入口。 | `backend.md` 第 2–4 节；`TestM20ActionRegistryAndExecute`、`TestM20NativeActionTools`、`TestM20ToolNamesValidForProvider`。 | done | 验收 Agent | 不改实现、不删文件、不编造证据 |
| T2 | 权限/审批/沙箱核验 | backend | `platform/permission` 及 M5/M9 精确测试 | 无 | 记录默认值、ask/auto/never、提权、read-only、会话授权；不把 blocklist 当白名单。 | `TestM9PermissionsDefaultAndFullConfirmation`、`TestM9PwshApprovalAndExitCode`、`TestM9EscalationWritesOutsideAndNeverRejects`、`TestM9AllowSessionGrant`、`TestM9ApprovalResultReportMessage`、`TestM9PwshEnvTimeoutAndSpill`、`TestM5MockWriteDeletePermissionFlow`、`TestM5WriteAskApprovalExecutes`、`TestDefaultPolicy`、`TestCanUseToolOnlyWhenNotAutoApproved`、`TestHookDenyAndAskRule`。 | done | 验收 Agent | 不改实现、不删文件、不编造证据 |
| T3 | 生成/Web 工具核验 | backend | `m12_test.go`、`m17_test.go` | 无 | 记录 PDF/DOCX/XLSX/图片、web mock、SSRF、python 路径/超时/环境。 | `TestM12PDFGenerationApprovalAndPreview`、`TestM12DocxAndXlsxHelpers`、`TestM12WebSearchAndFetchMock`、`TestM12WebFetchSSRFDenied`；`TestM17RunPythonEchoAndFile`、`TestM17RunPythonPathAndOutside`、`TestM17RunPythonTimeoutSpillEnv`、`TestM17RunPythonMissing`。 | done | 验收 Agent | 不改实现、不删文件、不编造证据 |
| T4 | MCP/Skills/能力目录/CLI 白名单缺口登记 | backend | `spec.md`、`evidence.md` | 无 | 明确 backend 无实现/无测试；不得写成 covered。 | `spec.md` R3/R4/R5/R7。 | done | 验收 Agent | 不改实现、不删文件、不编造证据 |
| T5 | 全量测试与证据 | backend | `backend/` 全量 `go test ./... -count=1 -json`，环境变量指向 `../.tmp` | 无 | 包数/测试数/失败/耗时完整；失败不得 PASS。 | `docs/testing/BACKEND-EVIDENCE-20261120.md`。 | done（26 包 / 223 / 0 fail / 283.33s） | 验收 Agent | 不改实现、不删文件、不编造证据 |
| T6 | 验收交接 | backend → 验收 Agent | 本包文档与证据 | 无 | 独立复核测试名/状态/缺口；实现者不自签。 | 交接消息 + 文件清单。 | pending | 验收 Agent | 不改实现、不删文件、不编造证据 |

> 本表由既有 T1–T6 任务卡转录，字段与卡片正文一致；原卡片保留在上文，供逐条核对。
