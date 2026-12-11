# 变更总账

本文件一行一个变更，按变更编号升序排列，记变更编号、需求、当前状态、建立日期与 spec 目录。需求列取变更目录里 `requirement.md` 的标题，没有 `requirement.md` 的旧包取 `proposal.md` 的标题或类型；建立日期取变更目录的创建日期。状态只按目录里已有的文件推断，取值见下表，多份文件同时存在时取最靠后的一档。本表由项目经理维护，受理建包时登记一行，spec 产出后更新状态。

| 状态 | 判断依据 |
|---|---|
| 已建 | 目录里只有 `requirement.md` |
| 产品已写 | 有 `product.md` |
| 设计已写 | 有 `design.md` |
| 架构已写 | 有 `tech.md`、`frontend.md` 或 `backend.md` |
| 测试已写 | 有 `test.md` |
| 历史包 | 没有 `requirement.md`，按 `proposal.md`、`spec.md` 等旧结构存放，只登记不追状态 |

| 变更编号 | 需求 | 当前状态 | 建立日期 | spec 目录 |
|---|---|---|---|---|
| CHG-B1-001 | 核心闭环产品层补证（任务 → 文件 → 工作台） | 历史包 | 2026-11-22 | `specs/changes/CHG-B1-001/` |
| CHG-CONV-001 | 会话管理收口 | 历史包 | 2026-11-21 | `specs/changes/CHG-CONV-001/` |
| CHG-CONV-002 | 消息与渲染收口 | 历史包 | 2026-11-21 | `specs/changes/CHG-CONV-002/` |
| CHG-CONV-003 | 输入与发送收口 | 历史包 | 2026-11-21 | `specs/changes/CHG-CONV-003/` |
| CHG-CONV-004 | 多标签与同步收口 | 历史包 | 2026-11-21 | `specs/changes/CHG-CONV-004/` |
| CHG-CONV-005 | 未读与通知收口 | 历史包 | 2026-11-21 | `specs/changes/CHG-CONV-005/` |
| CHG-CONV-006 | 会话域收口 | 历史包 | 2026-11-21 | `specs/changes/CHG-CONV-006/` |
| CHG-CONV-007 | 会话内任务与编排 | 历史包 | 2026-11-23 | `specs/changes/CHG-CONV-007/` |
| CHG-FILE-101 | PRD-FILE-001 · 会话文件聚合与列表 | 产品已写 | 2026-12-10 | `specs/changes/CHG-FILE-101/` |
| CHG-FILE-102 | PRD-FILE-001 · 会话文件聚合与列表 | 产品已写 | 2026-12-10 | `specs/changes/CHG-FILE-102/` |
| CHG-FILE-104 | PRD-FILE-001 · 会话文件聚合与列表 | 产品已写 | 2026-12-10 | `specs/changes/CHG-FILE-104/` |
| CHG-FILE-105 | PRD-FILE-001 · 会话文件聚合与列表 | 产品已写 | 2026-12-10 | `specs/changes/CHG-FILE-105/` |
| CHG-FILE-106 | PRD-FILE-001 · 会话文件聚合与列表 | 产品已写 | 2026-12-11 | `specs/changes/CHG-FILE-106/` |
| CHG-FILE-107 | PRD-FILE-001 · 会话文件聚合与列表 | 产品已写 | 2026-12-11 | `specs/changes/CHG-FILE-107/` |
| CHG-FILE-108 | PRD-FILE-001 · 会话文件聚合与列表 | 产品已写 | 2026-12-11 | `specs/changes/CHG-FILE-108/` |
| CHG-FILE-109 | PRD-FILE-001 · 会话文件聚合与列表 | 产品已写 | 2026-12-11 | `specs/changes/CHG-FILE-109/` |
| CHG-FILE-110 | PRD-FILE-001 · 会话文件聚合与列表 | 产品已写 | 2026-12-11 | `specs/changes/CHG-FILE-110/` |
| CHG-FILE-111 | PRD-FILE-001 · 会话文件聚合与列表 | 产品已写 | 2026-12-11 | `specs/changes/CHG-FILE-111/` |
| CHG-FILE-112 | PRD-FILE-001 · 会话文件聚合与列表 | 产品已写 | 2026-12-11 | `specs/changes/CHG-FILE-112/` |
| CHG-FILE-113 | PRD-FILE-001 · 会话文件聚合与列表 | 产品已写 | 2026-12-11 | `specs/changes/CHG-FILE-113/` |
| CHG-FILE-114 | PRD-FILE-001 · 会话文件聚合与列表 | 产品已写 | 2026-12-11 | `specs/changes/CHG-FILE-114/` |
| CHG-FILE-115 | PRD-FILE-001 · 会话文件聚合与列表 | 产品已写 | 2026-12-11 | `specs/changes/CHG-FILE-115/` |
| CHG-FILE-116 | PRD-FILE-001 · 会话文件聚合与列表 | 产品已写 | 2026-12-11 | `specs/changes/CHG-FILE-116/` |
| CHG-FILE-117 | PRD-FILE-001 · 会话文件聚合与列表 | 产品已写 | 2026-12-11 | `specs/changes/CHG-FILE-117/` |
| CHG-FILE-118 | PRD-FILE-001 · 会话文件聚合与列表 | 产品已写 | 2026-12-11 | `specs/changes/CHG-FILE-118/` |
| CHG-FILE-119 | PRD-FILE-001 · 会话文件聚合与列表 | 产品已写 | 2026-12-11 | `specs/changes/CHG-FILE-119/` |
| CHG-FILE-120 | PRD-FILE-001 · 会话文件聚合与列表 | 产品已写 | 2026-12-11 | `specs/changes/CHG-FILE-120/` |
| CHG-FILE-121 | PRD-FILE-001 · 会话文件聚合与列表 | 产品已写 | 2026-12-11 | `specs/changes/CHG-FILE-121/` |
| CHG-FILE-122 | PRD-FILE-001 · 会话文件聚合与列表 | 产品已写 | 2026-12-11 | `specs/changes/CHG-FILE-122/` |
| CHG-FILE-123 | PRD-FILE-001 · 会话文件聚合与列表 | 产品已写 | 2026-12-11 | `specs/changes/CHG-FILE-123/` |
| CHG-FILE-124 | PRD-FILE-001 · 会话文件聚合与列表 | 产品已写 | 2026-12-11 | `specs/changes/CHG-FILE-124/` |
| CHG-FILE-125 | PRD-FILE-001 · 会话文件聚合与列表 | 产品已写 | 2026-12-11 | `specs/changes/CHG-FILE-125/` |
| CHG-FILE-126 | PRD-FILE-001 · 会话文件聚合与列表 | 产品已写 | 2026-12-11 | `specs/changes/CHG-FILE-126/` |
| CHG-FILE-127 | PRD-FILE-001 · 会话文件聚合与列表 | 产品已写 | 2026-12-11 | `specs/changes/CHG-FILE-127/` |
| CHG-FILE-128 | PRD-FILE-001 · 会话文件聚合与列表 | 产品已写 | 2026-12-11 | `specs/changes/CHG-FILE-128/` |
| CHG-FILE-129 | PRD-FILE-001 · 会话文件聚合与列表 | 产品已写 | 2026-12-11 | `specs/changes/CHG-FILE-129/` |
| CHG-FILE-130 | PRD-FILE-001 · 会话文件聚合与列表 | 产品已写 | 2026-12-11 | `specs/changes/CHG-FILE-130/` |
| CHG-FILE-131 | PRD-FILE-001 · 会话文件聚合与列表 | 产品已写 | 2026-12-11 | `specs/changes/CHG-FILE-131/` |
| CHG-FILE-132 | PRD-FILE-001 · 会话文件聚合与列表 | 产品已写 | 2026-12-11 | `specs/changes/CHG-FILE-132/` |
| CHG-FILE-133 | PRD-FILE-001 · 会话文件聚合与列表 | 产品已写 | 2026-12-11 | `specs/changes/CHG-FILE-133/` |
| CHG-FILE-134 | PRD-FILE-001 · 会话文件聚合与列表 | 产品已写 | 2026-12-11 | `specs/changes/CHG-FILE-134/` |
| CHG-FILE-135 | PRD-FILE-001 · 会话文件聚合与列表 | 产品已写 | 2026-12-11 | `specs/changes/CHG-FILE-135/` |
| CHG-FILE-136 | PRD-FILE-001 · 会话文件聚合与列表 | 产品已写 | 2026-12-11 | `specs/changes/CHG-FILE-136/` |
| CHG-FILE-137 | PRD-FILE-001 · 会话文件聚合与列表 | 产品已写 | 2026-12-11 | `specs/changes/CHG-FILE-137/` |
| CHG-FILE-138 | PRD-FILE-001 · 会话文件聚合与列表 | 产品已写 | 2026-12-11 | `specs/changes/CHG-FILE-138/` |
| CHG-FILE-139 | PRD-FILE-001 · 会话文件聚合与列表 | 产品已写 | 2026-12-11 | `specs/changes/CHG-FILE-139/` |
| CHG-FILE-140 | PRD-FILE-001 · 会话文件聚合与列表 | 产品已写 | 2026-12-11 | `specs/changes/CHG-FILE-140/` |
| CHG-FILE-141 | PRD-FILE-001 · 会话文件聚合与列表 | 产品已写 | 2026-12-11 | `specs/changes/CHG-FILE-141/` |
| CHG-FILE-142 | PRD-FILE-001 · 会话文件聚合与列表 | 产品已写 | 2026-12-11 | `specs/changes/CHG-FILE-142/` |
| CHG-FILE-143 | PRD-FILE-001 · 会话文件聚合与列表 | 产品已写 | 2026-12-11 | `specs/changes/CHG-FILE-143/` |
| CHG-FILE-144 | PRD-FILE-001 · 会话文件聚合与列表 | 产品已写 | 2026-12-11 | `specs/changes/CHG-FILE-144/` |
| CHG-FILE-145 | PRD-FILE-001 · 会话文件聚合与列表 | 设计已写 | 2026-12-11 | `specs/changes/CHG-FILE-145/` |
| CHG-FILE-146 | PRD-FILE-001 · 会话文件聚合与列表 | 设计已写 | 2026-12-11 | `specs/changes/CHG-FILE-146/` |
| CHG-FILE-147 | PRD-FILE-001 · 会话文件聚合与列表 | 设计已写 | 2026-12-11 | `specs/changes/CHG-FILE-147/` |
| CHG-FILE-148 | PRD-FILE-001 · 会话文件聚合与列表 | 设计已写 | 2026-12-11 | `specs/changes/CHG-FILE-148/` |
| CHG-FILE-149 | PRD-FILE-001 · 会话文件聚合与列表 | 设计已写 | 2026-12-11 | `specs/changes/CHG-FILE-149/` |
| CHG-FILE-150 | PRD-FILE-001 · 会话文件聚合与列表 | 设计已写 | 2026-12-11 | `specs/changes/CHG-FILE-150/` |
| CHG-FILE-151 | PRD-FILE-001 · 会话文件聚合与列表 | 设计已写 | 2026-12-11 | `specs/changes/CHG-FILE-151/` |
| CHG-FILE-152 | PRD-FILE-001 · 会话文件聚合与列表 | 设计已写 | 2026-12-11 | `specs/changes/CHG-FILE-152/` |
| CHG-FILE-153 | PRD-FILE-001 · 会话文件聚合与列表 | 设计已写 | 2026-12-11 | `specs/changes/CHG-FILE-153/` |
| CHG-FILE-154 | PRD-FILE-001 · 会话文件聚合与列表 | 设计已写 | 2026-12-11 | `specs/changes/CHG-FILE-154/` |
| CHG-FILE-155 | PRD-FILE-001 · 会话文件聚合与列表 | 设计已写 | 2026-12-11 | `specs/changes/CHG-FILE-155/` |
| CHG-FILE-156 | PRD-FILE-001 · 会话文件聚合与列表 | 设计已写 | 2026-12-11 | `specs/changes/CHG-FILE-156/` |
| CHG-FILE-157 | PRD-FILE-001 · 会话文件聚合与列表 | 设计已写 | 2026-12-11 | `specs/changes/CHG-FILE-157/` |
| CHG-FILE-158 | PRD-FILE-001 · 会话文件聚合与列表 | 设计已写 | 2026-12-11 | `specs/changes/CHG-FILE-158/` |
| CHG-FILE-159 | PRD-FILE-001 · 会话文件聚合与列表 | 设计已写 | 2026-12-11 | `specs/changes/CHG-FILE-159/` |
| CHG-FILE-160 | PRD-FILE-001 · 会话文件聚合与列表 | 设计已写 | 2026-12-11 | `specs/changes/CHG-FILE-160/` |
| CHG-FILE-161 | PRD-FILE-001 · 会话文件聚合与列表 | 设计已写 | 2026-12-11 | `specs/changes/CHG-FILE-161/` |
| CHG-FILE-162 | PRD-FILE-001 · 会话文件聚合与列表 | 设计已写 | 2026-12-11 | `specs/changes/CHG-FILE-162/` |
| CHG-FW-002 | 执行框架 v2 重构与旧版归档 | 历史包 | 2026-11-27 | `specs/changes/CHG-FW-002/` |
| CHG-LEGACY-P1-CONV | 历史能力归档（会话与消息） | 历史包 | 2026-11-20 | `specs/changes/CHG-LEGACY-P1-CONV/` |
| CHG-LEGACY-P2-TASK | 历史能力归档（任务与执行） | 历史包 | 2026-11-20 | `specs/changes/CHG-LEGACY-P2-TASK/` |
| CHG-LEGACY-P3-WORK | 历史能力归档（工作台与视图） | 历史包 | 2026-11-20 | `specs/changes/CHG-LEGACY-P3-WORK/` |
| CHG-LEGACY-P4-FILE | 历史能力归档（文件与交付物） | 历史包 | 2026-11-20 | `specs/changes/CHG-LEGACY-P4-FILE/` |
| CHG-LEGACY-P5-MEM | 历史能力归档（记忆系统） | 历史包 | 2026-11-20 | `specs/changes/CHG-LEGACY-P5-MEM/` |
| CHG-LEGACY-P6-TEAM | 历史能力归档（团队能力） | 历史包 | 2026-11-20 | `specs/changes/CHG-LEGACY-P6-TEAM/` |
| CHG-LEGACY-P7-SCHED | 历史能力归档（定时任务） | 历史包 | 2026-11-20 | `specs/changes/CHG-LEGACY-P7-SCHED/` |
| CHG-LEGACY-P8-SET | 历史能力归档（设置与系统） | 历史包 | 2026-11-20 | `specs/changes/CHG-LEGACY-P8-SET/` |
| CHG-LEGACY-P9-TOOL | 历史能力归档（工具与权限） | 历史包 | 2026-11-20 | `specs/changes/CHG-LEGACY-P9-TOOL/` |
| CHG-LEGACY-P10-METRIC | 历史能力归档（指标） | 历史包 | 2026-11-20 | `specs/changes/CHG-LEGACY-P10-METRIC/` |
| CHG-MOXIAN-V16 | 墨线框架 v1.6 冻结与发布 | 历史包 | 2026-11-25 | `specs/changes/CHG-MOXIAN-V16/` |
| CHG-SYS-001 | 规格门禁硬化 | 历史包 | 2026-11-21 | `specs/changes/CHG-SYS-001/` |
