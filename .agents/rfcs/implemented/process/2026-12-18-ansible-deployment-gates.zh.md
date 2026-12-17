# RFC: Ansible 部署门禁进入 lint 组并跑在合成库存上

Status: implemented

[English](2026-12-18-ansible-deployment-gates.md) | 中文

## 问题

`devops/ansible/` 下的部署有过门禁——语法、模板渲染、compose 形状、Caddyfile 家族——但它们的接线方式，让部署错误真正出现的地方恰好不是门禁看的地方。

**agent 循环从来不跑它们。** 根 `prek.toml` 没有把任何 devops hook 放进 `lint` 组，所以 Stop hook 的 `prek run --group lint --all-files` 只选出 Go、TypeScript 和 JavaScript 的 linter。部署门禁只在提交时和 CI 里才跑，那时工作已经写完。

**没有任何检查管风格和习惯用法。** 没有 yamllint，也没有 ansible-lint，目录的风格取决于最后一个编辑者。在改动之前的目录上量过：yamllint 报两条长行；ansible-lint 报四类共 7 条——那两条长行、两条 `command-instead-of-module`、一条 `no-changed-when`、两条 `run-once`，除一条外都在 `deploy.yml`。

**没有任何检查求值 playbook 在任务之间算出的东西。** `ansible-playbook --syntax-check` 只解析，模板门禁只渲染模板；两者都看不见 `set_fact`、`when:` 条件和 `assert`。[定时任务那次改动](../architecture/2026-12-16-scheduled-jobs-ownership.zh.md)写过一个不是合法 Jinja 的镜像 id 表达式，它的 PR 是把那个任务抽进一个临时 playbook 手工求值才发现的。决定一个可选层跑不跑的条件，第一次被求值是在一次已经到达主机的部署上；模板门禁的夹具又是从 `group_vars` 手抄的，条件和夹具可以各说各话而无人察觉。

**“缺工具”契约有两处例外。** [漂移门禁的记录](2026-12-13-caddyfile-core-and-config-drift-gates.zh.md)规定：工具缺失时本地跳过并提示，在 CI 下失败。`ansible-syntax` 在既没有 `ansible-playbook` 也没有 `uvx` 时直接跳过，完全没有 CI 分支；`grafana-files-tests` 没有 PyYAML 时同样如此。

**没登记的模板照样通过。** `scripts/check-ansible-templates.py` 渲染每一个模板，但只解析列在 `CHECKS` 里的那些；没人登记的模板渲染完就被丢下。

## 决策

在根 `prek.toml` 和它的脚本里做了五处改动。playbook、模板和主机行为都不变；部署文件只为了清掉 lint 基线而改。

**1. 只读的 devops 门禁在 `lint` 组里。** `ansible-templates`、`compose-shape`、`compose-config`、`caddy-validate`、`caddy-purity` 和 `caddy-equivalence` 声明 `groups = ["lint"]`，下面的新 hook 也是。单元测试类 hook（`caddyfiles-tests`、`compose-shape-tests`、`grafana-files-tests`、`backup-script-tests`）保持不分组：测试把守的是一次推送，不是一个回合。

**2. yamllint 和 ansible-lint 在 `devops/ansible` 上运行。** 配置放在仓库根、与 `ansible.cfg` 并列，即 `.yamllint.yml` 和 `.ansible-lint.yml`。prettier 仍是格式的唯一裁决者：它已经裁决的每条规则都设成与它的输出一致，yamllint 承担其余的——长行和没加引号的八进制值。ansible-lint 读的是同一个文件，所以两个工具跑的是同一套规则；注释缩进留给 prettier、八进制值必须加引号，是它对自定义配置提的两项要求，不满足它每次运行都会告警。hook `ansible-lint` 通过 `scripts/check_ansible.py lint` 运行它：离线，覆盖每个 playbook，其中包含 `ansible-playbook --syntax-check`，单独的语法 hook 就此退役。

**3. 静态检查跑在合成库存上。** hook `ansible-static` 运行 `scripts/check_ansible.py vars inventory`。`vars` 给库存建一份一次性副本——`hosts.yml`、`group_vars` 和 `host_vars` 照提交的样子，每个 `!vault` 值换成占位符——再针对 `connection: local` 用 `ansible-playbook` 为每个场景跑一个生成的 playbook。每个生成的 playbook 断言：

- `group_vars/all.yml` 和所在场景环境的 `vars.yml` 里声明的每个变量都能求值，引用未定义的名字就失败；
- `deploy.yml` 里每个 `when:` 条件、`assert` 条件和 `set_fact` 值都能求值；
- 每个开关的值符合所在场景的要求；
- `archival_image_id` 等于它两个构建输入的 sha256。

`inventory` 不经 Ansible 再查三件事：每台库存主机都有一份定义了 `user` 和 `home` 的 `host_vars` 文件；没有孤儿 `host_vars` 文件；每个环境的 `vars.yml` 写的 `env` 就是它自己。

| 场景 | `archival_enabled` | Healthchecks 条件 |
| --- | --- | --- |
| dev，有或没有 B2 密钥对 | false | — |
| staging 或 production，没有 B2 密钥对 | false | — |
| staging 或 production，有 B2 密钥对 | true | — |
| 入库了 ping key 且设了 `healthchecks_ping_url` | — | true |
| 入库了 ping key 但缺 URL | — | false |

Healthchecks 条件就是 playbook 自己的那条断言：入库的 key 没有基础 URL 时拒绝部署。静态检查求值的是这个表达式，不另写一份。

