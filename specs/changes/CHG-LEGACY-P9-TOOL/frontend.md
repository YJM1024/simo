# FRONTEND · CHG-LEGACY-P9-TOOL

> 历史基线（2026-11-20）：本文中的“没有工具管理页/MCP/Skills/能力目录 UI”描述当日状态，后续 P9 前端已经实现。当前范围与实测见 [P9 产品规格](../../product/P9-TOOL/spec.md)、[P9 测试计划](../../test/P9-TOOL/test-plan.md) 和 [十域验收索引](../../../docs/product/TRACEABILITY.md)。

## 2026-12-04 当前前端契约与交付

当前前端实现不是 N/A：`frontend/src/components/SystemConsole.tsx` 导出 `ToolsCapabilities`，通过顶层“工具与能力”路由提供 capability catalog、MCP、Skills、CLI、联网工具、审批与执行；权限编辑由同组件导出的 `SettingsAndSystem` 承载。组件行为和 UI 数据边界见 [`COMP-system-console/spec.md`](../../COMP-system-console/spec.md) 与 [`test-plan.md`](../../COMP-system-console/test-plan.md)。

P9 的 7 个 PRD、14 条 AC 在独立 Chrome P9 runner 中 14/14 full；具体 E2E 映射、空/加载/失败/权限不足恢复证据见 [P9 产品 spec §8](../../product/P9-TOOL/spec.md) 和 [P9 测试计划](../../test/P9-TOOL/test-plan.md)。截图/结果：[`p9-runtime-header-refresh.k8B0P9`](../../../../验收记录/司墨后五域-20261203/qa/p9-runtime-header-refresh.k8B0P9/browser/p9/report.json)。历史 N/A 结论保留为 2026-11-20 归档快照。

## 历史结论（2026-11-20）

**N/A（无前端交付）**。

## 理由

1. 本包只归档 P9 后端工具、审批、沙箱、web 工具和 action 能力。
2. 仓库没有工具管理页、审批中心 UI、MCP/Skills 配置页或能力目录 UI。
3. 任务边界禁止修改前端；本包不产出页面、组件、截图或视觉验收。
4. 产品 spec 中用户可见的工具配置/审批交互 AC 不能判定通过，已在 spec.md 记为缺失。

## 交付边界

- 页面/路由：N/A
- 组件 spec：N/A
- 视觉/交互验收：N/A
- 用户验收：不适用；后端契约由验收 Agent 独立签字

## 后续入口

若实现工具/审批 UI，应另开实现型 CHG，覆盖工具列表、权限配置、审批确认、危险操作提示、执行结果展示，再做前端验收。
