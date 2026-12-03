# FRONTEND · CHG-LEGACY-P10-METRIC

## 1. 结论

仪表盘组件与窗口/空错态有组件级证据；质量/延迟真实数据、导出/对比/告警未交付。

## 2. 现有文件与职责

- `frontend/src/components/library.tsx:750`（MetricsDashboard：窗口/卡片/明细/空错态）
- `frontend/src/components/library.tsx:267`（WorkbenchChart：图表）
- `frontend/src/app.tsx（工作台指标区）`

## 3. 测试证据

MetricsDashboard.test.tsx 9/9；App.integration 7/7（工作台指标路径）；E2E 01a/01b；无导出/对比/告警测试。

## 4. 缺口

- 无导出/对比/告警
- 无真实后端聚合 E2E
- 质量/延迟边界未测
- 视觉/交互未做独立验收；本包不替代用户/验收 Agent 签字。
- 未验证真实后端错误码、权限、空/加载/失败全矩阵。

## 5. 交付边界

- 本包不新增页面、组件、交互或样式；只归档已存在前端事实。
- 未实现 PRD 不得因本包出现而视为已交付。

## 2026-12-04 当前前端交付补充

旧 §1–5 记录的是 2026-11-20 仪表盘早期能力。当前 MetricsDashboard 位于 `frontend/src/components/library.tsx`，工作台入口在 `frontend/src/app.tsx`；共享数据请求在 `frontend/src/api.ts`。FE-008（`specs/FE-008-metrics-dashboard/spec.md`）是 METRIC-001..005 的前端开发/组件契约；当前组件测试位于 `frontend/src/components/Sol90MetricsDashboard.test.tsx`，工作台 integration 有 `App.metrics-recovery.integration.test.tsx`。

METRIC-006 当前 UI 合同：CSV 下载；可切换对比窗口并显示当前/对照真实值；告警 metric 与数值阈值可配置并持久保存；错误/403/loading 状态禁止导出；恢复成功后可再次导出。实现见 `library.tsx` 的 MetricsDashboard 与 `Sol90MetricsDashboard.test.tsx`，端到端见 `frontend/e2e/five/p10.mjs`。该功能于本轮证据前已实现；本补充只登记已观察事实，不声称存在更早的批准时间戳。COMP 栏：复用 FE-008 所描述的 MetricsDashboard，不另有独立 `COMP-*` 文档；该组件契约已于 2026-12-04 增补 P10-006 的当前对比/CSV/阈值行为（见 [FE-008 增量契约](../../FE-008-metrics-dashboard/spec.md#p10-metric-006-addendum)）。
