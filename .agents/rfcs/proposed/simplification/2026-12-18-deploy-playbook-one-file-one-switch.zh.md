# RFC: 一个部署 playbook，每个可选层一个开关

Status: proposed

[English](2026-12-18-deploy-playbook-one-file-one-switch.md) | 中文

## 问题

`devops/ansible/deploy.yml` 是唯一会触达应用主机的入口，读起来却像一份“什么时候加了什么”的日志。打开灾备层的条件——staging 或 production，并且 B2 密钥对已入库——被写了十一遍：playbook 里五遍，它渲染的 compose 模板里六遍。改一次“灾备层开启”的含义就是十一处编辑，而没有一份清单列出这十一处。注释记着每个任务的历史——哪次演练发现了什么、某个 flag 对照哪个版本查过——于是文件随着每次事故变长，而读者真正需要的契约，什么必须先于什么通过校验、哪个任务必须排在哪个之前，就埋在同一段文字里。

定时任务进了镜像之后（[记录](../../implemented/architecture/2026-12-16-scheduled-jobs-ownership.zh.md)），playbook 不再给主机做供给：没有软件包、cron 条目和 supervisor 程序。剩下的是一条发布路径——落文件、重载网关、起 postgres、迁移、起应用、验证——外加挂在它上面的两个可选部分：生产环境的宿主机网关和灾备层。怎么安排这些，此前是悬而未决的：按关注点拆任务文件、用 roles，还是留在单个文件里。

## 提议

**一个文件。** 部署的每个任务都留在 `deploy.yml` 里：不设 `roles/`，也不设 `tasks/` 目录。发布路径在一个地方从头读到尾，引用 `devops/ansible/` 下路径的门禁和文档也不必改路径。

**每个可选层一个开关。** 开关定义在 `group_vars/all.yml`。`archival_enabled` 就是 `env in ['staging', 'production'] and b2_repo_key_id is defined`，也就是 playbook 和 compose 模板写了十一遍的那个条件，现在只写一次。playbook 的 `when:` 行、拉镜像任务的服务列表、compose 模板的 `{% if %}` 块都读 `archival_enabled`。推导方式不变：[WAL 归档记录](../../implemented/architecture/2026-07-09-wal-archival-disaster-recovery.zh.md)的设置顺序——先建桶和不允许删除的密钥，把密钥对入库，再部署——一如既往，拿掉入库的变量也不会卸载这一层。生产环境的宿主机网关保留 `env == 'production'`：那是相邻三个任务上的同一个条件，不是一个自带契约的可选层。

**注释陈述契约，不记述历史。** 一段注释要说出它的任务自己说不出的东西才值得占那些行：整个顺序所依赖的先后（拉镜像先于 Caddyfile，因为 Caddyfile 的校验用的是刚拉下来的镜像里的 caddy；网关重载先于容器切换；先 postgres，再迁移，再应用）、一次失败的校验让什么保持原样、迁移任务为什么每次都报 changed。一个决定的历史——发现它的那次演练、记录它的那份文档——留在那份记录里，从它所解释的小节链接一次。

## 考虑过的替代方案

**按关注点拆任务文件，带标签引入。** 每个关注点一个文件，条件写在 `import_tasks` 那一行，再用 `--skip-tags` 跳过关注点。维护者选择把所有任务留在这一个 playbook 里：部署一共二十五个任务，发布路径在一个地方就能读完，拆开却要为一个目录、一个 handlers 文件和一套标签词汇买单，而每个文件只有三到五个任务。

**用 roles，照 ops 仓库部署服务的方式。** roles 回答的是很多服务在很多主机上的复用；这个仓库是把一个服务部署到每个环境的一台主机。role 会把 `templates/` 和 `files/` 挪到 `roles/` 下，按路径匹配的门禁、门禁脚本和所有写了这些路径的文档都要跟着挪，换不回任何复用。

**每个可选层一个 playbook。** 发布路径不再带着灾备任务，代价是灾备层每次改动都要多记一条命令，而且一台主机可能没跑它就被部署了。token 同步被从 `deploy.yml` 里拆出去是因为机器边界，不是因为篇幅；这里没有边界。

**在单个文件里用带标签的 block。** 具名 block 能让每个关注点在输出里占一行、有自己的标签。但它给每个任务加一层嵌套和一个 `tasks:` 间接层，而在开关只写一次之后，一个 block 能装的不过是三四个本来就共享同一个单词条件的任务。

**每个环境显式写 `archival_enabled: true`。** 开关成了写进各环境 `vars.yml` 的决定，而不是从 vault 推导出的事实。这会改变三份文档描述的设置顺序；在密钥入库之前把开关打开，换来的是一次跳过灾备层的绿色部署变成一个模板错误。推导方式保留，变的只是它写在哪里。

## 验收标准

- `deploy.yml` 包含全部部署任务；`devops/ansible/` 下没有 `roles/` 或 `tasks/` 目录。
- `archival_enabled` 只在 `group_vars/all.yml` 定义一次，没有别的文件再展开这一层的启用条件。
- 任务顺序、每个模板任务的 `validate`、`-e target=` 契约和 `--check --diff` 行为不变。
- 模板门禁的各场景照常渲染，[静态检查](../process/2026-12-18-ansible-deployment-gates.zh.md)在已提交的库存上通过。

## 风险

**夹具里带着推导的第二份副本。** `scripts/check-ansible-templates.py` 用普通值渲染，所以它的基础夹具要设 `archival_enabled`，两个灾备场景再覆盖它。静态检查对着真值表求值真实的推导，这正是让那份副本保持老实的办法。

**删减注释可能丢掉一条约束。** 这次重写保留每一条关于顺序和校验的陈述，只去掉叙事；评审这次改动时，就按这条规则去读 diff。
