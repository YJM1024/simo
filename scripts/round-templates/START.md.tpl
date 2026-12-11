# 起跑清单 · {{ROUND_ID}} · 臂 {{ARM}}

本文件只列起跑顺序、每步发什么、等什么信号，规则以 `{{ROUND_DOC}}` 为准。写好后不执行，等用户下令再起跑。

## 0 起跑前确认

- [ ] 两个会话都还没建；臂根 `{{ARM_ROOT}}` 下没有本轮产生的卡文件、状态文件与 `product.md`。
- [ ] 五份材料在位：`{{COMMON_PM_DOC}}`、`{{COMMON_PRODUCT_DOC}}`、`{{CARD_TEMPLATE}}`、`{{PACKET_DOC}}`、`{{ROUND_DOC}}`。
- [ ] 臂根是 `{{ARM_ROOT}}`，搭臂后核对为 {{EXPECTED_FILES}} 个文件、{{EXPECTED_BYTES}} 字节、`{{ARM_ROOT}}\specs\INDEX.md` {{INDEX_BYTES}} 字节、CHG 目录为空。开跑前不改臂内任何文件。
- [ ] 卡路径 `{{CARD_PATH}}`，状态路径 `{{STATUS_PATH}}`。
- [ ] 所有会话 cwd 用臂根，不用轮次目录；建会话时一次设好，中途不切换。

## 1 固定参数

| 项 | 值 |
|---|---|
| 臂根 / cwd | `{{ARM_ROOT}}` |
| 输入包 | `{{PACKET_DOC}}` |
| 卡 | `{{CARD_PATH}}` |
| 状态文件 | `{{STATUS_PATH}}` |
| 产物 | `{{PRODUCT_PATH}}` |
| 模板 | `{{SPEC_TEMPLATE}}` |
| PM 会话 | 预算 {{REQUEST_BUDGET_PM}}，{{REASONING_LEVEL}} |
| 产品会话 | 预算 {{REQUEST_BUDGET_PRODUCT}}，{{REASONING_LEVEL}} |
| 卡怎么到产品 | 不经过 PM 消息；Lead 把卡路径写进产品首条提示词 |
| PM 消息 | 0 条 |

## 2 起跑步骤

1. 建 PM 会话，cwd 设为臂根。提示词由 `{{COMMON_PM_DOC}}` 原文加任务段组成。任务段写：角色卡 `{{ROLE_PM}}`、运行说明 `{{ROUND_DOC}}`、卡模板 `{{CARD_TEMPLATE}}`；臂根 `{{ARM_ROOT}}`；卡写成文件 `{{CARD_PATH}}`；状态文件 `{{STATUS_PATH}}`；请求预算 {{REQUEST_BUDGET_PM}}；写卡后结束、不给产品发消息、不催办、不轮询；卡稿十五项只留卡号、owner、开工时刻三处空位；PM 回执六行。
2. 给 PM 发 `start`。PM 补三处空位，把卡一次写成文件，然后结束本回合，不发任何消息。这一步的完成信号是卡文件存在且非空，不按消息等。
3. 卡文件出现后建产品会话，cwd 设为臂根。提示词由 `{{COMMON_PRODUCT_DOC}}` 原文加任务段组成。任务段写：卡路径 `{{CARD_PATH}}`；角色卡 `{{ROLE_PRODUCT}}`；运行说明 `{{ROUND_DOC}}`；输入包 `{{PACKET_DOC}}`；模板 `{{SPEC_TEMPLATE}}`；产物 `{{PRODUCT_PATH}}`；请求预算 {{REQUEST_BUDGET_PRODUCT}}；第一个回合把五份材料用并行 read 一次读完；不写计划、不复述材料、不解释步骤；一次 write 写完，不用骨架加分段 edit，写后不打开、不查大小；质量核对写前完成；回执六行发 Lead。
4. 产品会话建好即执行，首条提示词里已经带卡路径。不另发 `start`，不发「卡在这里」的通知，不等 PM 说明，也不发第二张卡。产品开始后只等它的六行回执。
5. 产品回执到达后，Lead 把回执原文与产物路径一并发给 PM。PM 此前处于空闲，这条转发是它写状态的唯一触发；Lead 不改写、不摘要、不替 PM 判断质量。
6. PM 收到转发后记结束时刻，把五项状态一次写入 `{{STATUS_PATH}}`，交六行回执。状态文件只写一次，写后不打开。

## 3 信号与停手

- 起跑信号只有两个：PM 卡文件存在，产品回执到达。PM 说「已写完」不算，产品说「读完了」不算。
- 卡文件 10 分钟内没有出现，或产品 10 分钟内没有发出第一个请求，停手并记卡点：卡在哪一步、已经试过什么、需要谁解除什么条件。
- 同一验证连续两次取不到证据，记「未验证」并停止重试；不原地等待，不反复催办。
