# RFC: 镜像构建的显式输入，容器的单一时钟

Status: implemented

[English](2026-12-13-explicit-image-inputs-one-container-clock.md) | 中文

细化[统一镜像](2026-06-06-single-multi-arch-image-with-caddy.zh.md)的实现机制；其决策——单一镜像、Caddy 作边缘——不变。

## 问题

`docker/Dockerfile` 曾编译后端、构建前端并组装运行时阶段，输入处于三种信任层级，无一被强制：

- **版本串曾默认了一个"构建种类"的词。** 二进制版本（`-X main.version`，由 `/api/v1/version` 上报，被每次部署检查比对）来自 `VERSION` 构建参数，其默认值为 `dev`。`dev` 读起来像一张开发镜像，于是没人命名的镜像一眼看去像个正经构建。两个 compose 文件直接构建镜像且不传版本，这些镜像上报的就是这个词。
- **抓取的产物未经校验。** s6-overlay 压缩包经 `curl`/`ADD` 到达后直接解包；Caddy 的发布二进制经管道流进 `tar`。上游为两者都发布校验和，一个都没用上。pnpm 经 corepack 到达，而 Node 从 v25 起不再分发 corepack。
- **镜像曾重新生成仓库已提交的产物。** `RUN go generate ./...` 在构建内重跑各生成器，而 prek 钩子 `backend-generate-check` 已在每次提交与 CI 中运行同一命令，任何 diff 都判失败。镜像内的运行不构成检查：它静默修复漂移的树，于是镜像可能装进没有任何提交见过的产物。指标文档生成器落到 `backend/tools/` 之后——那是 `.dockerignore` 挡在上下文之外的路径——这次运行直接让构建失败（`stat /app/tools/metricsdoc: directory not found`）。
- **容器曾自带一个时区。** `MARKPOST_TIMEZONE` 经初始化钩子里的软链设定容器 OS 时区；`[db].timezone`（[DSN 契约](../../../../specs/backend/dsn.zh.md)）设定应用时钟：进程 `time.Local`、Postgres 会话时区、GORM 的 `NowFunc`。两者之间没有连接；quick-start compose 从不转发 `MARKPOST_TIMEZONE`，ansible compose 模板两者都不传，于是没有任何部署路径能把两半设为同一个非 UTC 时区。OS 时区不承担正确性——所有时间列都是 `timestamptz`，前端按浏览器时区渲染——它全部的作用只是 Caddy 与 s6 日志时间戳上的偏移。两者之下还藏着第三个环境源：DSN 自带 `timezone=` 时 `injectTimezone` 变成空操作，配置时区被静默旁路。

## 决策

### 没人命名版本时只用一个词

`docker/Dockerfile` 与 `mcp/Dockerfile` 的 `ARG VERSION` 默认值为 `undefined`，其余所有无法命名版本的路径也说同一个词：后端 `effectiveVersion()` 的最后兜底、cli 与 MCP server 的 `version` 源码默认值、MCP server 配置为空时的默认值，以及 `build.yml` 与 `cli/Makefile` 的兜底。CI 传 git tag；e2e 套件经 dagger 构建镜像不传任何 build arg，本地验收 compose 不带 `build.args` 构建——两者都上报 `undefined`。`docker/build.py` 不会走到这个词：它用 `git describe --tags --always` 解析版本，无法命名的 checkout 直接拒绝构建（[MRFC 2026-12-13-clean-tree-version-strings](../simplification/2026-12-13-clean-tree-version-strings.zh.md)）。本地构建的 VCS 修订兜底（`dev-<revision>`）保留：它指向一个提交。无法命名自己版本的镜像用一个词说明这一点，读者不会把它误认成发布版或开发构建。

### 已提交的生成产物就是构建输入

Dockerfile 中不运行任何生成命令。新鲜度只有一个归属：prek 门禁 `backend-generate-check`，对生成产物漂移的提交判失败。镜像只编译已提交的树，已提交的 `backend/docs/swagger.json` 仍是 API 工具导入的来源。

