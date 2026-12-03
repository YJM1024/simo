# COMP-system-console · 测试计划

状态：**active**。本计划把组件验收 A 项映射到真实存在的单测、集成测试和浏览器断言；PRD AC 最终状态仍以 P8/P9 独立矩阵为准。
组件契约：[`spec.md`](spec.md)；域规格：[`P8`](../product/P8-SET/spec.md)、[`P9`](../product/P9-TOOL/spec.md)；证据索引：[`ten-domain-acceptance.md`](../test/ten-domain-acceptance.md)。

## A 项映射

| Covers | 真实断言 / 场景 | 自动化层 | 状态与边界 |
|---|---|---|---|
| A1 | `integrates settings, preferences, and validated backup recovery with the local API`; `opens capability management from the data and capabilities settings section`; P8 `AC-SET-006-01`、P9 `AC-TOOL-001-01` | Unit / integration / isolated Chrome | 两个入口可达；E2E 同时读取真实服务目录。入口证据不单独推导 PRD 全覆盖。 |
| A2 | `fails closed on an empty model response, then retries and reads the real editable configuration`; `treats empty system info and permission responses as unknown, locks stale permissions, and recovers on retry`; `reports an API failure as a failure state instead of claiming an empty capability registry`; P8 `p8-boundaries`、P9 `p9` | Integration / Chrome | 空/畸形/错误/403 不展示假配置或旧可操作数据；重试成功回读服务端状态。 |
| A3 | `keeps the active model visible after a failed save, then stages the accepted model for restart`; `writes permission changes only to the selected session scope`; P8 `AC-SET-001-01`, `AC-SET-002-02`, `p8-ops` | Unit / integration / Chrome / native | 会话范围和 model pending 状态有直接断言；模型最终生效由同候选真实重启证明。 |
| A4 | `completes backup creation, download, import, restore, and portable package download`; `handles restored backup download, import and API failures with explicit messages`; P8 `p8-backup-input`、`AC-SYS-004-01/02` | Unit / integration / Chrome / native | UI 操作、错误/重试与精确备份 ID 集合有浏览器断言；重启后的数据库/工作区恢复由原生检查。 |
| A5 | `integrates MCP checks, capability detail, one-time approval, execution result, and audit readback`; `searches and pages real capability results, persists a toggle, and validates operator run arguments`; P9 `AC-TOOL-001-01`、`p9-boundaries` | Integration / Chrome / native | 同一 capability ID、session、approval ID、持久 receipt/audit 和执行结果相关联；使用已注册无害样本。 |
| A6 | `persists and applies theme preference immediately`; `changes the active interface language and restores it when settings are reopened`; `localizes capability controls, approval feedback and retry state while keeping identifiers intact`; P8 `p8`、`p8-entry` | Unit / integration / Chrome | 中英文主要交互、主题重载和键盘行为由浏览器真实操作验证；用户生成文本保持原样。 |
| A7 | `clears stale runtime, audit and log data during failed reads and shows loading before retry`; `recovers catalog, MCP, detail, policy, approval and execution failures without stale controls`; P8 `p8-ops`、`p8-about`、P9 `p9`、`p9-boundaries` | Unit / integration / Chrome | 包括 500/403、加载、空态与恢复。每个 API 区域由独立用例覆盖，不用一次通用错误断言代替。 |
| A8 | `npm run typecheck`; frontend `build.mjs` output includes app/global/system-console/team styles; P8 `p8-about` package/version checks | Typecheck / build / Chrome | typecheck/build 可重复。P8 矩阵唯一未闭合项是 Windows 原生 install/upgrade/rollback（`AC-SYS-006-01`）；CSS 多视口视觉核查引用同候选 QA 图。 |

## 复现命令

在仓库根目录运行：

```sh
cd frontend
npm run typecheck
npm run test -- src/components/SystemConsole.test.tsx src/components/SystemConsole.integration.test.tsx
node e2e/five/build.mjs <out>/build
node e2e/five/isolated.mjs <out>/build/build.json <out>/browser 43010 p8,p8-entry,p8-boundaries,p8-ops,p8-about,p8-backup-input,p9,p9-boundaries
```

独立验收索引 [`../test/ten-domain-acceptance.md`](../test/ten-domain-acceptance.md) 记录冻结源码、各平台产物、原生进程和截图路径。浏览器 mock 只控制边界响应；恢复后的成功状态必须从真实服务回读。原生备份恢复、回滚、迁移、包启动不以 Vitest 或 UI 截图替代。

## 覆盖状态

正式前端层数据：source `a45b590`，unit 240/240（4112/4322 lines，95.14%），integration 123/123（4113/4322 lines，95.16%）；typecheck 通过。P8 资格矩阵 23/24 full，唯一 partial `AC-SYS-006-01`；P9 PRD AC 矩阵见 [`P9 test plan`](../test/P9-TOOL/test-plan.md)。这些计数是不同口径，不应相加或互相代替。