**4. 工具环境由 prek 托管，于是没有静默跳过。** `yamllint`、`ansible-lint` 和 `ansible-static` 是 `language = "python"` 的 hook，带钉死的 `additional_dependencies`：prek 负责建环境，工具不可能缺席，也就不写跳过分支。`grafana-files-tests` 出于同样的原因改从托管的 PyYAML 运行，它的跳过分支随之删除。这是对 [prek 记录](2026-08-12-prek-single-source-of-format-and-lint.zh.md)里优雅跳过规则的收窄，不是推翻：依赖机器上已有工具的 hook 保留那份依赖；工具能由 prek 安装的 hook 不再依赖机器。

**5. 模板要么登记，要么豁免。** `devops/ansible/templates/` 下的模板必须出现在 `CHECKS` 里，或者出现在 `EXEMPT` 映射里并写明由哪个门禁校验；两者都不占的，模板门禁失败。

### 静态检查不做的事

它求值表达式，不判断含义：一个条件写错了但能求值，照样通过。只收割 `deploy.yml`；两个面向 hs1 的 playbook 会比较注册变量，本检查不建模这部分。注册变量用模块结果通常具备的形状来填充，所以一个表达式可能对着一次真实部署不会产生的值求了值。模板门禁继续用它手抄的夹具。

## 考虑过的替代方案

**门禁保持不分组，接受提交时才有反馈。** 零工作量，但 Stop hook 正是 agent 会话读结论的地方；一个只在尝试提交时才跑的门禁，读起来像是提交失败，而不是编辑失败。

**像 ops 仓库的 `scripts/lint.sh` 那样写一个聚合脚本。** 一个入口、一份失败清单，但它重复了 prek 已经承担的角色：[prek 记录](2026-08-12-prek-single-source-of-format-and-lint.zh.md)规定每项检查只在 prek 里声明一次。ops 仓库根本没有 hook，靠约定来执行它的脚本；这里每项检查仍是一个 hook，有自己的文件触发条件和自己的结论行。

**给 devops 的 hook 单开一个 `devops/prek.toml` 项目。** 与四个代码树对称，但这些门禁大多是跨树契约——Caddyfile 包装对照 `docker/caddy/core`，compose 家族对照生产渲染件——必须留在根。把一半 devops hook 留在根的拆分，换来的是根文件短一点，代价是两个地方要找。暂缓。

**molecule，或对真实主机跑 `ansible-playbook --check`。** 能练到真实模块，但需要 SSH 通路和 vault identity，CI 里两者都没有；而这份记录针对的错误是控制端表达式，不需要主机。

**让模板门禁的夹具读合成库存。** 能去掉手抄和手抄带来的漂移，就像 ops 仓库的 `render-check.py` 读真实的 `defaults` 和 `host_vars`。它要动三个门禁脚本，以及共用夹具加载器的 compose 形状检查和 Caddyfile 检查，本身可以独立成立；记为后续项，不并进来。

**对随镜像下发的脚本跑 ruff、shfmt 和 shellcheck。** 定时任务那次改动之前，这个目录下发六个 Python 脚本和一个 shell 脚本；之后唯一随镜像下发的 Python 文件 `backup.py` 有一套十三个用例的单元测试，并且在镜像构建时被编译。给一个干净的文件配一个 linter，是只有依赖没有发现的依赖；等第二个脚本出现、它有活可干时再加。

**靠扩大跳过清单来豁免 lint 发现。** 基线七条里，两条长行折行解决，两处 `command` 调用各加一条 `noqa`；跳过清单里只有 `run-once`——它关心的是 `free` 策略，而这个 playbook 不用它——档位保持 ansible-lint 的默认值。

## 后果

每个回合结束时，Stop hook 都会跑部署门禁，于是在 `devops/ansible/` 下的一次编辑，在会话读其余 lint 结论的地方读到它的结论。代价是时间：ansible-lint 和每个场景一个的生成 playbook 每个回合都跑——八个场景并行，在开发机上约两秒——一台机器上的第一次运行还要建工具环境。单元测试类 hook 不进这个组正是为了这个。

CI 的 lint 任务多建五个环境。Ansible 元包很大；在加上缓存之前，每次 lint 运行都要付下载的代价。

`ansible-lint`、`ansible` 元包和 `yamllint` 都钉死，这样一条新发现的出现是因为目录变了，而不是 linter 变了；升级是一次有意的提交，同时清掉新版本发现的问题。

真值表是手写的。它陈述意图——dev 即使入库了密钥也不跑灾备层——写错的期望就是写错的测试。它很短，每一行只点明它钉住的那一个条件。

合成库存只服务于静态检查；模板门禁继续用它手抄的夹具，让夹具改读这份库存是“考虑过的替代方案”里记下的后续项。

## 验证

- 注入的缺陷会经 hook `ansible-static` 失败：`group_vars/all.yml` 里引用未定义的名字，每个场景都失败；一个求不出值的 `set_fact` 值或 `when:` 条件，让每个触及它的场景失败；`archival_image_id` 不等于其构建输入的 sha256，每个场景都失败；让 dev 打开灾备层的开关，只有“dev 带密钥对”一个场景失败；没有对应主机的 `host_vars` 文件、没有 `user` 和 `home` 的主机、`vars.yml` 写了别的环境的 `env`，各让 `inventory` 失败。
- 一个既没有 `CHECKS` 条目也没有 `EXEMPT` 理由的模板，会让 `ansible-templates` 失败。
- `prek run --group lint --all-files` 会列出只读的 devops 门禁；`yamllint` 和 `ansible-lint` 在 `devops/ansible` 上通过，ansible-lint 报告 yamllint 配置是兼容的。
- `scripts/check_ansible_test.py` 跑在它自己的 hook 上，钉住纯函数部分：vault 占位符、收割、库存发现、生成 playbook 的任务顺序和断言、镜像 id 和写出的库存。