### 构建不抓取任何未校验的东西

Dockerfile 顶部的 `# syntax=docker/dockerfile:1` 启用 checksum 旗标。s6 noarch 压缩包置于 `ADD --checksum=sha256:<字面量>` 之后；arch 压缩包用 `curl` 抓取，并经 `sha256sum -c` 对照逐架构字面量校验。字面量是上游为该发布版本公布的校验和，写在 Dockerfile 里，跳过它们的版本升级会让构建失败。

Caddy 来自其官方镜像。全局 `ARG CADDY_VERSION` 指明 tag，`caddy` 阶段为 `FROM caddy:${CADDY_VERSION}-alpine`，运行时阶段从该阶段复制 `/usr/bin/caddy`——用具名阶段，是因为 BuildKit 不在 `COPY --from` 中展开变量。官方镜像经由 registry 摘要提供完整性并逐平台解析，升级即改 tag。

pnpm 是唯一不取自其官方镜像的输入；这是提案的修正之处。提案把 `ghcr.io/pnpm/pnpm` 钉在 `packageManager` 的精确版本，但该镜像从 pnpm 12.15 起才发布 Alpine 变体，其 `11.0.8` tag 是基于 Debian、链接到 glibc 的独立可执行文件，`node:24-alpine3.21` 构建阶段无法运行。落地的是提案为 tag 不可用情形所指的兜底：在 `docker/Dockerfile` 与 `devops/frontend.Dockerfile` 中 `npm install -g pnpm@<版本>`，版本号在构建期从已提交的 `frontend/package.json` 读取，两者不会漂移。corepack 在两个文件中都不复存在。

### 一个时区，容器自身没有

`MARKPOST_TIMEZONE` 已删除，随之删除初始化钩子对 `/etc/localtime` 与 `/etc/timezone` 的写入，以及运行时镜像的 `tzdata` 包：容器 OS 时区恒为 UTC——惰性默认值，不是输入。后端内嵌时区数据库（`internal/infra/db.go` 中的 `import _ "time/tzdata"`），`time.LoadLocation` 不依赖基础镜像的 `tzdata` 包。

`[db].timezone` 是系统里唯一的时区，契约不变：Postgres 会话时区、`time.Local`、GORM 的 `NowFunc` 跟随它，ansible 只把 `db_timezone` 渲染进 `config.toml`，别无他处。README 表格与 `.env.example` 不含 `MARKPOST_TIMEZONE` 行。Caddy 的时间戳是容器的 UTC——其 console 格式不打印偏移量——应用日志则仍在配置时区。启动时的 `timezone resolved` 日志行——进程时区、配置时区、会话时区——仍是漂移检查，也仍能抓到唯一能让三者不一致的配置：自带 `timezone=` 的 DSN。

### 初始化钩子随旋钮一起消失

`docker/s6/cont-init.d/` 不复存在。时钟去掉之后，`01-setup.sh` 只剩 `mkdir -p /app/data /app/data/logs`，而这已由镜像的 `RUN mkdir -p /app/data`、ansible 的 `app_dirs`、compose 的 bind mount 与 timberjack 自己的 `MkdirAll` 完成。钩子消失，"服务可能在时钟软链与目录就绪之前启动"的竞态随之消失。`S6_KEEP_ENV=1` 保留：两个 longrun 读取 `MARKPOST_*` 配置靠的是它。投递尝试统计的注释写明日分桶在会话时区的午夜切分，这正是 `DATE(created_at)` 的计算方式。

## 验证

[`TestVersionFrom`](../../../../backend/cmd/server/main_test.go) 钉住后端的解析顺序——注入的串，其次短 VCS 修订，最后 `undefined`。在 `internal/infra` 中，`TestNew_PinsSessionTimezoneAndNowFunc` 经生产路径以非 UTC 时区打开连接池，`TestNew_DailyBucketsFollowSessionTimezone` 钉住"一天"是会话时区的日历日。

