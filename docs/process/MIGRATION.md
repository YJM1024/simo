# DSH 工作区迁移说明

DSH（DeepSeek Harness）是当前使用的智能体工作台，工作区文件、会话记录与全局配置分开存放。本说明覆盖把这套工作区迁到另一台电脑的操作，适用于工作区路径发生变化的情况，例如从 `E:\dsh_home\workspaces\agent` 迁到 `D:\work\agent`，或迁到 macOS、Linux 的目录。路径保持不变的迁移同样适用，可以跳过第 3 节。

## 1. 适用场景

- 换电脑，工作区所在盘符或目录变化。
- 换操作系统，路径分隔符与大小写规则变化。
- 同一台机器重装 DSH，或改变 DSH 安装位置。

判断是否需要处理第 3 节，只看工作区绝对路径是否改变；路径改变就必须按第 3 节重建会话目录对应关系。迁移完成后旧机器的工作区先保留，确认新机器可正常开工再清理。

## 2. 迁移包里带什么

- 仓库：在仓库根执行 `git bundle create simo.bundle --all`，或在新机器执行 `git clone git@github.com:YJM1024/simo.git`。远端当前是 SSH 地址，网络受限时改用 HTTPS。
- bundle 只包含已提交内容。当前仓库存在未提交改动，打包前先确认是否需要提交，或把工作树单独压缩带走；未提交改动不在 bundle 里。
- `E:\dsh_home\sessions\--E-dsh_home-workspaces-agent--` 下的会话目录整份带上；本次工作涉及的三个会话都要在包内，主会话与派生子会话不能只拷一个。
- 工作区 `.tmp` 里被交接或变更包引用的证据目录，例如 `.tmp\final-review`、`.tmp\fw-norms`、`.tmp\fw-pilot`、`.tmp\p2-status`；其余临时目录不必带。
- `HANDOFF.md`，以及需要继续使用的变更包与 `docs` 下的流程文件。
- 密钥与本地配置单独转移：`backend\config.local.json`、`E:\dsh_home\.credentials.yaml` 与各处 `.secrets` 目录不进仓库和 bundle，用安全通道拷贝。

不带这些内容：`node_modules`、`frontend\dist`、`backend` 下的 `*.exe` 与运行日志、`.trash`、`.pnpm-store`。它们要么能在新机器重建，要么属于本机临时状态。

迁移包在新机器解压后，先核对仓库目录、会话目录与证据目录都在，再开始安装依赖。

## 3. 路径变化的后果与处理

DSH 的会话目录按工作区路径编码命名，当前目录名是 `--E-dsh_home-workspaces-agent--`，对应 `E:\dsh_home\workspaces\agent`。新机器路径不同，编码名随之不同，旧会话不会自动出现在新工作区。会话文件里记录的绝对路径，包括工作区文件、`.tmp` 证据路径和工具调用目标，仍指向旧位置，打开后可能报错或指向不存在的文件。

处理步骤：

1. 在新机器安装 DSH，用新路径建一个空工作区并打开一次，确认 DSH 能正常启动，能新建会话。
2. 到 DSH 的会话根目录查看这次打开后生成的目录名。当前机器的会话根是 `E:\dsh_home\sessions`，新机器的位置按安装方式确认。
3. 关闭 DSH，备份旧会话目录，再把它复制到新目录名下，或重命名并保留一份副本。目录名必须与新工作区生成的编码完全一致，目录内部的文件名不要改。
4. 重新打开 DSH，检查旧会话是否出现在新工作区、消息是否可读。目录名对不上或会话仍不出现时，以 `HANDOFF.md` 和仓库为准重新开工，不手工修改会话文件内容。

工作区列表与最近打开记录可能仍指向旧路径，按新机器的界面重新添加工作区。新机器上先不要手工创建会话编码目录，等 DSH 自己生成后再对应，避免目录名与实际编码规则不一致。同一路径迁移跳过本节，其余章节照做。

## 4. 环境还原

当前版本基线是 Node 24.21.0、pnpm 11.28.5、Go 1.27.3，新机器按这三个版本安装。安装完成后用 `node --version`、`pnpm --version`、`go version` 逐项核对。

