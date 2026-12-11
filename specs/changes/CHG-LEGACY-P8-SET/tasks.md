# TASKS · CHG-LEGACY-P8-SET

本包为 docs-only 历史归档，不包含新的设置/系统功能实现。

## T1 配置/目录盘点

- Owner：backend
- Scope：只读 `platform/config/**`
- AC：记录优先级、默认值、环境变量、`SIMO_HOME` 目录和旧数据迁移；明确无设置 API/UI。
- Evidence：`backend.md` 第 3–4 节；config（共 9 个）：`TestParseFromSimoHome`、`TestRealIsDefaultAndMissingKeyFailsClearly`、`TestExplicitMockStillWorks`、`TestConfigFileEnvFlagPrecedence`、`TestInvalidModelRejected`、`TestLLMEnvForcesMockAndDebug`、`TestRealModeRequiresAPIKey`、`TestInvalidAddrRejectedWithClearMessage`、`TestSimoHomeMustBeWritableDirectory`；migrate（共 3 个）：`TestMigrateLegacyDBKeepsOldAndCopiesWAL`、`TestMigrateLegacyDBDoesNotOverwriteNewDB`、`TestMigrateLegacyHomeCopiesWithoutDeleting`。
- 状态：done

## T2 权限/审批/沙箱核验

- Owner：backend
- Scope：`chat/permissions.go`、`platform/permission/**`、`m5/m9` 测试
- AC：记录默认值、full access 确认、fail-closed 六步、内存态限制；不把 action 当用户设置页。
- Evidence：`TestM9PermissionsDefaultAndFullConfirmation`、`TestM9PwshApprovalAndExitCode`、`TestM9EscalationWritesOutsideAndNeverRejects`、`TestM9AllowSessionGrant`、`TestM9ApprovalResultReportMessage`、`TestM9PwshEnvTimeoutAndSpill`、`TestM5MockWriteDeletePermissionFlow`、`TestM5WriteAskApprovalExecutes`、`TestDefaultPolicy`、`TestCanUseToolOnlyWhenNotAutoApproved`、`TestHookDenyAndAskRule`。
- 状态：done

## T3 健康/错误/数据安全核验

- Owner：backend
- Scope：`httpserver`、`sqlite`、`config/migrate`
- AC：健康 200/503、错误 envelope、SQLite 锁/版本、旧数据 copy-forward 均有测试或缺口。
- Evidence：httpserver（共 3 个）：`TestHealthReadinessPayload`、`TestHealthNotReadyReturns503`、`TestUnifiedErrorEnvelopeHasCode`；sqlite（共 3 个）：`TestStaleLockReclaimed`、`TestFutureSchemaVersionRejected`、`TestSingleWriterLockAndRestart`；migrate（共 3 个）：`TestMigrateLegacyDBKeepsOldAndCopiesWAL`、`TestMigrateLegacyDBDoesNotOverwriteNewDB`、`TestMigrateLegacyHomeCopiesWithoutDeleting`；`TestM7HealthReadiness`、`TestM7LargeRequestBodyRejectedWithCode`、`TestM7UniformErrorEnvelope`。
- 状态：done

## T4 SET-003/005/006 与备份/安装缺口登记

- Owner：backend
- Scope：`spec.md`、`evidence.md`
- AC：明确无实现、无测试；不得写成 covered。
- Evidence：`spec.md` R3/R5/R6/R10/R12。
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
- AC：独立复核状态与测试名；实现者不自签。
- Evidence：交接消息 + 文件清单。
- 状态：pending

## 任务表

