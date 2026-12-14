# Docker 构建规范

[English](build-specification.md) | 中文

<a id="base-images"></a>

## 基础镜像

| 镜像                 | 阶段             | 版本               | 体积（压缩后） |
| -------------------- | ---------------- | ------------------ | -------------- |
| `golang:1.26-alpine` | 后端构建器       | 锁定到 Alpine      | ~150MB         |
| `alpine:3.21`        | 后端运行时       | 锁定               | ~3MB           |
| `node:24-alpine3.21` | 前端构建器       | 锁定到 Alpine 3.21 | ~60MB          |
| `caddy:2.9.1-alpine` | Caddy 二进制来源 | 锁定到 Alpine      | ~18MB          |

所有基础镜像都锁定到具体的 Alpine 版本（`alpine:3.21`、`alpine3.21`），保证构建可复现。不使用未锁定的 `latest` 标签。

<a id="build-tool"></a>

## 构建工具

**docker build** —— Docker CLI 自带的构建命令，面向构建主机的平台。

用到的关键特性：

- 单平台构建（所有构建主机与所有服务器都是 amd64）
- 本地构建缓存（刻意不使用基于 registry 的缓存 —— 见下文"构建缓存"）
- 多阶段 Dockerfile 构建

多架构镜像只出自 release 工作流（`.github/workflows/docker-publish.yml`），它不使用 `docker/build.py`。参考 [`docker build` 文档](https://docs.docker.com/reference/cli/docker/image/build/)。

<a id="directory-structure"></a>

## 目录结构

```
markpost/
├── .dockerignore                    # The only dockerignore — every build uses the repo root as context
├── docker/                          # Production image building
│   ├── build.py                     # Build script (environment check + docker build + docker push per tag)
│   ├── Dockerfile                   # Single multi-stage production image (backend + frontend + s6 runtime)
│   ├── caddy/core                   # Routing core baked at /etc/caddy/core; the Caddyfiles are wrappers importing it
│   ├── Caddyfile / Caddyfile.local  # Caddy wrappers importing the baked core
│   ├── docker-compose.yml           # Docker Compose quick start (user-facing)
│   ├── docker-compose.local.yml     # Acceptance compose (production topology, local source)
│   └── s6/                          # s6-overlay service definitions (Caddy + Go backend)
├── devops/                          # Development environment
│   ├── dev.py                       # Dev environment manager (all services in Docker)
│   ├── docker-compose.yml           # Dev services (backend, frontend, postgres)
│   ├── backend.Dockerfile           # Backend dev image (with hot-reload)
│   ├── frontend.Dockerfile          # Frontend dev image
│   └── ansible/                     # Deployment playbooks and templates
├── backend/                         # No subtree dockerignore — root **/ patterns cover nested paths
└── frontend/
    └── package.json                 # Pins the pnpm version in "packageManager"
```

<a id="optimization-mechanisms"></a>

## 优化机制

<a id="layer-cache-ordering"></a>

### 层缓存排序

依赖先于源码复制安装。这保证代码变更不会让昂贵的依赖安装层失效。

**后端**（`docker/Dockerfile` 的 `go-build` 阶段）：

1. `COPY go.mod go.sum` → `RUN go mod download` —— 除非依赖变化，否则命中缓存
2. `COPY . .` → `RUN CGO_ENABLED=0 go build` —— 仅在源码变化后重新执行

镜像只编译已提交的树：构建中不运行任何生成命令；对生成产物漂移的提交判失败的是 prek 门禁 `backend-generate-check`。

**前端**（`node-build` 阶段）：

1. `COPY package.json pnpm-lock.yaml pnpm-workspace.yaml` → `RUN pnpm install --frozen-lockfile` —— 除非依赖变化，否则命中缓存
2. `COPY . .` —— 源码变化使其失效
3. `RUN pnpm build` —— 仅在源码变化后重新执行

<a id="static-build-backend"></a>

### 静态构建（后端）

后端以 `CGO_ENABLED=0` 构建：纯 Go、静态链接的二进制，无 C 依赖、无 libc 链接问题。运行时镜像只需要 `ca-certificates` 和 `curl`（组合镜像再加上 Caddy 与 s6-overlay）。镜像不含 `tzdata` 包：容器 OS 时区恒为 UTC，二进制为 `[db].timezone` 内嵌了自己的时区数据库。

<a id="static-export-frontend"></a>

### 静态导出（前端）

Next.js 配置了 `output: "export"`，在 `out/` 下产出纯静态站点。运行时镜像把 `out/` 复制到 `/app/frontend`，Caddy 直接伺服它并把 API 路径反向代理到 Go 后端 —— 运行时镜像中没有 Node 进程。

<a id="pnpm-frontend"></a>

### pnpm（前端）

pnpm 在构建期经 `npm install -g pnpm@<version>` 安装，`docker/Dockerfile` 与 `devops/frontend.Dockerfile` 皆然。版本号在构建期从 `package.json` 的 `packageManager` 字段读取，两者不会漂移。不使用 corepack：Node 从 v25 起不再分发它，而 pnpm 官方镜像对钉住的版本不发布 Alpine 变体。

<a id="build-context-filtering"></a>

### 构建上下文过滤

所有构建面 —— `docker/build.py`（生产）、`devops/` 的 dev compose、CI 的 `docker-publish.yml` —— 都以仓库根为上下文，因此根 `.dockerignore` 是唯一生效的过滤器；不存在子树 dockerignore。

无斜杠模式（`.env`、`*.log`）只匹配上下文根，这一点与 gitignore（匹配任意深度）不同 —— 嵌套的本地文件因此需要显式 `**/` 模式：`**/.env*` 与密钥类（`**/*.pem`、`**/*.key`、`**/id_rsa*` 等）让本地密钥进不了上下文，即使 git（以及 prek 的 detect-private-key）根本看不到它们；`**/*.local*` 家族排除本地变体配置（`docker/Caddyfile.local`、`docker/docker-compose.local.yml`）。未来构建若需要命中这些模式的入树文件，必须在同一变更中加 `!` 例外。

<a id="verified-inputs"></a>

### 已校验输入

s6-overlay 压缩包在使用前经过校验：noarch 压缩包走 `ADD --checksum`，逐架构压缩包走 `sha256sum -c`，各自对照 `docker/Dockerfile` 里的 sha256 字面量。跳过字面量的版本升级会让构建失败。Caddy 的二进制从其官方镜像 `caddy:${CADDY_VERSION}-alpine` 复制而来，由全局 `ARG` 命名、以 tag 钉住。pnpm 是唯一没有自己字面量的输入：见 [pnpm（前端）](#pnpm-frontend)。

<a id="build-cache"></a>

### 构建缓存

刻意不使用基于 registry 的构建缓存（`--cache-to`/`--cache-from`）：对内部 registry 的构建无法从跨机器缓存层获益（单一构建机），`mode=max` 缓存 blob 只会消耗 registry 磁盘。只有本地构建缓存生效；`--no-cache` 将其禁用。CI 发布构建改用 GitHub Actions 缓存（`type=gha`）—— 见 `.github/workflows/docker-publish.yml`。

<a id="build-script-dockerbuildpy"></a>

## 构建脚本（docker/build.py）

<a id="behavior"></a>

### 行为

脚本按顺序做三件事：

1. **环境检查** —— 构建前确认所有要求满足
2. **镜像构建** —— 以正确参数调用 `docker build`，面向构建主机的平台
3. **镜像推送**（仅 `--push`）—— 对每个标签执行一次 `docker push`

脚本**不**修改环境。要求不满足时，它带错误信息与手工解决指引退出。

<a id="environment-checks"></a>

### 环境检查

任何构建开始前运行以下检查：

| 检查                 | 命令                                              | 失败时 |
| -------------------- | ------------------------------------------------- | ------ |
| Docker daemon 运行中 | `docker info`                                     | Exit 2 |
| 版本串可解析         | `git describe --tags --always`                    | Exit 2 |
| 工作树干净           | `git status --porcelain=v1 --untracked-files=all` | Exit 2 |

<a id="version-string"></a>

### 版本串

`VERSION` build-arg —— 经 `-X main.version` 烘焙进 Go 二进制、由 `/api/v1/version` 上报 —— 是一条命令在仓库根的原样输出：

```bash
git describe --tags --always
```

这条命令就是共享契约的全部：`docker/build.py` 在构建时执行它，部署 playbook 的 dev 版本检查（`devops/ansible/deploy.yml`）在部署 checkout 上执行同一条命令 —— 不存在共享脚本。输出在 HEAD 位于 tag 上时是 tag 名，tag 之后是 `<tag>-<count>-g<hash>`，仓库尚无任何 tag 时是缩写提交哈希，因此首个 release tag 之前的每次 dev 构建也各自拥有唯一身份。

- **只允许干净树。** `git status --porcelain=v1 --untracked-files=all` 有任何输出，构建即拒绝，拒绝信息附上点名挡路文件的 status 行；提交或 stash 之后即可恢复构建。版本命令先于这个检查执行，因此不是 git 仓库的目录、或没有任何提交的仓库，失败的是 `git describe` 自己的报错 —— 无法命名来源的构建不构建，没有兜底串。
- **部署侧检查版本，不检查树。** 期望值只依赖提交：构建之后在部署 checkout 上做的本地编辑不会改变期望值——镜像装的是提交过的内容，检查报告相等是正确的。staging 与 production 继续与各自 pin 的 tag 比对（MRFC 2026-12-13-clean-tree-version-strings）。
- **无参构建如实报出无名。** 绕过 `docker/build.py`、不传 `VERSION` build-arg 的构建 —— 本地验收 compose，或手动的 `docker build` —— 烘焙 `undefined`，即 `docker/Dockerfile` 的 `ARG VERSION` 默认值：每条无法命名版本的路径上报的都是这同一个词（MRFC 2026-12-13-explicit-image-inputs-one-container-clock）。

<a id="cli-flags"></a>

### CLI 标志

| 标志         | 说明                                | 默认值                  |
| ------------ | ----------------------------------- | ----------------------- |
| `--push`     | 先构建，再把每个标签推送到 registry | 本地加载                |
| `--registry` | 容器 registry 地址                  | `192.168.5.200:5001`    |
| `--tags`     | 额外镜像标签                        | 仅 `main`（总含，去重） |
| `--no-cache` | 禁用全部构建缓存                    | 缓存启用                |
| `--verbose`  | 完整构建输出（无进度条）            | 紧凑进度                |

`DEFAULT_REGISTRY` 与 dev 部署的 `registry`（`devops/ansible/group_vars/dev/vars.yml`）指向同一个内部 registry：`--push` 推送到它，dev 部署从它拉取 `main` 标签。

<a id="exit-codes"></a>

### 退出码

| 码  | 含义                                                                         |
| --- | ---------------------------------------------------------------------------- |
| 0   | 成功                                                                         |
| 1   | 构建或推送失败（`docker build` 或 `docker push` 失败）                       |
| 2   | 环境检查失败（Docker daemon 不可达、版本串不可解析、工作树不干净）或参数无效 |

<a id="error-output-format"></a>

### 错误输出格式

所有环境错误遵循此格式：

```
ERROR:build:<description of the problem>
ERROR:build:HINT: <command or action to resolve>
ERROR:build:AGENT: Stop all subsequent actions. Report this error to the user. Do not attempt to resolve automatically.
```

<a id="build-workflows"></a>

## 构建工作流

<a id="normal-flow-build-and-load-locally"></a>

### 常规流程：本地构建并加载

```bash
# Build the image for the build host's platform
python3 docker/build.py

# Build with verbose output
python3 docker/build.py --verbose
```

1. 脚本检查环境（Docker daemon）
2. 运行 `docker build`
3. 镜像以 `markpost:main`（加任意 `--tags`）在本地可用

<a id="normal-flow-build-and-push-to-registry"></a>

### 常规流程：构建并推送到 registry

```bash
# Push to the default registry, tagged main
python3 docker/build.py --push

# Push with an additional tag
python3 docker/build.py --push --tags 0.1.3
```

1. 脚本检查环境（Docker daemon）
2. 以带 registry 前缀的标签运行 `docker build`；镜像落入本地 daemon
3. 按标签顺序对每个标签执行一次 `docker push`
4. registry 中已有每个标签对应的镜像

<a id="abnormal-flow-environment-failure"></a>

### 异常流程：环境故障

```bash
$ python3 docker/build.py --push
ERROR:build:Docker daemon is not running or not accessible.
ERROR:build:HINT: Start Docker (e.g., sudo systemctl start docker) and ensure your user is in the docker group.
ERROR:build:AGENT: Stop all subsequent actions. Report this error to the user. Do not attempt to resolve automatically.
```

脚本以退出码 2 退出。不尝试构建。用户（或 AI agent）必须先解决环境问题再重试。

<a id="abnormal-flow-push-failure"></a>

### 异常流程：推送失败

```bash
$ python3 docker/build.py --push
ERROR:build:Push failed for 192.168.5.200:5001/markpost:main (exit code 1)! The image is in the local daemon: push the remaining tags again without rebuilding.
```

脚本以退出码 1 退出。构建已经成功，因此镜像以带 registry 前缀的标签留在本地 daemon：`docker push <image>` 补推 registry 缺少的标签。带多个 `--tags` 时，脚本在首个失败处停止，之前已推送的标签已在 registry 中。

<a id="abnormal-flow-build-failure"></a>

### 异常流程：构建失败

```bash
$ python3 docker/build.py
ERROR:build:Build failed (exit code 1)!
```

脚本以退出码 1 退出。`docker build` 的错误输出在 stderr 可见。用户应检查输出中的编译或依赖错误。
