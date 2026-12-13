# RFC: 镜像构建的显式输入，容器的单一时钟

Status: proposed

[English](2026-12-13-explicit-image-inputs-one-container-clock.md) | 中文

细化[统一镜像](../../implemented/process/2026-06-06-single-multi-arch-image-with-caddy.zh.md)的实现机制；其决策——单一镜像、Caddy 作边缘——不变。

## 问题

`docker/Dockerfile` 编译后端、构建前端并组装运行时阶段，输入处于三种信任层级，无一被强制：

- **版本串默认了一个"构建种类"的词。** 二进制版本（`-X main.version`，由 `/api/v1/version` 上报，被每次部署检查比对）来自 `VERSION` 构建参数，默认值为 `dev`。`dev` 读起来像一张开发镜像，于是没人命名的镜像一眼看去像个正经构建。两个 compose 文件直接构建镜像且不传版本，这些镜像上报的就是这个词。
- **抓取的产物未校验。** s6-overlay 压缩包经 `curl`/`ADD` 到达后直接解包；Caddy 的发布二进制经管道流进 `tar`。上游为两者都发布校验和，一个都没用上。pnpm 经 corepack 到达，而 Node 从 v25 起不再分发 corepack。
- **镜像重新生成仓库已提交的产物。** `RUN go generate ./...` 在构建内重跑 Swagger、内嵌 CSS 与指标文档生成器。prek 钩子 `backend-generate-check` 已在每次提交与 CI 中运行同一命令，任何 diff 都判失败——镜像内的运行不构成检查；它静默修复漂移的树，于是镜像可能装进没有任何提交见过的产物。
- **容器自带一个时区。** `MARKPOST_TIMEZONE` 经初始化钩子里的软链设定容器 OS 时区；`[db].timezone`（[DSN 契约](../../../../specs/backend/dsn.zh.md)）设定应用时钟：进程 `time.Local`、Postgres 会话时区、GORM 的 `NowFunc`。两者之间没有连接；quick-start compose 根本不转发 `MARKPOST_TIMEZONE`，ansible compose 模板两者都不传，于是没有任何部署路径能把两半设为同一个非 UTC 时区。OS 时区不承担正确性——所有时间列都是 `timestamptz`，前端按浏览器时区渲染——它全部的作用只是 Caddy 与 s6 日志时间戳上的偏移。两者之下还藏着第三个环境源：DSN 自带 `timezone=` 时 `injectTimezone` 变成空操作，配置时区被静默旁路。

## 提案

