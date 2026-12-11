# 旧布局长期 spec 归档（pre-role-trees）

这里是 2026-12-10 角色树迁移之前使用的长期 spec 与过程材料。迁入的目录保留了搬进来之前的名字和内部结构，包括按 P1 至 P10 组织的产品与测试两套角色 spec，只保留 P1-CONV 的设计、前端、后端三套角色 spec，`contract-CONV` 与 `contract-FILE` 两份旧契约材料，`features`、`speckit`、`templates` 三个过程目录，十个 FE 前端变更目录和五个 COMP 组件目录。这些文件的时间跨度为 2026-11-12 至 2026-11-29。

留档的原因是迁移只改变存放位置，不重写正文。旧材料里有当时的 PRD、验收记录、变更过程和测试证据，后续追溯某条结论的来源时还要靠它们，所以整体搬进归档目录，没有删除文件，也没有改动内容。

2026-12-10 起，长期 spec 改为按角色分树存放，分别是 `specs/contract/product/`、`specs/contract/design/`、`specs/contract/frontend/`、`specs/contract/backend/`、`specs/contract/test/`，每棵树按 F01 至 F10 分类。新工作、验收和引用都以这五棵树为准，旧的五套角色目录不再接续维护。

过程材料也有了新的归属：新增与迭代走 `specs/changes/<CHG-ID>/` 变更包，模板和流程文档由现行流程维护，FE 与 COMP 目录不再新增。归档里的旧变更目录只作为历史快照，不参与当前索引和门禁。

这是历史材料，只读，不作为现行 spec；现行 spec 在 `specs\contract\` 五棵树下。以后只有在追溯历史结论、核对旧验收记录或解释迁移差异时才查阅这里，查阅时按原样引用，不修改文件，也不把这里的路径写进新的 spec 或计划。
