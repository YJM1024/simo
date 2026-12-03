# TEST PLAN · CHG-LEGACY-P10-METRIC

Covers: AC-P10-01…AC-P10-04（共 4 条，逐条见下表）

## 1. 范围与策略

- 只验证 P10 指标 的已存在的实现/展示，不新增产品能力。
- 自动化层级：Vitest component/integration（前端 69 个单测中相关套件）+ CDP E2E（11 场景中相关场景）+ 后端全量套件（不作为逐 PRD 证据）。
- 隔离：前端 fixture/mock；E2E 隔离 API 19230 + 临时 home；后端临时 `SIMO_HOME`/SQLite。不接触 8787 与正式数据。
- 证据口径：用例级 `pass` 不等于 PRD covered；无执行证据写 `missing`。

## 2. 环境与命令

```powershell
Set-Location E:\dsh_home\workspaces\agent\frontend
npm test
npm run test:e2e:cdp

Set-Location ..\backend
E:\dsh_home\workspaces\agent\toolchain\go\bin\go.exe test ./... -count=1 -json
```

已有结果：前端 69/69 PASS（8 文件）、CDP 11/11（连续 5 次）、后端 223/223 PASS（26 包，0 fail/skip，283.33s）。本包未重新执行。

## 3. AC → 测试矩阵

| AC | 用例 | 断言摘要 | 已有测试/证据 | 期望 | 结果 | 证据 |
| --- | --- | --- | --- | --- | --- | --- |
| AC-P10-01 | 性能/质量/延迟卡片显示真实指标，不展示假 0。 | 性能/质量/延迟卡片显示真实指标，不展示假 0。 | TC-P10-001/002/003；MetricsDashboard 9/9 部分。 | 全部断言通过，无 fail 与 skip | PARTIAL | docs/testing/EVIDENCE-20261120.md |
| AC-P10-02 | 7/30 天窗口切换，空/加载/错误/partialToday 有可见状态。 | 7/30 天窗口切换，空/加载/错误/partialToday 有可见状态。 | TC-P10-004/005；MetricsDashboard 9/9；E2E 01a。 | 全部断言通过，无 fail 与 skip | PASS（组件级） | docs/testing/EVIDENCE-20261120.md |
| AC-P10-03 | 明细表可键盘聚焦、口径可读、空态不误导。 | 明细表可键盘聚焦、口径可读、空态不误导。 | TC-P10-005；MetricsDashboard 9/9。 | 全部断言通过，无 fail 与 skip | PASS（组件级） | docs/testing/EVIDENCE-20261120.md |
| AC-P10-04 | 导出、对比、告警可配置并验证。 | 导出、对比、告警可配置并验证。 | TC-P10-006；未实现。 | 全部断言通过，无 fail 与 skip | MISSING | missing |

## 4. 域 test-plan 映射

- 主计划：[P10-METRIC test-plan](../../test/P10-METRIC/test-plan.md)
- 该域用例汇总：9 个用例（6 主 + 3 边界），用例级 0 pass / 8 partial / 1 missing；PRD 覆盖仍 **0 covered / 5 partial / 1 gap**。
- 主用例：`TC-P10-001`…`TC-P10-006`，边界 `TC-P10-E1`…`TC-P10-E3`；详见域计划锚点。本包不复制/改写状态。
- 未执行项：以域 test-plan 的 `missing` 为准，不在本包补写。

## 5. 回归范围

- 本域相关前端套件、E2E 相关场景与后端全量套件；全量通过只说明既有套件未回归，不证明产品 AC 完成。
- 未做真实浏览器多标签矩阵、移动端全设备、网络抖动、权限矩阵与长时运行。

## 6. 未覆盖 / 不适用

- 无导出/对比/告警
- 无真实后端聚合 E2E
- 质量/延迟边界未测
- 未验证生产 8787 的用户数据；E2E 使用隔离实例。
- 未做视觉像素/截图 diff；视觉验收不在本包。

## 7. 退出标准

- 所有证据可回指已有命令/报告；`missing` 不得写成 `pass`。
- PRD 状态不高于产品 spec：不新增 covered，不把 implementation 状态写成完成。
- 独立验收 Agent 签字前，本包只算归档基线。

## 8. 证据

- [evidence.md](evidence.md)
- [EVIDENCE-20261120](../../../docs/testing/EVIDENCE-20261120.md)
- [BACKEND-EVIDENCE-20261120](../../../docs/testing/BACKEND-EVIDENCE-20261120.md)
- [CDP summary](../../../frontend/e2e/report/cdp/summary.md)
- [TEST-REPORT](../../../frontend/review/TEST-REPORT.md)

## 2026-12-04 当前 AC 映射与执行结果

旧 AC-P10-01..04 表保留为 2026-11-20 快照；当前 12 条三段式 AC 均有独立 Chrome 检查：

| 当前 AC | 域用例 | 浏览器脚本 | 结果摘要 |
|---|---|---|---|
| AC-METRIC-001-01/02 | TC-P10-001 | `frontend/e2e/five/p10.mjs` 同 ID | full/full：真实指标、空窗口、错误/403/离线与恢复 |
| AC-METRIC-002-01/02 | TC-P10-002 | 同上 | full/full：真实完成/取消任务分子、分母及零样本 |
| AC-METRIC-003-01/02 | TC-P10-003 | 同上 | full/full：真实回复与 TTFT p50/p90、错误恢复 |
| AC-METRIC-004-01/02 | TC-P10-004 | 同上 | full/full：7/30d、时区、partialToday、窄屏/键盘 |
| AC-METRIC-005-01/02 | TC-P10-005 | 同上 | full/full：真实明细、失败隐藏旧数据、恢复 |
| AC-METRIC-006-01/02 | TC-P10-006 | 同上 | full/full：CSV 文件、窗口比较、阈值告警持久化、403/错误禁止旧数据导出 |

独立 macOS 与 Windows Chrome 158 快照 `7a8a16dadd99c0f118372377fd7d5ecc55c2fc67`：两平台各 12/12 passed、12/12 `scope=full`，各 15 张截图；macOS 核验 CSV `simo-metrics-7d-Asia-Shanghai.csv`（218 bytes）。原始报告分别位于 QA `candidate-v11-macos.tcxYUT/browser/p10/report.json` 与 `windows-v11.l2Hk4A/e2e-report/browser/p10/report.json`；正式索引见 [十域验收记录](../../test/ten-domain-acceptance.md)。复跑：`node frontend/e2e/five/build.mjs <out>/build`；`node frontend/e2e/five/isolated.mjs <out>/build/build.json <out>/browser 43010 p10`。域级边界 E1–E3 仍 partial，不把其未覆盖的超时组合折算为上述 AC 失败。
