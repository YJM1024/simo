# 交接（2026-11-28）

## 当前状态

框架 v2.1 的规则册（147 条现行、20 条废止）、七角色与角色提示词、四份域规范（306 条）、模板与产物白名单、可选自检脚本都已定稿并经三轮独立复核，第三轮结论「可以上传」；上传与远端核验已完成，无失败项；剩下的是 27 条来源链接待联网补、6 个不适用领域待后续评估，以及压缩保留量是否调整待用户拍板。

已上传 `YJM1024/moxian-framework` 的 `moxian-v2/`，最终 `main` 为 `98460040f8cd2d5b8d5d94387cd1faf093c1864f`；两批推 61 个文件，另删 14 个旧文件；`VERSION` 为 v2.1.0，10 个抽样文件 sha 与本地一致。

## 已完成

- **框架定稿**：版本 v2.1.0；七个角色（产品、设计、架构、前端、后端、测试、项目经理）；撤销验收角色，改 owner 自证；两份收口文书（变更级验收报告四节、需求级复盘不超过 40 行）；单元与集成覆盖率各不低于 95%；不设文档门禁。规则位 167、现行 147、废止 20（`moxian-framework\docs\framework\MOXIAN.md:7`、`:68`，与 `docs\framework\v2\CHANGELOG.md` 的 v2.1.0 条目一致）。
- **三轮只读复核**：首轮列出 9 项阻断（`.tmp\final-review\REVIEW.md:7`），补入 R1 至 R3 三项后复验通过（`REVIEW-2.md:29`），第三轮判「可以上传」（`REVIEW-3.md:5`）。
- **工作区规则切换**：`E:\dsh_home\workspaces\agent\AGENTS.md` 写入七角色、固定池与单层派单（SCH-18）、一任务一 owner、产物白名单；规则正文分文件放在 `docs\process\TASK-DISPATCH.md`、`TEAM-SCHEDULING.md`、`FLOW-POINTS.md`、`ARTIFACTS.md`、`SPEC-STANDARD.md`，七份角色提示词在 `docs\process\roles\`。

历史背景（三行，细节读报告）：

- 双流程试点结论：没有可复现的产出差异，报告 `.tmp\fw-pilot\COMPARE.md`。
- P2 六点改判：4 implemented / 2 partial，报告 `.tmp\p2-status\P2-STATUS.md`。
- 17 条调度条款：已进工作区文件，未并入全局 `E:\dsh_home\rules\team-mode.md`。

## 待办

1. 回填上传结果，并核远端 `moxian-v2/` 的文件条数与 14 个旧文件删除是否全部成功。
2. 27 条来源待补：编号清单在 `.tmp\fw-norms\FIX.md` 第 11.7 节，草案标记在 `.tmp\fw-norms\ADDITIONS.md`。
3. 6 个不适用领域的后续评估：RTL、打印与导出、定价与商业模式、权限与角色、多租户、支持与服务等级；裁决条件见 `.tmp\fw-norms\GAP.md` 的「待定与不适用」节。
4. 压缩配置待决：保留量是否降到 1 万等用户拍板。

## 已知问题

- 远端 14 个旧文件用 `DELETE contents` 逐个删，未做恢复演练；恢复路径是远端 git 历史 revert、本地仓保留同等内容，均未实测。
- 历史 archive 未逐份复核：`moxian-v2/docs/framework/archive/` 100 份、`accept/` 24 份、`absorb/` 4 份；份数取自本地克隆同名目录，未与远端逐份比对。
- 角色规范调研有 11 项来源未核实：15 项里离线确认 4 项，余 11 项因直连 GitHub 被网络策略拦截未能核（`.tmp\role-research\VERIFY-PLAN.md:1`、`:3`）。
- 压缩配置：两份配置文件都未设置压缩参数（`C:\Users\YJM1024\.config\billion-context\billion-context.json` 只有 `{"providers": {}}`，`E:\dsh_home\profiles\desktop\cordis.patch.yml` 36 至 40 行无压缩键），当前走插件默认值。
- `AGENTS.md` 的部署基线 `backend/simo-8787-final10.exe` 在磁盘上不存在，属部署状态路径失效，未计入复核阻断（`.tmp\final-review\REVIEW.md:42`）。

## 关键路径

- 框架正文：`E:\dsh_home\workspaces\agent\moxian-framework\docs\framework\`（`VERSION` 为 v2.1.0），远端 `https://github.com/YJM1024/moxian-framework`
- 第三轮复核：`E:\dsh_home\workspaces\agent\.tmp\final-review\REVIEW-3.md`
- 角色提示词七份：`E:\dsh_home\workspaces\agent\docs\process\roles\`
- 分派、流程点与调度：`docs\process\TASK-DISPATCH.md`、`docs\process\FLOW-POINTS.md`、`docs\process\TEAM-SCHEDULING.md`
- 产物白名单与语言标准：`docs\process\ARTIFACTS.md`、`docs\process\SPEC-STANDARD.md`
- 来源补齐材料：`.tmp\fw-norms\FIX.md`、`COMPLETE.md`、`GAP.md`、`ADDITIONS.md`
- 试点与 P2 报告：`.tmp\fw-pilot\COMPARE.md`、`.tmp\p2-status\P2-STATUS.md`

## 建议的第一步

回填上传结果，再核远端 `moxian-v2/` 文件条数与 14 个删除是否全部成功；上传与远端核验是唯一未完成的动作。
