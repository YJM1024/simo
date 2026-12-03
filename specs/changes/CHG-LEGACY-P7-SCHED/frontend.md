# FRONTEND · CHG-LEGACY-P7-SCHED

## 结论

**N/A（无前端交付）**。

## 理由

1. 本包只归档 P7 后端定时任务 API、调度和测试。
2. 仓库没有定时任务页面、列表/表单/运行状态 UI 或通知入口；产品 SCHED-005 的通知/重试也没有前端。
3. 任务边界禁止修改前端；不产出页面、组件或截图。
4. 产品 spec 中的用户可见 AC（列表、状态、失败提示）无法判定通过，已在 spec.md 记为缺失。

## 交付边界

- 页面/路由：N/A
- 组件 spec：N/A
- 视觉/交互验收：N/A
- 用户验收：不适用；后端契约由验收 Agent 独立签字

## 后续入口

若实现定时任务页面，应另开实现型 CHG，先设计列表/表单/错误态与通知交互，再做前端验收。

## 2026-12-04 当前前端交付补充

2026-11-20 的“无前端交付”是历史事实，当前已被 P7 UI 实现替代。实际入口由 `frontend/src/App.tsx` 路由至 `frontend/src/components/ScheduleDashboard.tsx`；交互包含列表/空态、创建、编辑、启停、立即运行、删除、错误恢复与失败回执/重试。样式位于 `frontend/src/components/components.css`。组件级行为由 `ScheduleDashboard.test.tsx` 与 `ScheduleDashboard.integration.test.tsx` 覆盖，真实端到端由 `frontend/e2e/five/p7.mjs` 覆盖。

本域未发现独立 `COMP-*` 可复用组件契约；ScheduleDashboard 是页面级功能，适用交互/页面契约即本节与 `specs/product/P7-SCHED/spec.md`，COMP 栏标 N/A。当前 Chrome 截图及结果按 SHA 收录于 `specs/test/ten-domain-acceptance.md`。
