# 司墨规格索引

> 状态：active。长期 spec、变更包与历史材料各归一处，入口见下。

## 长期 spec：五棵角色树

`specs/contract/` 下按角色分成 product、design、frontend、backend、test 五棵树，每棵按 F01 至 F10 分类存放该角色的长期结论。各角色只写自己的树，跨角色引用从 [`contract/INDEX.md`](contract/INDEX.md) 进入，验收后的结论回写到对应功能点。

## 变更包：`specs/changes/<CHG-ID>/`

新增、迭代和修复都先开变更包，产品、设计、前端、后端、测试各自写本角色的 spec 文件。项目经理维护 [`INDEX.md`](INDEX.md) 的变更总账，变更完成后把长期结论回写到五棵角色树。

## 历史材料：`specs/archive/`

2026-12-10 迁移前的旧布局整体放在 [`archive/pre-role-trees/`](archive/pre-role-trees/)，只读，不作为现行 spec。追溯历史结论时可以查，但新工作不引用、不修改。
