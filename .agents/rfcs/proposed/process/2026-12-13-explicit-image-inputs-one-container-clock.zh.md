# RFC: 镜像构建的显式输入，容器的单一时钟

Status: proposed

[English](2026-12-13-explicit-image-inputs-one-container-clock.md) | 中文

细化[统一镜像](../../implemented/process/2026-06-06-single-multi-arch-image-with-caddy.zh.md)的实现机制；其决策——单一镜像、Caddy 作边缘——不变。

## 问题

`docker/Dockerfile` 编译后端、构建前端并组装运行时阶段，输入处于三种信任层级，无一被强制：

- **版本串有默认值而不是失败。** 二进制版本（`-X main.version`，由 `/api/v1/version` 上报，被每次部署检查比对）来自 `VERSION` 构建参数，默认值为 `dev`。两个 compose 文件直接构建镜像且不传版本，这些镜像上报的版本串不指向任何东西。
- **构建上下文是黑名单。** `.dockerignore` 列出要排除什么，其余一切随之进入构建器。没有任何机制能证明镜像只由预期输入构成。
- **抓取的产物未校验。** s6-overlay 压缩包经 `curl`/`ADD` 到达后直接解包；Caddy 的发布二进制经管道流进 `tar`。上游为两者都发布校验和，一个都没用上。pnpm 经 corepack 到达，而 Node 从 v25 起不再分发 corepack。
- **镜像重新生成仓库已提交的产物。** `RUN go generate ./...` 在构建内重跑 Swagger、内嵌 CSS 与指标文档生成器。prek 钩子 `backend-generate-check` 已在每次提交与 CI 中运行同一命令，任何 diff 都判失败——镜像内的运行不构成检查；它静默修复漂移的树，于是镜像可能装进没有任何提交见过的产物。
- **每个二进制都背着发布版无法服务的 API 规格。** `backend/docs/docs.go` 是 swag 生成的 Go 代码：它把整份 OpenAPI 规格持为字符串常量，并在 `init()` 中注册进 swag 的注册表。`cmd/server/main.go` 的 blank import 就是嵌入点。发布版以 `debug = false` 运行，该设置下永不注册 `/swagger` 路由——规格在发布二进制里是死重。
- **初始化是旧式且无序的。** 启动工作放在 v2 兼容钩子 `cont-init.d/01-setup.sh`（把 `MARKPOST_TIMEZONE` 应用到 `/etc/localtime`；创建数据目录）。`go` 与 `caddy` 服务是原生 s6 longrun，与该钩子没有依赖边，因此可能在时钟软链与目录就绪之前启动。
- **时钟有两个互不联动的旋钮。** `MARKPOST_TIMEZONE` 设定容器 OS 时区——进而决定 Caddy 的日志时间戳。`[db].timezone`（[DSN 契约](../../../../specs/backend/dsn.zh.md)）设定应用时钟：进程 `time.Local`、Postgres 会话时区、GORM 的 `NowFunc`。两者之间没有连接；quick-start compose 根本不转发 `MARKPOST_TIMEZONE`，ansible compose 模板两者都不传，于是没有任何部署路径能把两半设为同一个非 UTC 时区。

## 提案

