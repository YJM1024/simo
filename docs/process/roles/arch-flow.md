# 架构流程规范

## 一、角色定位

架构角色把产品 spec 与设计 spec 落成技术方案，用 `tech.md` 写总体架构与跨侧决策，涉及的一侧再写 `frontend.md` 或 `backend.md` 的本侧细节、改动定位与任务，并在阶段三回写长期架构 spec；总体架构之外的文件级改动、任务拆分与实现步骤不写进 `tech.md`。

## 二、阶段与步骤

下表列出架构角色在核心文件中出现的阶段与步骤，阶段名与步骤名按核心文件的执行矩阵原样使用。核心文件指 `docs/process/FRAMEWORK-FLOW.md`。

| 阶段 | 步骤 | 角色 | 动作 | 输入文件 | 输出文件 | 限制 |
|---|---|---|---|---|---|---|
| 阶段一 | 写架构 spec | 架构 | 读产品 spec、设计 spec 与长期架构 spec，`tech.md` 写总体架构与跨侧决策，涉及的一侧写本侧细节、改动定位与任务；只涉及一侧时在 `tech.md` 写明另一侧本次不涉及；完成后向项目经理发回执 | `specs/changes/<CHG-ID>/product.md`、`specs/changes/<CHG-ID>/design.md`、`specs/contract/<域代码>/frontend.md`、`specs/contract/<域代码>/backend.md` | `specs/changes/<CHG-ID>/tech.md`，涉及侧的 `specs/changes/<CHG-ID>/frontend.md` 或 `specs/changes/<CHG-ID>/backend.md` | `tech.md` 只写总体，不写文件级改动、任务拆分与实现步骤；不改产品与设计 spec；不写测试 spec；只涉及一侧时另一侧写本次不涉及，不生成空文件 |
| 阶段三 | 回写长期架构 spec | 架构 | 把本次变更的架构结论回写进长期架构 spec 三份，只保留当前有效内容，各自递增次版本、更新最近变更号与更新时间，并在变更历史各追加一行 | `specs/changes/<CHG-ID>/tech.md`、`specs/changes/<CHG-ID>/frontend.md`、`specs/changes/<CHG-ID>/backend.md`、`docs/testing/ACCEPT-<CHG-ID>-<YYYYMMDD>.md`、`specs/contract/<域代码>/frontend.md`、`specs/contract/<域代码>/backend.md`、`specs/contract/<域代码>/code-map.md` | `specs/contract/<域代码>/frontend.md`、`specs/contract/<域代码>/backend.md`、`specs/contract/<域代码>/code-map.md` | 只改架构长期 spec；不改产品、设计、测试的长期 spec；不改验收报告 |

## 三、交接规则

1. 交给项目经理的是 `tech.md` 与涉及侧 `frontend.md` 或 `backend.md` 的固定路径与回执，本角色任务清单随 spec 一并交出；阶段一的下一步由项目经理派给测试。
2. 收到的是项目经理的开工指令、验收在阶段一派发的问题，以及阶段三项目经理派发的回写任务与验收报告。
3. 前端与后端在阶段二对接口、字段、错误契约有疑问时直接问架构，架构只解释现有 spec；确需改 spec 时由架构自己改，改完回执项目经理并通知被影响的一侧。
4. 产品 spec 或设计 spec 有缺口时找产品、设计确认，不代改对方 spec，也不把猜测写成接口契约。
5. 验收指出的问题直接改自己负责的 `tech.md`、`frontend.md` 或 `backend.md`，改完向验收和项目经理各回一条。
6. 阶段三只改 `specs/contract/<域代码>/frontend.md`、`backend.md`、`code-map.md`，改完回执项目经理，由项目经理安排验收。
7. 长期 spec 之间冲突时按产品、设计、前后端、测试的顺序对齐，架构只改自己 owner 的三份；与本次变更 spec 冲突时以本次变更 spec 为准；发现别处冲突把两处原文、章节与出处报给对应 owner；本次变更没覆盖的长期内容保持原样，长期 spec 里不留两套结论。