| 卡 | 任务 | owner | scope | 依赖 | AC | 证据 | 状态 | 评审人 | 禁止项 |
|---|---|---|---|---|---|---|---|---|---|
| T1 | 配置/目录盘点 | backend | 只读 `platform/config/**` | 无 | 记录优先级、默认值、环境变量、`SIMO_HOME` 目录和旧数据迁移；明确无设置 API/UI。 | `backend.md` 第 3–4 节；config（共 9 个）：`TestParseFromSimoHome`、`TestRealIsDefaultAndMissingKeyFailsClearly`、`TestExplicitMockStillWorks`、`TestConfigFileEnvFlagPrecedence`、`TestInvalidModelRejected`、`TestLLMEnvForcesMockAndDebug`、`TestRealModeRequiresAPIKey`、`TestInvalidAddrRejectedWithClearMessage`、`TestSimoHomeMustBeWritableDirectory`；migrate（共 3 个）：`TestMigrateLegacyDBKeepsOldAndCopiesWAL`、`TestMigrateLegacyDBDoesNotOverwriteNewDB`、`TestMigrateLegacyHomeCopiesWithoutDeleting`。 | done | 验收 Agent | 不改实现、不删文件、不编造证据 |
| T2 | 权限/审批/沙箱核验 | backend | `chat/permissions.go`、`platform/permission/**`、`m5/m9` 测试 | 无 | 记录默认值、full access 确认、fail-closed 六步、内存态限制；不把 action 当用户设置页。 | `TestM9PermissionsDefaultAndFullConfirmation`、`TestM9PwshApprovalAndExitCode`、`TestM9EscalationWritesOutsideAndNeverRejects`、`TestM9AllowSessionGrant`、`TestM9ApprovalResultReportMessage`、`TestM9PwshEnvTimeoutAndSpill`、`TestM5MockWriteDeletePermissionFlow`、`TestM5WriteAskApprovalExecutes`、`TestDefaultPolicy`、`TestCanUseToolOnlyWhenNotAutoApproved`、`TestHookDenyAndAskRule`。 | done | 验收 Agent | 不改实现、不删文件、不编造证据 |
| T3 | 健康/错误/数据安全核验 | backend | `httpserver`、`sqlite`、`config/migrate` | 无 | 健康 200/503、错误 envelope、SQLite 锁/版本、旧数据 copy-forward 均有测试或缺口。 | httpserver（共 3 个）：`TestHealthReadinessPayload`、`TestHealthNotReadyReturns503`、`TestUnifiedErrorEnvelopeHasCode`；sqlite（共 3 个）：`TestStaleLockReclaimed`、`TestFutureSchemaVersionRejected`、`TestSingleWriterLockAndRestart`；migrate（共 3 个）：`TestMigrateLegacyDBKeepsOldAndCopiesWAL`、`TestMigrateLegacyDBDoesNotOverwriteNewDB`、`TestMigrateLegacyHomeCopiesWithoutDeleting`；`TestM7HealthReadiness`、`TestM7LargeRequestBodyRejectedWithCode`、`TestM7UniformErrorEnvelope`。 | done | 验收 Agent | 不改实现、不删文件、不编造证据 |
| T4 | SET-003/005/006 与备份/安装缺口登记 | backend | `spec.md`、`evidence.md` | 无 | 明确无实现、无测试；不得写成 covered。 | `spec.md` R3/R5/R6/R10/R12。 | done | 验收 Agent | 不改实现、不删文件、不编造证据 |
| T5 | 全量测试与证据 | backend | `backend/` 全量 `go test ./... -count=1 -json`，环境变量指向 `../.tmp` | 无 | 包数/测试数/失败/耗时完整；失败不得 PASS。 | `docs/testing/BACKEND-EVIDENCE-20261120.md`。 | done（26 包 / 223 / 0 fail / 283.33s） | 验收 Agent | 不改实现、不删文件、不编造证据 |
| T6 | 验收交接 | backend → 验收 Agent | 本包文档与证据 | 无 | 独立复核状态与测试名；实现者不自签。 | 交接消息 + 文件清单。 | pending | 验收 Agent | 不改实现、不删文件、不编造证据 |

> 本表由既有 T1–T6 任务卡转录，字段与卡片正文一致；原卡片保留在上文，供逐条核对。

## 当前实现追踪（2026-12-04 增补；不改写历史任务范围）

> T1–T6 记录的是 2026-11-20 后端审计包当时的范围与结论。“无设置 UI / 无备份演练”等字样是历史基线，不代表当前状态。当前实现与验收状态以 [P8 产品规格](../../product/P8-SET/spec.md)、[P8 测试计划](../../test/P8-SET/test-plan.md) 和 [十域验收索引](../../test/ten-domain-acceptance.md) 为准。

| 卡 | 当前任务 | Owner | 交付 / 实现提交 | 验收映射 | 状态 |
|---|---|---|---|---|---|
| T7 | 设置与系统页面、模型/权限/备份/系统信息；模型或偏好真实保存、加载和失败恢复 | frontend | `6c4dac3`（设置 UI、语言/主题、真实备份 UI）；`cd23708`（模型与能力刷新 fail-closed）；`a45b590`（刷新结果测试断言） | TC-P8-001/002/005/006/007/008/009/010/011/012；`p8`、`p8-entry`、`p8-boundaries`、`p8-ops`、`p8-about`、`p8-backup-input` | done；AC 覆盖详见域测试计划 |
| T8 | 偏好空态、初始加载、浏览器存储拒绝/重试及用户草稿保留 | frontend | `2e9c1b8`（设置偏好空/加载 E2E）；`6c4dac3`（中英文主要交互、主题与用户内容保留） | TC-P8-003；`p8` 的 SET-003-01/02 | done |
| T9 | 实际进程恢复、回滚、便携包和迁移的联合验收记录 | backend + QA | 后端实现/原生验证提交见十域验收索引的 P8 源码与原生证据行；前端触发与结果 UI 由 T7 覆盖 | TC-P8-005/009/012；同候选 SQLite/工作区持久数据、恢复后重启和独立 SIMO_HOME 导入 | done；Windows 安装生命周期仍标 partial |

本增补只记录代码归属和可复验映射；测试是否覆盖完整以 AC 矩阵为准，不从 `done` 推导 `covered`。