- **没人提供版本时，版本串就说 `undefined`。** `docker/Dockerfile` 与 `mcp/Dockerfile` 的 `ARG VERSION` 默认值改为 `undefined`，其余无法命名版本的路径也说同一个词：`effectiveVersion()` 的最后兜底、`scripts/build_version.py` 对无提交仓库的兜底、`build.yml` 的兜底。构建依然不拒绝，任何调用方都不变——CI 传 git tag，`docker/build.py` 传其解析出的串，e2e 与本地验收 compose 继续不带 `build.args` 构建并上报 `undefined`。本地构建的 VCS 修订兜底（`dev-<revision>`）保留：它指向一个提交。无法命名自己版本的镜像用一个词说明这一点，读者不会把它误认成发布版或开发构建。
- **已提交的生成产物就是构建输入。** `go generate` 离开 Dockerfile。新鲜度只有一个归属：对生成产物漂移的提交判失败的 prek 门禁。镜像只编译已提交的树。已提交的 `backend/docs/swagger.json` 仍是 API 工具导入的来源。
- **构建不抓取任何未校验的东西。** Dockerfile 顶部的 `# syntax=docker/dockerfile:1` 启用 checksum 旗标。s6 noarch 压缩包移到 `ADD --checksum=sha256:<字面量>` 之后；arch 压缩包保留 `curl`，增加逐架构字面量并经 `sha256sum -c` 校验。字面量写在 Dockerfile 里，跳过它们的版本升级会让构建失败。Caddy 来自官方镜像——`COPY --from=caddy:<pin>-alpine /usr/bin/caddy /usr/bin/caddy`——以 registry 摘要完整性与逐平台解析取代下载；升级即改 tag。pnpm 同样来自 pnpm 官方镜像，tag 钉在 `packageManager` 的精确版本；corepack 从 `docker/Dockerfile` 与 `devops/frontend.Dockerfile` 一并离开。
- **一个时区，容器自身没有。** 删除 `MARKPOST_TIMEZONE`，随之删除初始化钩子对 `/etc/localtime` 与 `/etc/timezone` 的写入，以及运行时镜像的 `tzdata` 包：容器 OS 时区恒为 UTC——惰性默认值，不是输入。后端内嵌时区数据库（`import _ "time/tzdata"`），`time.LoadLocation` 不再依赖基础镜像的 `tzdata` 包。`[db].timezone` 是系统里唯一的时区，契约不变：Postgres 会话时区、`time.Local`、GORM 的 `NowFunc` 仍跟随它，ansible 仍只把 `db_timezone` 渲染进 `config.toml`。quick-start compose、README 表格与 `.env.example` 各删掉 `MARKPOST_TIMEZONE` 一行。Caddy 与 s6 的时间戳是带显式偏移的 UTC；应用日志仍在配置时区。启动时的 `timezone resolved` 日志行——进程时区、配置时区、会话时区——仍是漂移检查，也仍能抓到唯一能让三者不一致的配置：自带 `timezone=` 的 DSN。
- **初始化钩子随旋钮一起消失。** 时钟去掉之后，`cont-init.d/01-setup.sh` 只剩 `mkdir -p /app/data /app/data/logs`，而这已由镜像的 `RUN mkdir -p /app/data`、ansible 的 `app_dirs`、compose 的 bind mount 与 timberjack 自己的 `MkdirAll` 完成。`docker/s6/cont-init.d/` 消失，"服务可能在时钟软链与目录就绪之前启动"的竞态随之消失。`S6_KEEP_ENV=1` 保留——两个 longrun 读取 `MARKPOST_*` 配置靠的是它。投递尝试统计里一句把日分桶说成 UTC 的陈旧注释（分桶跟随会话时区）在同一变更中修正。

## 考虑过的替代方案

**把版本串改成必填输入。** go-build 阶段可以在编译前测试该变量，失败信息带上可直接重跑的 `--build-arg` 命令，每个调用方都声明一个串：CI 传 git tag，`docker/build.py` 传其解析出的值，e2e 与本地验收 compose 传同样不指向任何东西的固定串。拒绝换不来一个词带不来的信号——部署检查本就会在任何未命名镜像上失败——却给每次随手一跑的裸 `docker build` 加了负担。

**保留 `dev` 默认值。** `dev` 命名的是一种构建，于是没人命名的镜像读起来像开发镜像，而不是缺失的输入。`undefined` 说的是实际发生的事。

**把镜像内 `go generate` 留作防漂移保险。** 它不是保险：它从不因漂移失败，它修复漂移，恰好藏起门禁要暴露的东西。门禁才是诚实的机制；不带断言地复制它，加的是成本，减的是信号。

**`npm install -g corepack` 或 `npm install -g pnpm`。** 两者都把版本耦合留在 Node 镜像内，并给每次构建加一个全局安装步骤。pnpm 官方镜像把精确版本钉为 tag，自带 pnpm 官方 Docker 配方，构建期零安装。

**Caddy 静态二进制加发布校验和与 Sigstore 验签。** 上游有文档化的步骤，但流水线要背上一次下载、一步校验与要维护的验签工具链；官方镜像经由 registry 摘要提供同等完整性，且构建期零抓取。

**在部署层把两个时区接上。** 一个 ansible 变量（`db_timezone`）同时渲染进 `config.toml` 与 compose 环境，quick-start compose 转发 `MARKPOST_TIMEZONE`，两半在 ansible 部署的地方就对齐了。它什么都没删：两套机制都留着，多出第三个变量与一次双渲染，而不经 ansible 的每条路径——e2e、本地验收、手写 compose——仍带着两个互不联动的旋钮。它治的是不一致，不是第二个源。

