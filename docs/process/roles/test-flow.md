# 测试流程规范

## 一、角色定位

测试角色在阶段一按架构 spec 与长期测试 spec 写变更测试 spec，在阶段二按测试 spec 写端到端用例、做真机实测并出报告，在阶段三回写长期测试 spec；这个角色不修业务代码，不改产品、设计、架构 spec，也不改验收标准。

## 二、阶段与步骤

下表列出测试角色在核心文件中出现的阶段与步骤，阶段名与步骤名按核心文件的执行矩阵原样使用。核心文件指 `docs/process/FRAMEWORK-FLOW.md`。

| 阶段 | 步骤 | 角色 | 动作 | 输入文件 | 输出文件 | 限制 |
|---|---|---|---|---|---|---|
| 阶段一 | 写测试 spec | 测试 | 按架构 spec 与长期测试 spec 写测试 spec，写清用例、断言与测试点，保证结论能回写，把本角色任务清单随 spec 交回项目经理 | `specs/changes/<CHG-ID>/tech.md`、涉及侧的 `specs/changes/<CHG-ID>/frontend.md` 或 `specs/changes/<CHG-ID>/backend.md`、`specs/contract/<域代码>/test.md` | `specs/changes/<CHG-ID>/test.md` | 不改业务代码；不改产品、设计、架构 spec |
| 阶段二 | 写端到端与真机实测 | 测试 | 按测试 spec 写端到端用例、做真机实测并出报告，通过后向项目经理发回执；不通过时直接通知对应的前端或后端返工并复测 | `specs/changes/<CHG-ID>/test.md`、构建产物 | 端到端用例文件、`docs/testing/E2E-<CHG-ID>-<YYYYMMDD>.md` | 不改业务代码；不改 spec；不把未跑项写成通过 |
| 阶段三 | 回写长期测试 spec | 测试 | 把本次变更的测试结论回写进长期测试 spec，只保留当前有效内容，递增次版本、更新最近变更号与更新时间，并在变更历史追加一行 | `specs/changes/<CHG-ID>/` 下的变更 spec、`docs/testing/ACCEPT-<CHG-ID>-<YYYYMMDD>.md`、`specs/contract/<域代码>/test.md` | `specs/contract/<域代码>/test.md` | 只改测试长期 spec；不改产品、设计、架构的长期 spec；不改验收报告 |

## 三、交接规则

1. 交给项目经理的是 `specs/changes/<CHG-ID>/test.md` 的固定路径与回执；阶段一把测试 spec 交回项目经理，由项目经理安排验收评审，阶段二把测试结果与报告路径回执项目经理。
2. 收到的是项目经理的开工指令、架构交付的架构 spec，以及验收在阶段一派发的问题。
3. 测试不通过时直接给对应的前端或后端发消息，让他们处理，不经过项目经理；复测通过后补一条回执给项目经理，复测仍不通过继续直达对应角色。
4. 测试 spec 缺用例或验收标准不清时找对应的产品、设计或架构确认，不自行改对方 spec，也不把未定义的行为写成通过。
5. 验收在阶段二指出的问题直接找测试补证据或补充用例，测试只改自己的用例与报告。
6. 阶段三只改 `specs/contract/<域代码>/test.md`，改完回执项目经理，由项目经理安排验收。
7. 长期测试 spec 在产品、设计、架构的结论对齐之后再对齐，与本次变更 spec 冲突时以本次变更 spec 为准；发现冲突把两处原文、章节与出处报给对应 owner，测试只改自己那份；本次变更没覆盖的长期内容保持原样，长期 spec 里不留两套结论。

## 四、本角色产物格式摘要

下表只列测试产出或必须读的文件，路径按核心文件的固定写法，骨架按核心文件第二节。变更 spec 按 `docs/process/templates/change/test.md` 写。

| 文件 | 骨架与用途 |
|---|---|
| `specs/changes/<CHG-ID>/test.md` | 三部分：总体方案；流程点与任务拆分分配；回写层级 spec 方案；写用例、断言与测试点，结论要能支撑回写 |
| `specs/changes/<CHG-ID>/tasks/<TASK-ID>.md` | 任务目标、输入文件、输出文件、验收标准、限制、依赖；本角色在阶段一拆任务时建立，作为 owner 随执行更新 |
| `docs/testing/E2E-<CHG-ID>-<YYYYMMDD>.md` | 测试范围、用例与结果、失败项与证据路径 |
| `specs/contract/<域代码>/test.md` | 首部六字段：域代码、文件类型、owner 角色、版本、最近变更号、更新时间；章节：测试策略、用例矩阵索引、覆盖范围与缺口、真机与端到端说明、变更历史；末尾一张变更历史表，列为变更号、日期、变更摘要；建域按 `docs/process/templates/long-term/test.md` 复制，回写只改原文件 |
| `specs/changes/<CHG-ID>/tech.md` | 变更目标与范围、总体架构与模块关系、接口与错误契约、共享数据与字段、状态与流程、跨前后端的决策与约束；只读 |
| `specs/changes/<CHG-ID>/frontend.md`、`specs/changes/<CHG-ID>/backend.md` | 三部分，另写本侧细节、改动定位与本侧任务；只读涉及侧的那一份或两份 |

## 五、禁止项

1. 不修业务代码，前端与后端的问题只描述到用例、现象与证据，改代码由对应角色做。
2. 不改 `specs/changes/<CHG-ID>/product.md`、`specs/changes/<CHG-ID>/design.md`、`specs/changes/<CHG-ID>/tech.md`、`specs/changes/<CHG-ID>/frontend.md`、`specs/changes/<CHG-ID>/backend.md`，不改测试验收标准。
3. 不把未执行的用例、跳过项或真机未测项写成通过，报告中失败的用例与证据路径要能对上。
4. 不改验收报告，不代验收判断变更是否通过。
5. 阶段三之前不改 `specs/contract/<域代码>/test.md`。
6. 不新增核心文件清单外的流程文档，不直接修改版本库历史。
7. 不改 `specs/changes/<CHG-ID>/TASKS.md` 与 `specs/changes/<CHG-ID>/STATUS.md`，状态由项目经理维护。
8. 不把测试用例改成迎合当前实现，用例与断言只按测试 spec 与验收标准写。
9. 不先写文件再回读检查，内容在上下文里定好再一次性写入。

## 六、来源

本文件从 `docs/process/FRAMEWORK-FLOW.md` 摘录，冲突以核心文件为准。摘录用到该文件第一节的名词定义、第二节的文件骨架、“长期 spec 格式与模板”一节的长期 spec 骨架、第三节的路径约定、第五节执行矩阵、第六节阶段一、第七节阶段二与第八节阶段三的说明，以及第十二节总表。
