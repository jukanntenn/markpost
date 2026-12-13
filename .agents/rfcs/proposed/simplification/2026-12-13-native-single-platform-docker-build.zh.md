# RFC: Docker 构建走原生引擎，仅本机平台

Status: proposed

[English](2026-12-13-native-single-platform-docker-build.md) | 中文

部分取代[统一镜像的多 arch 构建一翼](../../implemented/process/2026-06-06-single-multi-arch-image-with-caddy.zh.md)：统一镜像、Caddy 边缘与 CI 的多 arch 发布路径保留；本地的跨平台构建不保留。

## 问题

`docker/build.py` 经 docker buildx 构建，并携带跨平台构建所需的全部机制：从旗标与宿主机解析目标平台、检查活动 builder 的平台支持、验证外部架构的 QEMU 模拟器已注册，以及 builder 引导路径。每次本地构建都要过这套机制。

所有构建主机与所有服务器都是 amd64，没有任何受支持路径会构建外部架构。

## 提案

- **原生引擎、本机平台。** `docker/build.py` 用 `docker build` 构建。buildx、builder 检查、QEMU 检查与引导路径全部移除；镜像构建为构建主机所运行的平台。
- **没有平台选择。** `--platform`、`--all-platforms` 以及所有平台别名、映射与宿主机探测辅助一并移除，不引入替代物。
- **push 先构建、再推送。** `--push` 先把镜像以 registry 前缀 tag 构建进本地 daemon，再对每个 tag 执行一次 `docker push`。不带 `--push` 时，镜像以 `markpost:<tag>` 落入本地 daemon。
- **构建与部署共用同一个 registry。** `docker/build.py` 的 `DEFAULT_REGISTRY` 与 `devops/ansible/group_vars/dev/vars.yml` 的 `registry` 指向同一个内部 registry：`--push` 把镜像推送到它，dev 部署从它拉取。具体地址属于部署配置，随环境一起迁移；本决策固定的是这层耦合，而不是地址。
- **发布路径不动。** 向 Docker Hub 发布多架构镜像的 CI workflow 不经过 `docker/build.py`，不发生改变。

## 考虑过的替代方案

**单平台构建保留 buildx。** buildx 只建宿主机平台同样能产出镜像，但每次构建仍要求插件与配置好的 builder。`docker build` 经由每份 docker 安装都已有的引擎到达同一结果；这份依赖换不来原生命令所缺的任何东西。

**构建里固定 `--platform linux/amd64`。** 显式平台能挡住非 amd64 构建主机以同一 tag 静默产出非 amd64 镜像。所有构建主机都是 amd64，而旗标保留的平台选择面没有任何受支持路径需要。一旦出现非 amd64 构建主机，恢复显式平台选择即重新引入条件。

## 验收标准

- 干净 checkout 上 `python3 docker/build.py` 经原生引擎为本机平台构建 `markpost:main`——不调用 buildx，没有平台或 QEMU 检查。
- `python3 docker/build.py --push` 把 `markpost:main` 推送到 `DEFAULT_REGISTRY` 所指的 registry；dev 部署从该 registry 拉取，版本检查通过。
- `docker/build.py` 中不再有任何平台、builder 或 QEMU 的旗标、常量与代码路径。
- CI 的 Docker Hub workflow 仍然发布多架构镜像。

## 风险

- **非 amd64 构建主机会以同一 `main` tag 产出非 amd64 镜像。** 所有构建主机都是 amd64，接受这一点是决策的一部分；非 amd64 构建主机的出现即平台选择的重新引入条件。
- **推送失败时镜像已留在本地 daemon。** 构建成功、推送失败、脚本以非零退出；恢复方式是不重建、再推一次。两步流程用一次多出来的推送，换取少一份依赖。
