# RFC: 干净树构建的版本串——git describe 原样输出

Status: implemented

[English](2026-12-13-clean-tree-version-strings.md) | 中文

取代[脏树内容摘要版本串](../../archived/bug-fix/2026-09-03-dirty-tree-image-version-string.zh.md)。

## 问题

每份镜像都带一条版本串，构建时烘焙进 Go 二进制（`-X main.version`，运行时由 `/api/v1/version` 上报）。dev 部署完成后，部署检查把镜像上报的版本串与部署 checkout 上算出的期望串比对；相等即证明容器运行的就是这份 checkout 的代码。

`scripts/build_version.py` 曾为两侧计算这条串：干净树返回 `git describe --tags --always` 的输出；脏树追加内容摘要——对 tracked diff、status 清单与每个未跟踪文件的内容做 SHA-256，并锁定会影响 diff 的 git 配置。摘要只服务一个目的：让同一提交的不同脏构建得到不同的版本串。这个目的成立的前提是脏构建存在。

部署工作流是 trunk-based 的：工作 merge 进 `main`，每次构建与每次部署都出自已提交的干净 checkout。从未提交的工作构建镜像不在工作流之内。摘要守护不到任何受支持的路径，而它的代价是实在的：两个消费方必须逐字节一致地调用同一份脚本、哈希与配置锁定要保持确定性、还有一套单元测试要维护。

## 决策

- **只允许干净树。** `git status --porcelain=v1 --untracked-files=all` 有任何输出，`docker/build.py` 即拒绝构建，并把输出附在报错里，操作者能看到是哪些文件挡路。提交或 stash 之后即可恢复构建。
- **版本串就是 git 的原样输出。** 它恰等于在仓库根执行 `git describe --tags --always` 的输出：HEAD 在 tag 上时是 tag 名，tag 之后是 `<tag>-<count>-g<hash>`，仓库还没有任何 tag 时是缩写提交哈希——首个 release tag 之前，每次 dev 构建也各自拥有唯一的身份。
- **没有兜底串。** 不是 git 仓库的目录、或没有任何提交的仓库，构建直接失败；版本命令先于干净检查执行，因此这个失败是 describe 自己的报错，而不是误导性的脏树清单。无法命名来源的构建不构建。
- **一条命令，规范只拼一次，两侧各自执行。** `docker/build.py` 在构建时解析版本串；dev 部署在部署 checkout 上用同一条 `git describe --tags --always` 计算期望版本。命令本身即共享契约，记录在 `specs/docker/build-specification.zh.md`；不存在共享脚本。
- **部署侧检查版本，不检查树。** 期望值只依赖提交：构建之后在部署 checkout 上做的本地编辑不会改变期望值——镜像装的是提交过的内容，检查报告相等是正确的。staging 与 production 继续与各自 pin 的 tag 比对。
- **摘要机制已移除。** `scripts/build_version.py`、其单元测试与运行它们的 prek 钩子不复存在。

## 验证

两道门禁是 `docker/build.py` 的既成行为：先执行 `git describe --tags --always`，它的失败就是构建的失败；随后 `git status --porcelain=v1 --untracked-files=all` 有任何输出即拒绝构建、附上 status 行——两者都以退出码 2（环境检查失败）结束。dev playbook 在部署 checkout 上用同一条命令计算期望版本，`/api/v1/version` 检查据此把运行中的镜像与其构建来源的提交比对。命令的拼法以 [`specs/docker/build-specification.zh.md`](../../../../specs/docker/build-specification.zh.md) 为唯一出处，两侧都从这里拼写。

## 考虑过的替代方案

**保留摘要方案。** 它能区分同一提交的不同脏构建，但工作流里已没有需要区分的脏构建：摘要保护的所有输入都不可达，而脚本、哈希与配置锁定仍需维护。唯一用例被禁止的机制，输给不存在这个机制。

**拒绝脏树，但保留共享脚本。** 拒绝是对的，但脚本剩下的职责只是执行一条两侧都能直接拼写的 git 命令。用代码共享一条命令，多一份依赖，却不带来命令本身所缺的任何担保。

**`git describe --tags --dirty`。** 内置旗标不把未跟踪文件计入脏，于是除了未跟踪文件外都干净的树会当作干净树构建——而只要 `.dockerignore` 放行，未跟踪文件确实会进入 Docker 构建上下文。会漏掉镜像可能包含的文件的门禁不是诚实的门禁；显式的 status 清单才是。

**无 tag 的仓库也判失败。** 首个 release tag 之前的项目仍然要构建、要发布 dev 镜像，缩写哈希已经为每个提交唯一命名。在那里判失败只会封死唯一可用的 pre-release 身份，没有任何收益。

## 后果

这一变更换来的：版本串成为镜像内容的精确名字——没有摘要机制、没有要维护的哈希确定性、没有锁住两个消费方的共享脚本；来源无法命名时，构建拒绝而不是猜测。

它的代价：

- **彻底没有脏构建。** 操作者先提交或 stash。这是有意为之：版本串成为镜像内容的精确名字。
- **部署 checkout 脏不会导致 dev 检查失败。** 构建后的本地编辑本就不在镜像里，检查通过是正确结果；检查证明的是镜像与提交一致，对工作树不作任何陈述。
- **两个消费方靠拼写一致，而非共享代码。** 一侧的命令一旦漂移，第一次 dev 部署就会以响亮的版本失配失败。检查兼任自己的绊线，代价是用一次失败部署代替一次被阻止的构建。