- Go 可以使用仓库自带的 `toolchain\go`，当前为 go1.27.3 windows/amd64；该目录被 `.gitignore` 排除，不在 clone 与 bundle 里，需要单独拷贝，或在 macOS、Linux 安装同版本 Go。
- 在 `frontend` 目录执行 `pnpm install`。仓库根当前没有 `package.json`，根目录不需要安装；迁移后的仓库根若存在依赖清单，再执行一次。`frontend\pnpm-lock.yaml` 随仓库带上，安装按锁文件还原版本，不要删除或重写。
- `node_modules` 不进仓库，安装后重新生成；`frontend\dist` 也不带，由构建生成。
- pnpm 命令无法直接执行时，改用 `pnpm.cmd`，或用 node 调用 pnpm 入口，具体路径按新机器实际情况确认。

## 5. 验证命令与期望结果

以下命令分别在 `backend` 与 `frontend` 目录执行。Windows 使用仓库自带的 `..\toolchain\go.ps1`，macOS 与 Linux 使用系统安装的 `go`。

- `..\toolchain\go.ps1 build ./...`（macOS、Linux 用 `go build ./...`），退出码 0。
- `..\toolchain\go.ps1 vet ./...`（macOS、Linux 用 `go vet ./...`），退出码 0。
- `tsc --noEmit`，退出码 0；在 `frontend` 下可执行 `pnpm exec tsc --noEmit`。
- `node build.mjs`，退出码 0，并生成 `frontend\dist`。

在宿主沙箱里跑 `node build.mjs`，若沙箱禁止管道子进程，会报 EPERM。这是执行环境限制，换普通终端重跑，不改代码。四条命令全部退出 0 后再做健康检查，失败项先修再继续。

健康检查分前后端各一次，两步都做。

- 后端：在 `backend` 下先执行 `..\toolchain\go.ps1 build -o simo.exe ./cmd/simo`，设置 `SIMO_HOME` 后运行 `.\simo.exe serve -addr 127.0.0.1:8787 -model mock`，访问 `http://127.0.0.1:8787/api/health` 应返回 200。
- 前端：在 `frontend` 下设置 `$env:SIMO_API='http://127.0.0.1:8787'` 后运行 `node dev-server.mjs`，访问 `http://127.0.0.1:8898/` 应返回 200。dev-server 默认代理 8877，后端在 8787 时必须显式设置。

端口被占用时换端口，健康检查地址随之调整。

## 6. 会话与任务状态怎么接

- 先读 `HANDOFF.md` 的「当前状态」与「待办」两节，确认接手点与下一步。
- 任务规则读 `docs/process/FLOW-POINTS.md`，owner 映射在第 3 节，文件位置在第 5 节。
- 实际任务数据在每个变更包的 `specs/changes/<CHG-ID>/flow-points.md`，迁移后逐份核对文件存在、行数与状态。
- `E:\dsh_home` 可以整体拷到新机器的同一盘符位置，全局配置、插件、技能与会话一起保留；工作区路径仍然改变，第 3 节照做。盘符或安装位置不同时，配置里的路径按新机器实际情况调整。
- 会话只是记录，开工依据是仓库文件与 `HANDOFF.md`；会话缺失不阻塞重新开工。

## 7. 常见失败

- 会话打不开或列表为空：路径编码不匹配，按第 3 节重建目录名并保留备份，不直接编辑会话文件。
- 前端起不来或页面 404：`frontend\dist` 不存在或未更新。先执行 `node build.mjs`，再用 `node dev-server.mjs` 启动。
- 改了前端源码但页面不变：dev-server 只读取 `dist`，重新执行 `node build.mjs` 后再刷新页面。
- `pnpm install` 网络失败：换镜像源，或使用从旧机器拷贝的 pnpm store 离线安装；镜像地址与离线参数按 pnpm 版本文档和新机器网络确认。
- git 走代理被拦：远端当前是 SSH 地址，代理对 GitHub 返回 403 时改用 HTTPS 加 token，或走平台提供的 Git 接口；token 现场提供，不写进仓库。
- 后端健康检查失败：端口被占用、`SIMO_HOME` 仍指向旧路径、`config.local.json` 缺失。逐项核对启动日志与监听端口。

## 8. 迁移后自检清单

- [ ] `git rev-parse HEAD` 与迁移包记录的提交号一致，工作树没有意外改动。
- [ ] `frontend` 的 `pnpm install` 已完成；仓库根存在依赖清单时也已安装。
- [ ] `go build ./...` 退出码 0。
- [ ] `go vet ./...` 退出码 0。
- [ ] `tsc --noEmit` 退出码 0。
- [ ] `node build.mjs` 退出码 0，`frontend\dist` 已生成。
- [ ] 后端 `/api/health` 与前端首页各返回 200。
- [ ] `HANDOFF.md` 当前状态与待办已读，下一步任务已确认，相关 `flow-points.md` 已核对。