**从同一配置派生边缘的时区。** 初始化钩子或 `caddy` 的 run 脚本可以读 `MARKPOST_DB__TIMEZONE`，或由一个 CLI 子命令打印解析后的时区供 `TZ` 使用，让边缘时间戳也落在配置时区。镜像因此要背上一座 shell 到配置的桥，而它的唯一产物是一条日志流上看起来本地的偏移。

**只钉会话时区，应用跑 UTC。** 去掉 `time.Local` 写入还能再少一个环境时区：`[db].timezone` 只触及 SQL 日分桶，每个 `time.Now()` 调用方、日志轮转时刻与 API 的偏移都是 UTC。这要改 `internal/infra/db.go` 钉的是什么、DSN 契约承诺什么、`db_test.go` 断言什么——那是另一份决策，不是镜像构建的决策。本 RFC 取属于镜像的那一半：容器没有时区。

**彻底去掉时区：全部 UTC。** 连 `[db].timezone` 一并删除只剩一个写死的时区，但它收回 DSN 契约已向部署承诺的本地时钟选项——日分桶在任何地方都按 UTC 午夜切。

**把初始化钩子迁成 s6 原生 oneshot。** 依赖边——`go` 与 `caddy` 依赖一个 `setup` oneshot——能在不动脚本内容的前提下关掉启动竞态。时钟旋钮去掉之后脚本已无事可做，于是这次迁移会为一个镜像、部署与日志器都已完成的 `mkdir` 保留一套初始化机制，其中一套还是兼容层。

## 验收标准

- 不带 `VERSION` 构建的镜像在 `/api/v1/version` 上报 `undefined`；CI 与 `docker/build.py` 的构建上报各自解析出的串；无提交的仓库烤进 `undefined`；没有任何调用方新增 `--build-arg`。
- 镜像构建期间不运行任何生成命令。
- 被篡改的校验字面量或 s6 发布 URL 使镜像构建失败。
- `[db].timezone = Asia/Shanghai` 时：`timezone resolved` 行报告进程、配置与会话同一时区；应用日志时间戳带 +08:00；Caddy 日志时间戳带 +00:00。
- 镜像不含 `tzdata` 包，也不含 `docker/s6/cont-init.d/`；容器启动时没有任何初始化脚本输出。
- ansible 部署把 `db_timezone` 渲染进 `config.toml`，且不向容器传任何时区变量；quick-start compose、README 表格与 `.env.example` 不再出现 `MARKPOST_TIMEZONE`。

## 风险

- `ADD --checksum` 校验的是 GitHub release 重定向之后落下的字节，并把 HTTP 错误报成摘要失配，瞬时 403 会以校验失败而非其本来面目出现。
- pnpm 镜像 tag 必须对 `packageManager` 的精确版本存在；一旦上游停止发布该版本，回退方案是显式的 `npm install -g pnpm@<version>` 步骤，重新引入本决策移除的安装。
- 运行时镜像不再携带时区数据库：将来进入镜像的二进制若调用 `time.LoadLocation` 而不内嵌 `time/tzdata`，将解析不到任何时区并退回 UTC。后端已内嵌；下一个加入镜像的二进制也必须如此。
- `[db].timezone` 非 UTC 的部署会在一个容器里读到两种偏移——应用日志在配置时区，Caddy 访问日志在 UTC。两者都显式且可比；代价是关联两条流时要做一次换算。
- 边缘时间戳不再能落到部署的本地时区：做这件事的旋钮被删了，仍设置 `MARKPOST_TIMEZONE` 的 quick-start `.env` 只剩一个惰性变量。回头路是在容器内从 `[db].timezone` 派生 `TZ`。
- 部署把 `[db].timezone` 切到非 UTC 时，应用日志、日志轮转时刻与日分桶同时偏移；跨越切换的日志会呈现边界。
- 镜像改动与 `build.yml` 的一行兜底属于先问的表面（Docker 镜像、CI workflow）；本 RFC 即所问。
