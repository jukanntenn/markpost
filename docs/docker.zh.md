# Docker 镜像

[English](docker.md) | 中文

本仓库发布两个镜像：由 `docker/Dockerfile` 构建的生产 markpost 镜像（在单个容器中集成 Go 后端、静态前端、Caddy 与 s6-overlay），以及由 `mcp/Dockerfile` 构建的独立 `markpost-mcp` 镜像（见 [mcp-server.zh.md](mcp-server.zh.md)）。本页拥有镜像构建；部署流程见 [deployment.zh.md](deployment.zh.md)，单镜像决策的理由见[其决策记录](../.agents/rfcs/implemented/process/2026-06-06-single-multi-arch-image-with-caddy.zh.md)。

## 基础镜像

| 镜像                 | 阶段             | 作用                                                             |
| -------------------- | ---------------- | ---------------------------------------------------------------- |
| `golang:1.26-alpine` | Go 构建          | 编译静态后端二进制                                               |
| `node:24-alpine3.21` | 前端构建         | 运行 `pnpm build`                                                |
| `caddy:2.9.1-alpine` | Caddy 二进制来源 | `/usr/bin/caddy` 取自该镜像；标签由全局 `ARG CADDY_VERSION` 指定 |
| `alpine:3.21`        | 运行时           | 最终镜像，也是 `markpost-mcp` 的运行时                           |

所有基础镜像都固定到特定的 Alpine 版本；不使用 `latest` 标签。

## 镜像布局与运行时

- `go-build` 从 `backend/go.mod` 与 `backend/go.sum` 下载模块，复制 `backend/`，并以 `CGO_ENABLED=0` 和 `-ldflags "-w -s -X main.version=${VERSION}"` 构建；它编译已提交的代码树，而 `backend-generate-check` prek 门禁会让生成产物发生漂移的提交失败。
- `node-build` 依据前端 manifest、lockfile 与 workspace，用 `pnpm install --frozen-lockfile` 安装依赖，复制 `frontend/`，再运行 `pnpm build`，产出静态的 `out/` 目录。
- 运行时阶段是 `alpine:3.21`，带 `ca-certificates` 与 `curl`，不带 `tzdata`：容器 OS 时区为 UTC，二进制为 `[db].timezone` 内嵌了自己的时区数据库。镜像中包含 s6-overlay、Caddy、位于 `/etc/caddy/core` 的路由核心、`Caddyfile` 包装文件、后端二进制及 `templates/` 与 `locales/`，以及位于 `/app/frontend` 的 `out/`；工作目录为 `/app`，入口为 `ENTRYPOINT ["/init"]`。
- s6 服务：`user` bundle 启用 `go` 与 `caddy`，`caddy` 依赖 `go`，`go` 运行 `markpost`，`caddy` 运行 `caddy run --config /etc/caddy/Caddyfile`；两者都是 `longrun` 服务。
- 路由核心：`docker/caddy/core` 存放各环境共享的全部路由定义并烘焙进镜像；Caddyfile 是 `import core` 的包装文件。核心中只有容器内部地址（后端 `127.0.0.1:7330`、`/app/frontend` 下的静态文件）；全局选项、站点地址与 TLS 留在包装文件中。`docker/Caddyfile` 是纯 HTTP 的默认配置；`docker/Caddyfile.local` 为验收与 e2e 栈加上 `tls internal`。
- pnpm 通过 `npm install -g pnpm@<version>` 安装，版本在 `docker/Dockerfile` 与 `devops/frontend.Dockerfile` 中都从 `package.json` 的 `packageManager` 字段读取，因此两者不会漂移；不使用 corepack（Node 在 v25 中已移除），而 pnpm 官方镜像也没有该固定版本对应的 Alpine 变体。
- `mcp/Dockerfile` 在 `golang:1.26-alpine` 上从 `mcp/` 构建 `markpost-mcp`，再用 `alpine:3.21` 作为运行时，包含 `ca-certificates`、`tzdata`、非 root 用户 `markpost`、`MARKPOST_MCP_HTTP_ADDR=0.0.0.0:8973`，入口为 `markpost-mcp`，默认命令为 `http`。

## 校验过的输入

- 使用前会校验 s6-overlay 压缩包：noarch 包走 `ADD --checksum`，按架构的包走 `sha256sum -c`，各自对照 `docker/Dockerfile` 中的 sha256 字面量；跳过字面量的版本升级会让构建失败。
- Caddy 二进制从官方镜像复制，通过全局 `ARG` 固定标签。
- `VERSION` 是通过 `-X main.version` 注入两个二进制的构建参数；裸 `docker build` 会把它留作 `undefined`，部署流水线则传入 git 标签或 `git describe` 的输出。
- pnpm 是唯一没有字面量的输入，由 `package.json` 推导。

