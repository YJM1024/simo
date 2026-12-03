# EVIDENCE · CHG-LEGACY-P7-SCHED

- 日期：2026-11-20
- 执行者：backend（kernel-builder）
- 结论：**PASS WITH NOTES**（M13 精确测试（`TestM13OnceScheduleFires`、`TestM13InvalidCronAndNextRun`、`TestM13ApprovalPausesSchedule`、`TestM13RestartAndMissedCompensation`、`TestM13PauseAndRunNow`）通过；通知/重试/UI 未实现，P7 仍为 partial）
- 变更性质：docs-only；未改代码/数据，未启动 8787

## 1. 执行命令

```powershell
Set-Location E:\dsh_home\workspaces\agent\backend
$env:GOCACHE=(Resolve-Path '..\.tmp\gocache').Path
$env:GOPATH=(Resolve-Path '..\.tmp\gopath').Path
$env:TMP=(Resolve-Path '..\.tmp\tmp').Path
$env:TEMP=$env:TMP
E:\dsh_home\workspaces\agent\toolchain\go\bin\go.exe test ./... -count=1 -json
```

结果：exit 0；DURATION_SEC=283.33；日志 `backend/../.tmp/backend-fulltest-20261120.jsonl`。

## 2. 全量计数

| 指标 | 值 |
|---|---|
| packages | 26 |
| 有测试且通过 | 16 |
| 无测试文件 | 10 |
| run/pass | 223 |
| fail | 0 |
| skip | 0 |

## 3. P7 相关测试（全部 PASS）

- `TestM13OnceScheduleFires`
- `TestM13InvalidCronAndNextRun`
- `TestM13ApprovalPausesSchedule`
- `TestM13RestartAndMissedCompensation`
- `TestM13PauseAndRunNow`

均在 `backend/cmd/simo/m13_test.go`。

## 4. 覆盖结论

| PRD | 测试 | 产品状态 | 备注 |
|---|---|---|---|
| SCHED-001 | `TestM13OnceScheduleFires`、`TestM13InvalidCronAndNextRun`、`TestM13ApprovalPausesSchedule`、`TestM13RestartAndMissedCompensation`、`TestM13PauseAndRunNow` | partial | CRUD 主路径有；无 UI，DELETE/PATCH 错误未覆盖 |
| SCHED-002 | M13Invalid.../Pause... | partial | nextRunAt 有；无空列表/排序 |
| SCHED-003 | M13Pause.../Once... | partial | run-now/幂等有；无并发测试 |
| SCHED-004 | M13Invalid.../Once... | partial | 类型/时区基础有；无 DST/完整 cron 边界 |
| SCHED-005 | 无 | unimplemented | 无通知/手动重试/告警产品能力 |

## 5. 未验证项 / 限制

1. 无前端，列表/状态/失败提示无法验收。
2. 无通知渠道、失败告警、手动重试测试。
3. 无 DST、跨日、6 段 cron、非法 timezone 的完整测试。
4. 启动补偿只补最近一次 missed run；多周期停机语义未验证。
5. 测试依赖 5s tick 和短时间窗口，存在时间敏感性；全量通过不代表生产准点率。

## AC 证据索引

| 证据 ID | AC | 类型 | 命令 | 路径 | 生成时间 | 结果 | 可复跑 | 轮次 |
|---|---|---|---|---|---|---|---|---|
| E-AC-P7-01-01 | AC-P7-01 | 单元测试日志 | go test ./... -count=1 | docs/testing/BACKEND-EVIDENCE-20261120.md | 2026-11-20 | missing | 否 | 0 |
| E-AC-P7-08-01 | AC-P7-08 | 单元测试日志 | go test ./... -count=1 | docs/testing/BACKEND-EVIDENCE-20261120.md | 2026-11-20 | missing | 否 | 0 |
| E-AC-P7-02-01 | AC-P7-02 | 单元测试日志 | go test ./... -count=1 | docs/testing/BACKEND-EVIDENCE-20261120.md | 2026-11-20 | missing | 否 | 0 |
| E-AC-P7-03-01 | AC-P7-03 | 单元测试日志 | go test ./... -count=1 | docs/testing/BACKEND-EVIDENCE-20261120.md | 2026-11-20 | missing | 否 | 0 |
| E-AC-P7-04-01 | AC-P7-04 | 单元测试日志 | go test ./... -count=1 | docs/testing/BACKEND-EVIDENCE-20261120.md | 2026-11-20 | missing | 否 | 0 |
| E-AC-P7-05-01 | AC-P7-05 | 单元测试日志 | go test ./... -count=1 | docs/testing/BACKEND-EVIDENCE-20261120.md | 2026-11-20 | missing | 否 | 0 |
| E-AC-P7-06-01 | AC-P7-06 | 单元测试日志 | go test ./... -count=1 | docs/testing/BACKEND-EVIDENCE-20261120.md | 2026-11-20 | missing | 否 | 0 |
| E-AC-P7-07-01 | AC-P7-07 | 单元测试日志 | go test ./... -count=1 | docs/testing/BACKEND-EVIDENCE-20261120.md | 2026-11-20 | missing | 否 | 0 |

> 本表按 AC 汇总已有证据来源与判定；逐条细节仍以本文件下列各节与 `test-plan.md` 为准。

## 2026-12-04 当前独立验收补充（历史执行记录保留）

- 被验候选 SHA：`7a8a16dadd99c0f118372377fd7d5ecc55c2fc67`（包含已交付调度 UI/后端与恢复修正）。
- 独立执行：macOS 与 Windows Chrome 158，各自 P7 的 10 条 AC 均 10/10 passed、scope full，各 15 张截图；真实调度状态用无缓存 HTTP 回读。
- 覆盖：创建/编辑/暂停/删除、空态、接口错误恢复、列表时区和下次运行、到期执行与幂等、cron/时区验证、失败持久通知、用户重试、进程重启后成功回执读取。
- 报告/截图：正式结果索引 [`specs/test/ten-domain-acceptance.md`](../../test/ten-domain-acceptance.md)，场景实现 [`frontend/e2e/five/p7.mjs`](../../../frontend/e2e/five/p7.mjs)，逐项映射 [`specs/test/P7-SCHED/test-plan.md`](../../test/P7-SCHED/test-plan.md)。
- 限制：该证据只证明列出的 10 条 AC；三条域级 E 边界仍 partial，不能宣称 DST 全矩阵、多实例并发或 DB 故障超时已验。旧证据 ledger 中 `missing` 是 2026-11-20 的历史值，未覆盖本轮 Chrome。

- 冻结候选跟进：QA 正在核对最终源 `1a8c67c2`。只有 QA 同 SHA 最终结果到达后，才把该候选写为当前冻结验收并填入 [`specs/test/ten-domain-acceptance.md`](../../test/ten-domain-acceptance.md)；本节 `7a8a16da` 仍标为 v11 双平台历史实证。