在构建出的镜像上（从仓库根构建，根 `.dockerignore` 是唯一的上下文过滤器），不带 `VERSION` 构建时 `markpost version` 与 `/api/v1/version` 都上报 `undefined`；`apk info tzdata` 找不到该包，`/etc/cont-init.d` 不存在，容器启动不打印任何初始化脚本输出。以 `[db].timezone = "Asia/Shanghai"`——镜像不携带其数据库的时区——启动，应用正常起来，`timezone resolved` 行的进程时区读作 `CST`，配置时区与会话时区都是 `Asia/Shanghai`，应用日志每个时间戳都带 `+08:00`。Caddy 的 console 格式按容器的 UTC 记时间戳，不打印偏移量——应用时钟读作 `19:51` 时处理的请求，记为 `11:51:22`。应用自行创建 `/app/data/logs`，既没有 bind mount，也没有初始化钩子。

每条失败路径都构建过：篡改 noarch 字面量使 `ADD --checksum` 以 `digest mismatch` 失败；篡改 arch 字面量使 `sha256sum -c` 以 `FAILED` 失败；把版本升到 3.2.1.0 而不动字面量，在 arch 压缩包上失败；指向不存在发布的版本号，在 arch 压缩包的 `404` 上失败。在冷缓存的构建器上，缺失的发布版本同样使 noarch 的 `ADD` 本身失败：`digest mismatch`，对照的是它抓到的错误页面的哈希。

## 考虑过的替代方案

**把版本串改成必填输入。** go-build 阶段可以在编译前测试该变量，失败信息带上可直接重跑的 `--build-arg` 命令，每个调用方都声明一个串：CI 传 git tag，`docker/build.py` 传其解析出的值，e2e 与本地验收 compose 传同样不指向任何东西的固定串。拒绝换不来一个词带不来的信号——部署检查本就会在任何未命名镜像上失败——却给每次随手一跑的裸 `docker build` 加了负担。

**保留 `dev` 默认值。** `dev` 命名的是一种构建，于是没人命名的镜像读起来像开发镜像，而不是缺失的输入。`undefined` 说的是实际发生的事。

**把镜像内 `go generate` 留作防漂移保险。** 它不是保险：它从不因漂移失败，它修复漂移，恰好藏起门禁要暴露的东西。门禁才是诚实的机制；不带断言地复制它，加的是成本，减的是信号。

**Caddy 静态二进制加发布校验和与 Sigstore 验签。** 上游有文档化的步骤，但流水线要背上一次下载、一步校验与要维护的验签工具链；官方镜像经由 registry 摘要提供同等完整性，且构建期零抓取。

**保留 corepack，或用 `npm install -g corepack` 装回来。** 两者都把版本耦合留在 Node 镜像内，后者还多一次全局安装，只为依赖一个 Node 已停止分发的工具。

**从 pnpm 官方镜像取 pnpm。** 提案的首选，也是 Caddy 的到达方式。它在本仓库钉住的版本上落空：`ghcr.io/pnpm/pnpm:11.0.8` 基于 Debian、链接 glibc，没有 Alpine 对应版本，用它就意味着要么把构建阶段与开发用前端容器换到 Debian 基础镜像，要么复制镜像内的 JavaScript 包并用阶段自带的 Node 运行——前者是为两个镜像换基础镜像，后者依赖镜像的内部布局。从 `package.json` 读取版本保住了 tag 本该承担的单一来源。

**把 pnpm 升到带 Alpine 变体的版本。** 一次超出本决策范围的依赖变更，而且是用一次安装步骤换一次前端本不需要的依赖升级。

**在部署层把两个时区接上。** 一个 ansible 变量（`db_timezone`）同时渲染进 `config.toml` 与 compose 环境，quick-start compose 转发 `MARKPOST_TIMEZONE`，两半在 ansible 部署的地方就对齐了。它什么都没删：两套机制都留着，多出第三个变量与一次双渲染，而不经 ansible 的每条路径——e2e、本地验收、手写 compose——仍带着两个互不联动的旋钮。它治的是不一致，不是第二个源。