## 构建上下文与缓存

- 所有构建入口（`docker/build.py`、`devops/` 的 compose 文件以及 `.github/workflows/docker-publish.yml`）都从仓库根目录构建，因此根目录的 `.dockerignore` 是唯一的上下文过滤；不存在子树级的 dockerignore。
- 在 `.dockerignore` 中，无斜杠模式（`.env`、`*.log`）只匹配上下文根目录，这与 gitignore 不同，因此嵌套的产物、密钥与本地变体需要显式的 `**/` 模式（`**/.env*`、密钥材料、`**/*.local*`、产物目录）；若某次构建需要命中这些模式的仓库内文件，必须在同一变更中加上 `!` 例外。
- 依赖排在源码之前，因此源码改动不会让依赖层失效：模块文件与 `go mod download` 先于 `backend/`，`frontend/package.json` 及其 lockfile、workspace 先于 `frontend/`。
- `docker/build.py` 不使用基于镜像仓库的缓存（`--cache-to` / `--cache-from`）：内部仓库无法从跨机器缓存层获益，`mode=max` 的缓存块只会占用磁盘。只有本地缓存生效（`--no-cache` 可关闭）；发布工作流改用 GitHub Actions 缓存（`type=gha`）。

## 构建工具与 docker/build.py

- `docker/build.py` 是本地构建入口：先做环境检查，再为构建主机平台执行 `docker build`，带 `--push` 时再逐个标签执行 `docker push`。它从不修改环境；检查失败时退出并给出处理指引。其 flag、默认仓库与 `main` 标签以及退出码（`0` 成功、`1` 构建或推送失败、`2` 环境检查失败或参数非法）都在脚本中定义。
- 构建前检查：`docker info` 成功、`git describe --tags --always` 能解析出版本、`git status --porcelain=v1 --untracked-files=all` 为空；工作树不干净时，拒绝信息会列出挡路的文件。
- 版本契约：仓库根目录下的 `git describe --tags --always` 就是 `docker/build.py` 与部署 playbook 开发环境版本检查之间的全部共享契约，不存在共享脚本。它在标签上给出标签名，在标签之后给出 `<tag>-<count>-g<hash>`，没有标签时给出短提交哈希，因此每个预发布构建都有独立标识。非仓库或无提交的检出会以 `git describe` 自身的错误失败；没有回退字符串，未传 `VERSION` 的构建报告 `undefined`。
- 多架构镜像只来自 `.github/workflows/docker-publish.yml`：在 amd64 与 arm64 上原生构建（不使用 QEMU），打按架构的标签，再用 manifest 列表合并两个平台。Docker 标签去掉前导 `v`；只有恰好为 `vX.Y.Z` 时 `latest` 才移动。该工作流同时构建 `docker/Dockerfile` 与 `mcp/Dockerfile`，并把 git 标签作为 `VERSION` 传入；滚动 `main` 标签只存在于内部仓库，由 `docker/build.py` 推送。
- 这些契约的决策见[干净工作树版本记录](../.agents/rfcs/implemented/simplification/2026-12-13-clean-tree-version-strings.zh.md)、[显式镜像输入记录](../.agents/rfcs/implemented/process/2026-12-13-explicit-image-inputs-one-container-clock.zh.md)与[路由核心记录](../.agents/rfcs/implemented/process/2026-12-13-caddyfile-core-and-config-drift-gates.zh.md)。

## docker/ 目录布局

- `docker/Dockerfile`：生产多阶段镜像；`docker/build.py`：本地构建脚本。
- `docker/caddy/core`：共享路由核心；`docker/Caddyfile` 与 `docker/Caddyfile.local`：其包装文件。
- `docker/s6/s6-rc.d/`：s6 服务定义（`go`、`caddy`、`user` bundle）。
- `docker/docker-compose.yml`：快速开始（发布镜像、Postgres、migrate 一次性任务）；`docker/.env.example`：其环境变量模板。
- `docker/docker-compose.local.yml`：验收 compose（生产拓扑、本地源码构建、内部 TLS）；`docker/config.local.toml`：其配置。
- `mcp/Dockerfile`：独立的 `markpost-mcp` 镜像；`devops/frontend.Dockerfile` 与 `devops/backend.Dockerfile`：带热重载的开发镜像。
