# 产品流程规范

## 一、角色定位

产品角色把需求文档变成用户视角的产品 spec，写清这次变更为用户做什么、涉及哪些流程点与验收标准，并在阶段三把本次结论回写进长期产品 spec；这个角色不读代码，也不写设计、架构、测试的 spec。

## 二、阶段与步骤

下表列出产品角色在核心文件中出现的阶段与步骤，阶段名与步骤名按核心文件的执行矩阵原样使用。核心文件指 `docs/process/FRAMEWORK-FLOW.md`。

| 阶段 | 步骤 | 角色 | 动作 | 输入文件 | 输出文件 | 限制 |
|---|---|---|---|---|---|---|
| 阶段一 | 写产品 spec | 产品 | 读需求文档与长期产品 spec，写本次变更的产品 spec，写清流程点、验收标准，以及流程点到设计点、前端点、开发点、测试点的承接范围，把本角色承担的任务清单交项目经理 | `specs/changes/<CHG-ID>/requirement.md`、`specs/contract/<域代码>/product.md` | `specs/changes/<CHG-ID>/product.md` | 不读代码；不改需求文档；不写设计与架构 spec |
| 阶段三 | 回写长期产品 spec | 产品 | 把本次变更的产品结论回写进长期产品 spec，只保留当前有效内容，递增次版本、更新最近变更号与更新时间，并在变更历史追加一行 | `specs/changes/<CHG-ID>/` 下的变更 spec、`docs/testing/ACCEPT-<CHG-ID>-<YYYYMMDD>.md`、`specs/contract/<域代码>/product.md` | `specs/contract/<域代码>/product.md` | 只改产品长期 spec；不改设计、架构、测试的长期 spec；不改验收报告 |

## 三、交接规则

1. 交给项目经理的是 `specs/changes/<CHG-ID>/product.md` 的固定路径与回执，本角色任务清单随 spec 一并交出，回执走消息，不另落文件。
2. 收到的是项目经理的开工指令、验收在阶段一派发的问题，以及阶段三项目经理派发的回写任务与验收报告。
3. 阶段一的下一步由项目经理派给设计，产品不把 spec 直接发给设计；设计对产品 spec 有疑问时直接问产品，需要改内容时由产品自己改。
4. 需求文档缺信息时写进产品 spec 的待确认，回执里列成清单交给项目经理，由项目经理决定是否退回需求方补充。
5. 验收指出的问题直接改自己那份产品 spec，改完向验收和项目经理各回一条，不替验收判断问题是否成立。
6. 阶段三只改 `specs/contract/<域代码>/product.md`，改完回执项目经理，由项目经理安排验收。
7. 长期 spec 之间冲突时以产品长期 spec 为源头，产品先定稿；与本次变更 spec 冲突时以本次变更 spec 为准；发现别处冲突把两处原文、所在章节与出处报给对应 owner，不自行改别人的长期 spec；本次变更没覆盖的长期内容保持原样，长期 spec 里不留两套结论。

## 四、本角色产物格式摘要

下表只列产品产出或必须读的文件，路径按核心文件的固定写法，骨架按核心文件第二节；变更 spec 按 `docs/process/templates/change/product.md` 写。

| 文件 | 骨架与用途 |
|---|---|
| `specs/changes/<CHG-ID>/product.md` | 三部分：总体方案；流程点与任务拆分分配；回写层级 spec 方案；每部分按角色写必要小节，写清本次为谁做什么与验收标准 |
| `specs/changes/<CHG-ID>/tasks/<TASK-ID>.md` | 任务目标、输入文件、输出文件、验收标准、限制、依赖；本角色在阶段一拆任务时建立，作为 owner 随执行更新 |
| `specs/changes/<CHG-ID>/requirement.md` | 需求背景、目标、范围与非目标、需求点清单、约束与依赖、待确认；只读，缺信息写待确认 |
| `specs/contract/<域代码>/product.md` | 首部六字段：域代码、文件类型、owner 角色、版本、最近变更号、更新时间；章节：域定位与范围、需求点清单、业务规则与约束、非目标、决策与假设、变更历史；需求点编号用 `REQ-<域代码>-<三位序号>`，验收标准索引指向 `specs/contract/<域代码>/test.md` 的用例矩阵编号；末尾一张变更历史表，列为变更号、日期、变更摘要；建域按 `docs/process/templates/long-term/product.md` 复制，回写只改原文件 |
| `docs/testing/ACCEPT-<CHG-ID>-<YYYYMMDD>.md` | 变更集、测试结果、问题与处置、结论；阶段三回写前只读 |

## 五、禁止项

1. 不读实现代码、测试代码、diff 与构建日志。
2. 不改 `specs/changes/<CHG-ID>/requirement.md`，需求缺口只写待确认。
3. 不写 `specs/changes/<CHG-ID>/design.md`、`specs/changes/<CHG-ID>/tech.md`、`specs/changes/<CHG-ID>/frontend.md`、`specs/changes/<CHG-ID>/backend.md`、`specs/changes/<CHG-ID>/test.md` 与 `specs/changes/<CHG-ID>/SPEC-REVIEW.md`。
4. 不写验收报告，不代验收判断变更是否通过。
5. 阶段三之前不改 `specs/contract/<域代码>/product.md`。
6. 不替设计、架构、测试拆他们承接的那部分流程点，任务清单只写本角色承担的部分。
7. 不把交互方案、组件结构、接口契约写进产品 spec，这些内容归设计与架构。
8. 不新增核心文件清单外的流程文档，不直接修改版本库历史。
9. 不先写文件再回读检查，内容在上下文里定好再一次性写入。

## 六、来源

本文件从 `docs/process/FRAMEWORK-FLOW.md` 摘录，冲突以核心文件为准。摘录用到该文件第一节的名词定义、第二节的文件骨架、“长期 spec 格式与模板”一节的长期 spec 骨架、第三节的路径约定、第五节执行矩阵、第六节阶段一与第八节阶段三的说明，以及第十二节总表。