- **版本串是必填输入。** `ARG VERSION` 在 `docker/Dockerfile` 与 `mcp/Dockerfile` 中去掉 `dev` 默认值；go-build 阶段在编译前测试该变量，失败信息带上可直接重跑的 `--build-arg` 命令。每个调用方都传显式串：CI 传 git tag，`docker/build.py` 传其解析出的串，e2e 与本地验收 compose 在 `build.args` 里声明固定串（`e2e`、`local`）。无法命名自己版本的镜像不构建。
- **构建上下文是允许清单，由门禁断言。** `.dockerignore` 反转为允许制：根级先排除一切，再重新纳入 `backend/`、`frontend/`、`mcp/` 与构建消费的 `docker/` 条目——`Dockerfile`、`Caddyfile`、`s6/` 与门禁自己的 Dockerfile。这些树内既有的嵌套排除（开发产物、本地数据、密钥形状文件）保留。新的 `docker/context-check.Dockerfile` 拷贝过滤后的上下文并断言：根级集合恰为允许清单；`docker/` 恰为其允许清单；任何位置不存在密钥形状文件（`.env*`、`*.pem`、`*.key`、`id_rsa*`、`id_ed25519*`）。一个按路径过滤的 CI 任务在每次相关变更上运行该构建。新增一个构建输入因此要在同一变更里做两处有意编辑——允许清单与门禁。
- **已提交的生成产物就是构建输入。** `go generate` 离开 Dockerfile。新鲜度只有一个归属：对生成产物漂移的提交判失败的 prek 门禁。镜像只编译已提交的树。已提交的 `backend/docs/swagger.json` 仍是 API 工具导入的来源；它不需要进二进制才具权威性。
- **发布二进制不携带内嵌 API 规格。** swagger 路由及其 swaggo 导入移到 `backend/cmd/server` 的一对 build tag 之后。无 tag 时，二进制导入生成的 docs 包并在 `debug = true` 下注册 `/swagger`。带 `-tags noswagger` 时，该包不被导入，任何 debug 设置下路由都不可能存在。Docker Hub 发布构建传 `EMBED_SWAGGER=false` 并带 tag 编译；`docker/build.py` 保持默认，本地与 dev registry 构建继续嵌入。每个 release 一种镜像形态：staging 继续验证与生产逐字节一致的产物。CI 的编译步骤同时构建两种变体，tag 对不会烂掉。
- **构建不抓取任何未校验的东西。** Dockerfile 顶部的 `# syntax=docker/dockerfile:1` 启用 checksum 旗标。s6 noarch 压缩包移到 `ADD --checksum=sha256:<字面量>` 之后；arch 压缩包保留 `curl`，增加逐架构字面量并经 `sha256sum -c` 校验。字面量写在 Dockerfile 里，跳过它们的版本升级会让构建失败。Caddy 来自官方镜像——`COPY --from=caddy:<pin>-alpine /usr/bin/caddy /usr/bin/caddy`——以 registry 摘要完整性与逐平台解析取代下载；升级即改 tag。pnpm 同样来自 pnpm 官方镜像，tag 钉在 `packageManager` 的精确版本；corepack 从 `docker/Dockerfile` 与 `devops/frontend.Dockerfile` 一并离开。
- **初始化是带显式顺序的 s6 原生 oneshot。** `01-setup.sh` 变为 `/etc/s6-overlay/scripts/setup`，由依赖 `base` 的 `s6-rc.d/setup` oneshot（`type: oneshot`，一行 `up` 调用脚本）执行；`go` 与 `caddy` 依赖 `setup`。依赖边就是全部保证：两个服务只在 `fix-attrs` 与 setup 脚本完成后启动，`cont-init.d/` 消失。`S6_KEEP_ENV=1` 保留——setup 脚本与服务读取 `MARKPOST_*` 配置靠的是它。
- **每个部署一个时钟旋钮。** `db_timezone`（ansible 的共享变量）渲染进两半：`config.toml` 的 `[db].timezone`，以及 compose 环境的 `MARKPOST_TIMEZONE`。quick-start compose 转发 `MARKPOST_TIMEZONE`，让 README 记载的旋钮真正生效。后端内嵌时区数据库（`import _ "time/tzdata"`），`time.LoadLocation` 不再依赖基础镜像的 `tzdata` 包；运行时镜像保留 `tzdata` 安装以供 `/etc/localtime` 软链。启动时的 `timezone resolved` 日志行——进程时区、配置时区、会话时区——仍是漂移检查；此变更后没有任何部署配置能产生漂移。投递尝试统计里一句把日分桶说成 UTC 的陈旧注释（分桶跟随会话时区）在同一变更中修正。

## 考虑过的替代方案

**保留 `dev` 默认值，依赖调用方自觉。** CI 与 `docker/build.py` 已经传串；默认值只服务忘记传的构建，而版本不指向任何东西的镜像要到部署验证时才失败——发现它的最贵时机。构建期拒绝的代价只是带旗标重跑一次。

**黑名单加测试，或逐指令 `COPY --exclude`。** 黑名单只能证明点名的文件被排除，漏掉的一律静默通过。`COPY --exclude` 把同一思路收窄到单条指令——未来每条 COPY、共用该上下文的每个 Dockerfile 都要重述一遍。默认排除反转了证明方向：上下文里的任何东西都是允许清单放行的，门禁把这一点变成可断言的检查。

