# 准备测试轮次（prepare-round）

把前几轮靠手写材料完成的“搭臂 + 生成文档 + 起跑前校验”收成一条命令。脚本只做机械准备，不建会话、不起跑测试、不改臂内业务文件；正常模式在 `out` 下生成材料与 `PREP-REPORT.json`，`--check-only` 只读校验。

## 1 命令

```powershell
# 正常准备：从一个干净臂复制出 a、b 两个臂，生成文档并校验
node scripts/prepare-round.mjs `
  --config scripts/round.config.example.json `
  --source E:\dsh_home\workspaces\agent\.tmp\pilot10\arm `
  --out E:\dsh_home\workspaces\agent\.tmp\r6 `
  --arms a,b `
  --template E:\dsh_home\workspaces\agent\scripts\round-templates

# 对已有轮次目录做只读校验（p18 目前缺 CARD-TEMPLATE.md）
node scripts/prepare-round.mjs `
  --config scripts/round.config.p18-check.json `
  --check-only
```

本机 PATH 没有 `node` 时，把命令里的 `node` 换成 `E:\dsh_home\dsh-runtimes\dsh-primary-runtime\dependencies\node\bin\node.exe`。

参数：

| 参数 | 说明 |
|---|---|
| `--config <round.json>` | 必填，轮次配置；相对路径按当前工作目录解析，配置里的相对路径按配置文件所在目录解析。 |
| `--source <干净臂目录>` | 正常模式必填。传一个干净臂，脚本把它复制成 `out\arms\<臂>` 下的每个臂；不要传包含多个臂的父目录。 |
| `--out <轮次目录>` | 必填。正常模式要求目录不存在或为空；非空时拒绝覆盖，不删除已有内容。 |
| `--arms a,b,c` | 覆盖配置里的 `arms`，逗号分隔。 |
| `--template <模板目录>` | 覆盖配置里的 `templateDir`。 |
| `--check-only` | 只读校验，不复制、不生成、不写报告。 |

## 2 正常模式做了什么

1. 先读模板并渲染全部文档到内存。模板缺失、占位符没替换完、输出名重复都在这一步报错，此时还没有写任何文件。
2. 把 `--source` 复制成 `out\arms\<臂>`。复制时跳过 `specs\changes\CHG-FILE-001` 下的所有内容，复制完再建空目录，所以不需要删除任何文件。
3. 把每个臂的 `specs\INDEX.md` 重写成 129 字节纯表头。
4. 核对每个臂的文件数、字节数、INDEX 字节数与 CHG 目录是否为空；默认值 `1,258`、`31,799,712`、`129`，可在 `expected` 里改。
5. 写文档与 `out\PREP-REPORT.json`，再做一次起跑前路径扫描与条目/状态校验；有缺失时退出码 2，但报告已经落盘，方便直接看清单。

## 3 round.json 字段

| 字段 | 说明 |
|---|---|
| `roundId` | 轮次号，用于文件名与占位符。 |
| `title` | 轮次标题，写入运行说明与卡模板。 |
| `source` / `out` / `arms` | 与命令行参数同义；命令行优先。 |
| `armLabels` | 臂到显示名的映射，例如 `{"a":"A"}`。 |
| `templateDir` | 模板目录，默认取命令行 `--template`。 |
| `expected.files` / `expected.bytes` / `expected.indexBytes` | 每臂文件数、字节数、INDEX 字节数；默认 `1258` / `31799712` / `129`。 |
| `chgDir` / `indexFile` / `indexHeader` | 可选，默认 `specs/changes/CHG-FILE-001`、`specs/INDEX.md` 与 129 字节表头。 |
| `documents` | 要生成的文档列表，见下一节。省略时用脚本内置的六份。 |
| `placeholders` | 模板占位符的键值；键会转成大写，值里的 `{arm}`、`{armRoot}`、`{out}`、`{round}`、`{source}` 会按臂展开。 |
| `paths.materials` / `paths.inputs` | 起跑前必须存在的输入路径，支持 `{arm}`、`{armRoot}`、`{out}`。 |
| `paths.deferred` | 允许暂时不存在的输出路径，必须写精确路径，不要写目录前缀；这样模板里的路径写错时仍会被查出来。 |
| `scanDocs` | 要扫描的文档；相对路径按 `out` 解析。省略或空数组时，正常模式扫本次生成的文档，`--check-only` 扫 `out` 顶层的 `.md`。 |
| `scanExclude` | 扫描时按文件名后缀排除的文档，例如 `METRICS5.md`。 |
| `entryFiles` | 条目文件（派单卡）列表；文件不存在时记为 skipped，存在时校验条目数。 |
| `entryMarker` / `entryCount` | 条目标记正则与期望条数，默认 `^[-*]\\s*卡号[:：]` 与 `1`。 |
| `statusFiles` | 状态文件列表；文件不存在时记为 skipped。 |
| `statusFields` / `statusFieldCount` / `statusExactFive` | 状态字段、每个字段期望出现次数、是否要求字段行恰好等于字段数；默认五项各一次。 |

`documents` 的每一项：

| 字段 | 说明 |
|---|---|
| `key` | 文档键；模板里可用 `<KEY>_DOC` 引用它的输出路径。 |
| `template` | 模板文件名，相对 `templateDir`。 |
| `name` | 输出文件名，支持 `{round}`、`{arm}`。 |
| `scope` | `arm` 每臂生成一份，`round` 只生成一份（用第一个臂的上下文）。 |

默认六份文档是 `PACKET-{round}-{arm}.md`、`PM-COMMON-{round}-{arm}.md`、`PRODUCT-COMMON-{round}-{arm}.md`、`ROUND-{round}-{arm}.md`、`START-{round}-{arm}.md`、`CARD-TEMPLATE.md`，前五份每臂一套，卡模板共用。公共块要跨臂共用以保留前缀缓存时，把 `scope` 改成 `round` 并去掉 `name` 里的 `{arm}`。

## 4 模板与占位符

模板是普通 Markdown，占位符写作 `{{KEY}}`。脚本先按配置与臂计算上下文，再逐份替换；替换完仍出现 `{{...}}` 就报错并退出 1，不会写出半成品。卡模板里留给 PM 补的三处空位用下划线，不要写成 `{{...}}`，否则会被当成未替换占位符。

脚本计算的保留键：`ROUND_ID`、`ROUND_TITLE`、`ROUND`、`ARM`、`ARM_LABEL`、`ARM_ROOT`、`OUT`、`SOURCE`、`EXPECTED_FILES`、`EXPECTED_BYTES`、`INDEX_BYTES`、`PACKET_DOC`、`COMMON_PM_DOC`、`COMMON_PRODUCT_DOC`、`ROUND_DOC`、`START_DOC`、`CARD_TEMPLATE`。`CARD_PATH`、`STATUS_PATH`、`PRODUCT_PATH`、`SPEC_TEMPLATE` 由配置提供，未提供时按默认命名补。

## 5 退出码

| 退出码 | 含义 |
|---|---|
| `0` | 成功；`--check-only` 表示校验通过。 |
| `1` | 参数、配置、模板、占位符、源目录、输出目录非空或臂计数不一致。此时不写报告。 |
| `2` | 起跑前校验失败：有绝对路径不存在，或条目文件不是一条目，或状态文件不是五项。正常模式会先写报告再退出 2。 |

控制台只打一行结论，完整清单在 `out\PREP-REPORT.json`。报告含每臂文件数/字节、INDEX 字节、CHG 是否为空、`missingPaths`、条目/状态校验结果、扫描过的路径与最终 `result` / `exitCode`。路径校验同时覆盖生成文档里的绝对路径、`round.json` 里的绝对路径与 `paths.materials` / `paths.inputs`；`paths.deferred` 里的精确输出路径允许暂不存在。

## 6 用 p18 做一次 check-only

`scripts\round.config.p18-check.json` 已经把 p18 的材料、扫描文档、卡与状态文件配好：

```powershell
node scripts/prepare-round.mjs --config scripts/round.config.p18-check.json --check-only
```

当前预期是退出码 `2`，控制台只有一行：

```text
CHECK-FAIL round=R5 a=1261文件/31815258字节 缺失=2 项: E:\dsh_home\workspaces\agent\.tmp\p18\CARD-TEMPLATE.md; E:\dsh_home\sessions\--E-dsh-home-workspaces-agent--\；退出码 2
```

并列出两个真实缺失路径：

- `E:\dsh_home\workspaces\agent\.tmp\p18\CARD-TEMPLATE.md`：p18 准备时漏掉的卡模板；背景里 PM 读到空文件后自行 glob 找旧模板，就是这条路径没有可用内容。
- `E:\dsh_home\sessions\--E-dsh-home-workspaces-agent--\`：`ROUND5.md` 里把实际目录 `--E-dsh_home-workspaces-agent--` 写成了 `--E-dsh-home-workspaces-agent--`，脚本按字面校验时查出来。

`--check-only` 不写任何文件，所以不会改动 p18。它测到的是 p18 起跑后的 1,261 个文件、31,815,258 字节，比干净臂多出卡、状态与 `product.md` 三个文件；这是实际状态，不做纠偏。要验证干净臂计数，用正常模式从一个干净臂复制到新目录，脚本会在复制后核对 1,258 / 31,799,712。

## 7 边界

- 只支持单层臂名，不支持 `a/b` 这类带路径分隔符的臂名。
- 复制用 `fs.cpSync`，不跟随目录符号链接；文件符号链接按真实文件计数。
- 正常模式不删除任何文件；输出目录非空时直接拒绝。要重跑请换一个新的 `--out`，或把旧目录按工作区规则移到 `E:\dsh_home\trash\pending-delete\` 后再跑。
- `--check-only` 会先渲染模板做配置预检，仍然要求 `templateDir` 下的模板齐全；它只是不写文件。