**从同一配置派生边缘的时区。** 初始化钩子或 `caddy` 的 run 脚本可以读 `MARKPOST_DB__TIMEZONE`，或由一个 CLI 子命令打印解析后的时区供 `TZ` 使用，让边缘时间戳也落在配置时区。镜像因此要背上一座 shell 到配置的桥，而它的唯一产物是一条日志流上看起来本地的偏移。

**只钉会话时区，应用跑 UTC。** 去掉 `time.Local` 写入还能再少一个环境时区：`[db].timezone` 只触及 SQL 日分桶，每个 `time.Now()` 调用方、日志轮转时刻与 API 的偏移都是 UTC。这要改 `internal/infra/db.go` 钉的是什么、DSN 契约承诺什么、`db_test.go` 断言什么——那是另一份决策，不是镜像构建的决策。本 RFC 取属于镜像的那一半：容器没有时区。

**彻底去掉时区：全部 UTC。** 连 `[db].timezone` 一并删除只剩一个写死的时区，但它收回 DSN 契约已向部署承诺的本地时钟选项——日分桶在任何地方都按 UTC 午夜切。

**把初始化钩子迁成 s6 原生 oneshot。** 依赖边——`go` 与 `caddy` 依赖一个 `setup` oneshot——能在不动脚本内容的前提下关掉启动竞态。时钟旋钮去掉之后脚本已无事可做，于是这次迁移会为一个镜像、部署与日志器都已完成的 `mkdir` 保留一套初始化机制，其中一套还是兼容层。

## 后果

这一决策换来的是：无法命名自己版本的镜像如实说明；每个 s6 字节都对照一个缺失即构建失败的字面量校验，Caddy 经 registry 摘要到达；镜像只编译已提交的树，并且从仓库根即可构建，不再有伸手到上下文之外的步骤；系统只有一个时区，容器自身没有。

代价与遗留：

- **pnpm 是唯一未校验的抓取。** 它在构建期经 TLS 从 npm registry 安装，仓库中没有它自己的字面量——本 RFC 想移除的那次安装，因官方镜像无法在 Alpine 上提供这个版本而保留。它的版本由构造保证精确，因为构建从 `package.json` 读取。
- **`ADD --checksum` 把 HTTP 错误报成摘要失配。** 它对 URL 返回的任何内容做哈希，于是缺失的发布版本或瞬时 403 会以 `digest mismatch` 出现，点名的是错误页面而非错误本身。它的缓存也以字面量为键：摘要一旦进入构建器缓存，该步骤就不再发请求，错误的 noarch URL 要靠 arch 压缩包的抓取或 `tar` 才暴露，而解出的字节仍严格是字面量所指的那份。
- **Caddy 以 tag 钉住，而非摘要。** 升级即改 tag；tag 本身仍由上游移动。
- **运行时镜像不携带时区数据库。** 将来进入镜像的二进制若调用 `time.LoadLocation` 而不内嵌 `time/tzdata`，将解析不到任何时区并退回 UTC。后端已内嵌；下一个加入镜像的二进制也必须如此。
- **运行非 UTC `[db].timezone` 的部署会在一个容器里读到两种时钟**：应用日志在配置时区并打印偏移量，Caddy 的访问日志在 UTC 且不打印偏移量。代价是关联两条流时必须清楚自己读的是哪一条。
- **边缘时间戳无法落到部署的本地时区。** 做这件事的旋钮已删除，仍设置 `MARKPOST_TIMEZONE` 的 quick-start `.env` 只剩一个惰性变量。回头路是在容器内从 `[db].timezone` 派生 `TZ`。
- **把 `[db].timezone` 切到非 UTC 会同时偏移应用日志、日志轮转时刻与日分桶**；跨越切换的日志会呈现边界。
