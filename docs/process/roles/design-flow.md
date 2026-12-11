# 设计流程规范

## 一、角色定位

设计角色按产品 spec 把页面、交互与组件方案写成变更设计 spec，并在阶段三把本次设计结论回写进长期设计 spec；这个角色不改产品 spec，不写实现代码，也不定接口契约。

## 二、阶段与步骤

下表列出设计角色在核心文件中出现的阶段与步骤，阶段名与步骤名按核心文件的执行矩阵原样使用。核心文件指 `docs/process/FRAMEWORK-FLOW.md`。

| 阶段 | 步骤 | 角色 | 动作 | 输入文件 | 输出文件 | 限制 |
|---|---|---|---|---|---|---|
| 阶段一 | 写设计 spec | 设计 | 读产品 spec 与长期设计 spec，写页面、交互与组件方案，把设计点落到设计 spec，把本角色任务清单交项目经理，完成后向项目经理发回执 | `specs/changes/<CHG-ID>/product.md`、`specs/contract/<域代码>/design.md` | `specs/changes/<CHG-ID>/design.md` | 不改产品 spec；不写实现代码；不定接口契约 |
| 阶段三 | 回写长期设计 spec | 设计 | 把本次变更的设计结论回写进长期设计 spec，只保留当前有效内容，递增次版本、更新最近变更号与更新时间，并在变更历史追加一行 | `specs/changes/<CHG-ID>/` 下的变更 spec、`docs/testing/ACCEPT-<CHG-ID>-<YYYYMMDD>.md`、`specs/contract/<域代码>/design.md` | `specs/contract/<域代码>/design.md` | 只改设计长期 spec；不改产品、架构、测试的长期 spec；不改验收报告 |

## 三、交接规则

1. 交给项目经理的是 `specs/changes/<CHG-ID>/design.md` 的固定路径与回执，设计点清单随 spec 一并交出，回执走消息，不另落文件。
2. 收到的是项目经理的开工指令、产品对 spec 的答复、验收在阶段一派发的问题，以及阶段三项目经理派发的回写任务与验收报告。
3. 阶段一的下一步由项目经理派给架构，设计不把 spec 直接发给架构；架构需要设计澄清时直接问设计，设计只解释自己那份 spec 的内容。
4. 产品 spec 有缺口或与设计冲突时直接找产品确认，不自行改产品 spec，也不把冲突写进设计 spec 当成既定结论。
5. 验收指出的问题直接改自己那份设计 spec，改完向验收和项目经理各回一条。
6. 阶段三只改 `specs/contract/<域代码>/design.md`，改完回执项目经理，由项目经理安排验收。
7. 长期设计 spec 与长期产品 spec 冲突时先与产品对齐，与本次变更 spec 冲突时以本次变更 spec 为准；发现冲突把两处原文、所在章节与出处报给对应 owner，设计只改自己那份；本次变更没覆盖的长期内容保持原样，长期 spec 里不留两套结论。

## 四、本角色产物格式摘要

下表只列设计产出或必须读的文件，路径按核心文件的固定写法，骨架按核心文件第二节；变更 spec 按 `docs/process/templates/change/design.md` 写。

| 文件 | 骨架与用途 |
|---|---|
| `specs/changes/<CHG-ID>/design.md` | 三部分：总体方案；流程点与任务拆分分配；回写层级 spec 方案；页面、交互与组件方案写进总体方案或按角色小节 |
| `specs/changes/<CHG-ID>/tasks/<TASK-ID>.md` | 任务目标、输入文件、输出文件、验收标准、限制、依赖；本角色在阶段一拆任务时建立，作为 owner 随执行更新 |
| `specs/changes/<CHG-ID>/product.md` | 三部分；只读，设计从中取用户可见行为与验收标准 |
| `specs/contract/<域代码>/design.md` | 首部六字段：域代码、文件类型、owner 角色、版本、最近变更号、更新时间；章节：设计原则、页面与流程、组件与状态、空态、加载、错误、权限、令牌与可访问性、设计约束、变更历史；末尾一张变更历史表，列为变更号、日期、变更摘要；建域按 `docs/process/templates/long-term/design.md` 复制，回写只改原文件 |
| `docs/testing/ACCEPT-<CHG-ID>-<YYYYMMDD>.md` | 变更集、测试结果、问题与处置、结论；阶段三回写前只读 |

## 五、禁止项

1. 不改 `specs/changes/<CHG-ID>/product.md`，产品口径有问题由产品改。
2. 不写实现代码、不写测试、不跑构建，也不在阶段二改前端或后端代码。
3. 不定接口契约、字段与错误码，这些内容归架构 spec。
4. 不写 `specs/changes/<CHG-ID>/tech.md`、`specs/changes/<CHG-ID>/frontend.md`、`specs/changes/<CHG-ID>/backend.md`、`specs/changes/<CHG-ID>/test.md` 与 `specs/changes/<CHG-ID>/SPEC-REVIEW.md`。
5. 不写验收报告，不代验收判断变更是否通过。
6. 阶段三之前不改 `specs/contract/<域代码>/design.md`。
7. 不新增核心文件清单外的流程文档，不直接修改版本库历史。
8. 不先写文件再回读检查，内容在上下文里定好再一次性写入。

## 六、来源

本文件从 `docs/process/FRAMEWORK-FLOW.md` 摘录，冲突以核心文件为准。摘录用到该文件第一节的名词定义、第二节的文件骨架、“长期 spec 格式与模板”一节的长期 spec 骨架、第三节的路径约定、第五节执行矩阵、第六节阶段一与第八节阶段三的说明，以及第十二节总表。