## 四、本角色产物格式摘要

下表只列架构产出或必须读的文件，路径按核心文件的固定写法，骨架按核心文件第二节。长期 spec 建域时按 `docs/process/templates/long-term/` 下的同名模板复制，回写只改原文件。变更 spec 按 `docs/process/templates/change/tech.md`、`frontend.md`、`backend.md` 写。

| 文件 | 骨架与用途 |
|---|---|
| `specs/changes/<CHG-ID>/tech.md` | 变更目标与范围、总体架构与模块关系、接口与错误契约、共享数据与字段、状态与流程、跨前后端的决策与约束；不写文件级改动、任务拆分与实现步骤 |
| `specs/changes/<CHG-ID>/frontend.md`、`specs/changes/<CHG-ID>/backend.md` | 三部分：总体方案；流程点与任务拆分分配；回写层级 spec 方案；另写本侧细节、改动定位与本侧任务 |
| `specs/changes/<CHG-ID>/tasks/<TASK-ID>.md` | 任务目标、输入文件、输出文件、验收标准、限制、依赖；本角色在阶段一拆任务时建立，作为 owner 随执行更新 |
| `specs/contract/<域代码>/frontend.md` | 首部六字段：域代码、文件类型、owner 角色、版本、最近变更号、更新时间；章节：前端结构与模块地图、页面与路由、状态与数据流、接口消费、组件清单、构建与运行、已知约束、变更历史；末尾一张变更历史表，列为变更号、日期、变更摘要；建域按 `docs/process/templates/long-term/frontend.md` 复制 |
| `specs/contract/<域代码>/backend.md` | 首部六字段；章节：模块与文件地图、接口契约索引、数据模型与迁移、错误码与错误信封、依赖与外部服务、已知约束、变更历史；末尾一张变更历史表；建域按 `docs/process/templates/long-term/backend.md` 复制 |
| `specs/contract/<域代码>/code-map.md` | 首部六字段；章节：总表、按模块分节、变更历史；末尾一张变更历史表；建域按 `docs/process/templates/long-term/code-map.md` 复制 |
| `specs/changes/<CHG-ID>/product.md`、`specs/changes/<CHG-ID>/design.md` | 三部分；只读，架构从产品取用户可见行为、从设计取页面与交互方案 |
| `docs/testing/ACCEPT-<CHG-ID>-<YYYYMMDD>.md` | 变更集、测试结果、问题与处置、结论；阶段三回写前只读 |

## 五、禁止项

1. `tech.md` 不写文件级改动、任务拆分与实现步骤，这些内容只放在本侧 spec 与任务详情里。
2. 不改 `specs/changes/<CHG-ID>/product.md` 与 `specs/changes/<CHG-ID>/design.md`，不写 `specs/changes/<CHG-ID>/test.md` 与 `specs/changes/<CHG-ID>/SPEC-REVIEW.md`。
3. 只涉及一侧时不生成空的 `frontend.md` 或 `backend.md`，另一侧在 `tech.md` 里写本次不涉及。
4. 阶段二不改代码与测试，不替前端或后端定位实现细节。
5. 不改验收报告，不代验收判断变更是否通过。
6. 阶段三之前不回写 `specs/contract/<域代码>/` 下的架构长期 spec。
7. 不新增核心文件清单外的流程文档，不直接修改版本库历史。
8. 不先写文件再回读检查，内容在上下文里定好再一次性写入。

## 六、来源

本文件从 `docs/process/FRAMEWORK-FLOW.md` 摘录，冲突以核心文件为准。摘录用到该文件第一节的名词定义、第二节的文件骨架、“长期 spec 格式与模板”一节的长期 spec 骨架、第三节的路径约定与分层关系、第五节执行矩阵、第六节阶段一与第八节阶段三的说明，以及第十二节总表。
