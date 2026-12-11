#### PRD-FILE-001 · 会话文件聚合与列表
<a id="prd-file-001"></a>

- 优先级：P0
- 实现状态：`partial`
- 关联：CHANGE [CHG-B1-001](../../changes/CHG-B1-001/spec.md)；开发 [M11](../../../docs/m11-contract.md)；组件 —；任务卡 [后端任务](../../../docs/tasks/backend.md)
- 落地前差距（历史审计）：后端聚合/分页存在，前端无文件页；无域级测试与证据。
- 当前剩余缺口：前端无文件页入口；AC 已改写为可判定，域级证据仍 missing。
- 目标行为：会话内能进入文件页，页内列出该会话的产物、上传与工作区文件，字段完整、空态与失败有出口，非法 `kind` 与会话不存在都被明确拒绝。
- AC：
  - `AC-FILE-001-01` **主路径：会话文件页入口与条数一致**；前置：会话 S 有 2 个 artifact、1 个 upload；动作：在会话右栏点击「文件」标签进入文件页；观察：抽屉内列出 3 行文件；
    判据：入口固定在会话右栏「文件」标签，`GET /api/sessions/S/files` 返回 `ok=true`、`total=3`，DOM 文件行数 = `files.length`，逐行 `name` 与接口一致（2026-11-22 已裁决）；断言：`scripts/ac/AC-FILE-001-01.mjs` case `主路径`；证据：脚本 JSON + 走查截图；判定：自动+人工。
  - `AC-FILE-001-02` **列表字段完整**；前置：同上 3 个文件；动作：读取列表；观察：每行显示文件名、大小、类型、时间；判据：接口每项含 `id/kind/name/mime/size/createdAt/source/previewUrl/downloadUrl` 九字段；DOM 每行文本含格式化后的大小（`B/KB/MB`，1 位小数，容差 0.1）与时间；缺字段即 fail；
    断言：`scripts/ac/AC-FILE-001-02.mjs` case `主路径`；证据：脚本 JSON + 截图；判定：自动+人工。
  - `AC-FILE-001-03` **空态**；前置：会话 S0 无任何文件；动作：打开文件页；观察：显示空态文案，文件行数为 0 且不显示假总数；判据：接口 `total=0`、`files=[]`，DOM 空态节点存在、文件行数为 0；断言：`scripts/ac/AC-FILE-001-03.mjs` case `主路径`；证据：脚本 JSON + 截图；判定：自动+人工。
  - `AC-FILE-001-04` **加载失败可重试**；前置：把 `/api/sessions/S/files` 置为 500；动作：打开文件页并点击「重试」；观察：先出现错误态，点击后重新请求；判据：错误态期间文件行数为 0；点击后该接口请求计数由 1 变 2；断言：`scripts/ac/AC-FILE-001-04.mjs` case `负路径-接口 500`；证据：脚本 JSON + 网络日志；判定：自动。
  - `AC-FILE-001-05` **负路径：非法 kind 被拒**；前置：无；动作：`GET /api/sessions/S/files?kind=docx`；观察：返回 400，文案为「kind 只支持 artifact\|upload\|workspace」；判据：HTTP 400 + `error.message` 精确匹配该文案；前端下拉不提供 `docx` 选项（DOM 选项集合 = 3 类或含「全部」）；
    断言：`scripts/ac/AC-FILE-001-05.mjs` case `负路径-非法 kind`；证据：脚本 JSON；判定：自动。
  - `AC-FILE-001-06` **负路径：会话不存在**；前置：会话 id `nope` 不存在；动作：`GET /api/sessions/nope/files`；观察：返回 404，文案为「会话不存在」；判据：HTTP 404 + `error.message="会话不存在"`，前端显示同文案且不渲染空态；断言：`scripts/ac/AC-FILE-001-06.mjs` case `负路径-会话不存在`；证据：脚本 JSON + 截图；判定：自动+人工。