**把镜像内 `go generate` 留作防漂移保险。** 它不是保险：它从不因漂移失败，它修复漂移，恰好藏起门禁要暴露的东西。门禁才是诚实的机制；不带断言地复制它，加的是成本，减的是信号。

**每个 release 出两种镜像变体，让 staging 保留规格。** staging 的职责是验证与生产逐字节一致的产物；变体线破坏该保证、发布矩阵翻倍，买到的是 staging 自己的 `debug = false` 本就不服务的 UI。API 探查从已提交的 `swagger.json` 继续可用。

**`npm install -g corepack` 或 `npm install -g pnpm`。** 两者都把版本耦合留在 Node 镜像内，并给每次构建加一个全局安装步骤。pnpm 官方镜像把精确版本钉为 tag，自带 pnpm 官方 Docker 配方，构建期零安装。

**Caddy 静态二进制加发布校验和与 Sigstore 验签。** 上游有文档化的步骤，但流水线要背上一次下载、一步校验与要维护的验签工具链；官方镜像经由 registry 摘要提供同等完整性，且构建期零抓取。

**给服务加 `dependencies.d/base`，保留旧式钩子。** 仅依赖标记就能修掉顺序竞态而不动初始化风格——但镜像里要为一个脚本的工作量保留两套初始化机制，其中一套是兼容层。原生 oneshot 花同样的依赖边，还移走了这层。

**全 UTC：删除 `MARKPOST_TIMEZONE`。** 写死一个时区当然更简单，但它收回 `[db].timezone` 契约已向部署承诺的本地时钟选项，日志时间戳也不再对上运维者的挂钟。一个联动旋钮以每部署一个变量守住承诺。

## 验收标准

- 不带 `VERSION` 的 `docker build` 在 go-build 阶段失败，报错点名该构建参数；每个调用方——CI、`docker/build.py`、e2e compose、验收 compose——都以显式串构建。
- context 门禁在合并树上通过；根级出现杂散文件或上下文任何位置出现密钥形状文件都判失败。
- 镜像构建期间不运行任何生成命令。
- 发布构建即使 `MARKPOST_DEBUG=true` 也对 `/swagger/*` 返回 404；dev registry 构建在 `debug = true` 下可服务 UI；两种构建的 `backend/docs/swagger.json` 完全一致。
- 被篡改的校验字面量或 s6 发布 URL 使镜像构建失败。
- `MARKPOST_TIMEZONE=Asia/Shanghai` 时：启动日志显示 setup oneshot 先于 `go` 与 `caddy` 启动完成；`/etc/localtime` 解析到 Asia/Shanghai；Caddy 日志时间戳带 +08:00；`timezone resolved` 行报告进程、配置与会话同一时区。
- ansible 部署把同一个 `db_timezone` 值渲染进 `config.toml` 与 compose 环境两处。

## 风险

- 每个新构建输入——例如 [Caddyfile 路由核心提案](2026-12-13-caddyfile-core-and-config-drift-gates.zh.md)要烘焙进镜像的 `docker/caddy/core`——都要在同一变更里有意地同时改允许清单与门禁。这层摩擦就是设计本身：门禁的失败是机制在起作用。
- `ADD --checksum` 校验的是 GitHub release 重定向之后落下的字节，并把 HTTP 错误报成摘要失配，瞬时 403 会以校验失败而非其本来面目出现。
- pnpm 镜像 tag 必须对 `packageManager` 的精确版本存在；一旦上游停止发布该版本，回退方案是显式的 `npm install -g pnpm@<version>` 步骤，重新引入本决策移除的安装。
- `noswagger` 变体是第二种编译形态：CI 会编译它，但单元测试与 linter 跑默认变体，tag 对的破损在编译期而非测试期暴露。
- 发布镜像永久不携带内嵌规格；要重新服务 UI 需以默认嵌入设置重建——重新引入条件记录于此。
- 部署把旋钮切到非 UTC 时，两条日志管线同时偏移；跨越切换的日志会呈现边界。
- CI workflow 的改动（context 门禁任务、`EMBED_SWAGGER` 构建参数）属于先问的表面；本 RFC 即所问。
