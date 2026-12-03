# EVIDENCE · CHG-LEGACY-P10-METRIC

- 日期：2026-11-20
- 执行者：product / test（历史归档）
- 结论：**PASS WITH NOTES**（已有测试通过；P10 指标 的产品能力仍为 partial/未实现混合，未升级 covered）
- 变更性质：docs-only；未改代码、未改数据、未启动 8787

结果：引用 2026-11-20 执行记录；未覆盖项按 `missing` 记，不宣称通过。

## 1. 已有执行命令

```powershell
# 前端
Set-Location E:\dsh_home\workspaces\agent\frontend
npm test                 # 69/69 PASS
npm run test:e2e:cdp     # 11/11 PASS，连续 5 次

# 后端
Set-Location ..\backend
E:\dsh_home\workspaces\agent\toolchain\go\bin\go.exe test ./... -count=1 -json
# 223/223 PASS，26 包，0 fail/skip，283.33s
```

## 2. 全量计数

| 指标 | 值 |
|---|---|
| 前端单测 | 69/69 PASS（8 文件） |
| CDP E2E | 11/11 PASS，连续 5 次 |
| 后端测试 | 223/223 PASS（26 包，0 fail/skip，283.33s） |
| 覆盖率 | 仅 `library.tsx`：lines 85.58% / statements 80.25% / functions 82.31% / branches 80.89% |
| 8787 | build `mwfzyf8u-h9f0d`，health 200，PID 42660，`-model real` |

## 3. PRD 覆盖（本包不升级）

| PRD | 名称 | 产品状态 | 已有证据 / 缺口 |
|---|---|---|---|
| PRD-METRIC-001 | 系统性能指标 | 已实现 | MetricsDashboard 9/9；E2E 01a/01b。 |
| PRD-METRIC-002 | 任务质量指标 | 部分 | MetricsDashboard 9/9 展示部分；无后端质量聚合契约测试。 |
| PRD-METRIC-003 | 延迟 p50/p90 | 部分 | MetricsDashboard 9/9；无真实延迟样本。 |
| PRD-METRIC-004 | 7/30 天窗口 | 已实现 | MetricsDashboard 9/9；E2E 01a/01b。 |
| PRD-METRIC-005 | 明细表与口径 | 已实现 | MetricsDashboard 9/9（含空/错/partial 态）。 |
| PRD-METRIC-006 | 导出/对比/告警 | 未实现 | 无实现/无测试，保持 gap。 |

- 域用例汇总：9 个用例（6 主 + 3 边界），用例级 0 pass / 8 partial / 1 missing。
- PRD 覆盖仍 **0 covered / 5 partial / 1 gap**；全仓仍 **covered 0 / partial 48 / gap 23**（本包不改写）。
- 已有测试通过不等于产品 AC 完成；`implemented` 字样不在本包 status 中出现。

## 4. 证据来源

- [前端证据](../../../docs/testing/EVIDENCE-20261120.md)
- [后端证据](../../../docs/testing/BACKEND-EVIDENCE-20261120.md)
- [CDP summary](../../../frontend/e2e/report/cdp/summary.md)
- [前端测试报告](../../../frontend/review/TEST-REPORT.md)
- [域 test-plan](../../test/P10-METRIC/test-plan.md)
- 历史 FE/COMP 包：见 `docs/product/TRACEABILITY.md` 与 `specs/README.md`。

## 5. 未验证项 / 限制

- 无导出/对比/告警
- 无真实后端聚合 E2E
- 质量/延迟边界未测
- 未做真实多标签/移动设备/网络抖动矩阵。
- 未做逐路由 HTTP 错误/权限契约矩阵。
- 未做视觉验收、截图 diff、真实生产数据回归。
- 本包未重新执行任何测试，只引用已有报告；报告移动时需重新核对。

## AC 证据索引

| 证据 ID | AC | 类型 | 命令 | 路径 | 生成时间 | 结果 | 可复跑 | 轮次 |
|---|---|---|---|---|---|---|---|---|
| E-AC-P10-01-01 | AC-P10-01 | 单元测试日志 | go test ./... -count=1 | docs/testing/BACKEND-EVIDENCE-20261120.md | 2026-11-20 | missing | 否 | 0 |
| E-AC-P10-04-01 | AC-P10-04 | 单元测试日志 | go test ./... -count=1 | docs/testing/BACKEND-EVIDENCE-20261120.md | 2026-11-20 | missing | 否 | 0 |
| E-AC-P10-02-01 | AC-P10-02 | 单元测试日志 | go test ./... -count=1 | docs/testing/BACKEND-EVIDENCE-20261120.md | 2026-11-20 | missing | 否 | 0 |
| E-AC-P10-03-01 | AC-P10-03 | 单元测试日志 | go test ./... -count=1 | docs/testing/BACKEND-EVIDENCE-20261120.md | 2026-11-20 | missing | 否 | 0 |

> 本表按 AC 汇总已有证据来源与判定；逐条细节仍以本文件下列各节与 `test-plan.md` 为准。

## 2026-12-04 当前独立验收补充（2026-11-20 记录保留为历史）

- 被验候选 SHA：`7a8a16dadd99c0f118372377fd7d5ecc55c2fc67`；相关实现/修复提交：相关实现/修复提交：`2bc1a2b2aec471394359bbd4ed21c37e8ec69904`、`ef40a4c28ec55cca3b9900130a15d2273bc37e5e`、`10d0bc3d47093e9e1bdd02bbb1aeec43fd123d6c`。
- 独立执行：macOS 与 Windows Chrome 158 各自 12 条三段式 AC 12/12 passed、scope full，各 15 张截图；macOS CSV 文件 `simo-metrics-7d-Asia-Shanghai.csv`，218 bytes。
- 覆盖：真实任务质量分子/分母；真实响应/TTFT 分位数；窗口与时区；明细；导出/比较/阈值设置持久化；空、错误、403、离线和恢复；权限或读取失败时不导出陈旧数据。
- 结果索引：[`specs/test/ten-domain-acceptance.md`](../../test/ten-domain-acceptance.md)；脚本 [`frontend/e2e/five/p10.mjs`](../../../frontend/e2e/five/p10.mjs)；AC 逐条映射 [`specs/test/P10-METRIC/test-plan.md`](../../test/P10-METRIC/test-plan.md)。
- 限制：这是 macOS Chrome 158 的记录；不单独证明 Windows 同 SHA。域级 E1–E3 仍 partial（未穷举每子域的加载组合/超时矩阵）。历史 ledger 中 `missing` 指 2026-11-20 当时，不是本次结果。

- 冻结候选跟进：QA 正在核对最终源 `1a8c67c2`。只有 QA 同 SHA 最终结果到达后，才把该候选写为当前冻结验收并填入 [`specs/test/ten-domain-acceptance.md`](../../test/ten-domain-acceptance.md)；本节 `7a8a16da` 仍标为 v11 双平台历史实证。
