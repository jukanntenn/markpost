# RFC: 邮件文章

Status: implemented

[English](2026-12-20-email-posts.md) | 中文

## Problem

机器邮件——Grafana 告警、CI 结果、备份报告——经 mailrise 这个 SMTP 转 apprise 的网关到达飞书。apprise 的飞书插件把 HTML 邮件转成纯文本，再以文本消息发送，于是表格排版的告警到飞书后成了一片空行。纯文本邮件在同一条链路上阅读效果很好，必须继续沿用。markpost 已经能把一篇 Markdown 文档变成渲染后的页面，并发送一张链接到该页面的飞书卡片，但它此前无法接收一封邮件；而 mailrise 与 apprise 是第三方软件，部署方并不分叉它们。

## Decision

一封邮件成为第二种 kind 的文章。[`posts.kind`](../../../../specs/backend/database-schema.zh.md) 取 `markdown`——默认值，也是所有存量行的值——或 `email`；邮件文章把原始邮件及其页面要展示的头部字段保存在一行一一对应的 `post_emails` 记录里，把主题与纯文本摘要放进 `posts.title` 与 `posts.body`，因此列表、搜索、关键词过滤、保留期、删除与投递队列都像对待其他文章一样对待它。[邮件文章规范](../../../../specs/backend/email-posts.zh.md) 是现状参考；下面各段记录的是那份规范无法自行重新推导的内容。

**接收复用文章路由。** `POST /:post_key` 先读取 `kind` 字段：不带该字段、取值为 `null` 或 `markdown` 的请求，按原样绑定并校验；`email` 则绑定 `raw` 中 base64 编码的 RFC 5322 邮件与可选的 `notify_type`。没有第二条路由、第二把密钥或第二个限流器需要配置，早于 kind 出现的调用方不受影响——`backend/internal/api/rest/v1/post_email_test.go` 中的差分测试把十七种请求形态分别送入当前 handler 与 kind 出现之前的绑定逻辑副本，要求两者响应完全一致。

**邮件在展示处解析，而不是在到达处解析。** 接收时只读取头部字段与摘要。页面在每次渲染缓存未命中时解析存储的邮件，走与 Markdown 文章相同的缓存与 singleflight，因此净化器的修复会在已存邮件的下一次未命中时生效，ETag——页面所展示的全部字段的哈希——也随之改变。

**邮件在沙箱 frame 中展示。** `golang.org/x/net/html` 把 HTML 部分重建为树，`bluemonday` 在一份由文章策略派生的策略下净化它：允许取值经过校验的内联 CSS、class 属性以及表格排版使用的表现属性；不允许脚本、frame、表单与带厂商前缀的 Outlook 声明。`<style>` 块移入 frame 文档的 head，`cid:` 图片在固定额度内转为 data URI，不带 scheme 的链接被丢弃。frame 没有 `allow-scripts`，其文档带有自己的 Content-Security-Policy，页面脚本只负责调整 frame 的高度。MIME、树与白名单各自依托一个持续维护的库——`enmime/v2`、`x/net/html`、`bluemonday`——没有手写解析器。

**飞书卡片是一封邮件通知。** 邮件文章的卡片以主题为标题、发件人为副标题、摘要为纯文本（最多五行），在一行小字里给出收件人，标题栏颜色随 `notify_type` 变化。所有取自邮件的字符串都是 `plain_text`，因为 `lark_md` 会把其中的标记解读出来。Markdown 文章的卡片与此前逐字节相同。

**mailrise 通过它自己的扩展点交出邮件。** [`devops/mailrise/markpost_bridge.py`](../../../../devops/mailrise/markpost_bridge.py) 就是 mailrise 的 `import_code` 加载的文件：它子类化内置的 `SimpleRouter`，把 markpost URL 从收件人的 apprise 配置中取出，并把邮件附到一条通知上，该通知指向一个以 `@notify(on="markpost://")` 注册的 apprise 插件。这个插件把邮件投递给 markpost 并报告结果，于是 SMTP 发送方看到的是 `250`，或者一个可以重试的 `450`。不含 markpost URL 的收件人照旧收到通知。mailrise 与 apprise 均未被修改。部署步骤见[邮件通知指南](../../../../docs/email-notifications.zh.md)。

## Alternatives considered

**专用的接收路由 `POST /api/v1/emails`。** 概念验证用的就是它。它为「创建一篇文章」这同一件事增加了第二个入口，附带自己的密钥与限流器，而文章路由本来就已带有 kind 字段。复用那条路由的代价是分两步读取请求体，换来的是只有一份契约。

**把邮件转成 Markdown，存成普通文章。** 表格排版、内联样式、颜色与 `cid:` 图片正是让告警可读的东西，而它们无一能在转换后保留。摘要足以应付列表与搜索——完整邮件从不在这两处出现。

**直接在页面里渲染邮件。** 邮件的样式表以 `body` 为目标并重定义元素样式；放进页面后它们会重设 markpost 外壳的样式，外壳脚本还会与发件方提供的标记共用同一个文档。沙箱 frame 的代价是一个静态资源和一个调高脚本，换来的是邮件拥有自己的一份文档，并处于更严格的策略之下。

**手写 MIME 读取器与 HTML 净化器。** 依赖更少，却恰好落在两个一旦出错就是存储型 XSS 或解析器差异的位置。`enmime`、`x/net/html` 与 `bluemonday` 正是为这件事而维护和测试的。

**在文章之外把邮件建模为独立实体。** 列表、搜索、关键词过滤、保留期清理、带缓存失效的删除与投递队列全都作用于文章。第二个实体会把它们各复制一份，或者用特例把邮件硬接进来；一个 kind 字段只保留一条生命周期。

**在接收时存下净化后的 HTML。** 读取路径上不再需要解析器，但净化器的修复若不做回填就永远到不了已存的邮件。在缓存未命中时解析，意味着每条不可变记录每次未命中只多一次解析。

**为 HTTPS 另设 `markposts://` schema。** 这是 apprise 的惯例（`json://` / `jsons://`），但每个 markpost 地址都得有两种写法，局域网实例仍然是例外。单一 schema 加一条端口规则——未指明 443 以外的端口时用 HTTPS，可用 `?scheme=` 覆盖——让三套部署各只有一种写法。

**桥接文件用 pytest。** 桥接文件只在 mailrise 镜像内运行，该镜像自带 Python 标准库与 apprise，而本仓库自己的 Python 测试用的是 `unittest`。`unittest` 在那里无需安装任何东西即可运行。

## Consequences

在飞书里难以阅读的 HTML 邮件，如今打开是一个渲染后的页面，并有一张卡片链接到它；纯文本邮件在直投链路上原封不动。mailrise 与 apprise 通过拉取镜像升级。一条路由、一把密钥、一条文章生命周期同时服务两种 kind。

代价是：每一封经转投的邮件都会得到一个公开但未列出的页面，所以只有链接持有者可以阅读的邮件才适合放到 markpost 收件人后面；每篇文章多存储一份原始邮件，上限为 `[post] email_max_bytes`（默认 10 MiB），经压缩，并随文章在保留期与删除时一起离开；`enmime/v2` 带来十三个间接依赖模块；邮件策略的 213 个 CSS 属性固定在 bluemonday v1.0.27，升级时需要重新核对；桥接文件深入到 mailrise 的 `SimpleRouter`、`AppriseNotification` 与 `ConfigFileLoader`，因此它针对 digest 固定的 mailrise 镜像做测试，而不在本仓库的 CI 里。

已知限制：嵌套超过 HTML 解析器 512 个开放元素的标记会回退到文本部分；附件只列出、不逐个提供下载——提供的是原始 `.eml`；Outlook 的 `mso-` 条件声明被丢弃；卡片的颜色来自收件地址的 notify type，而不是邮件本身，因此地址相同的 firing 与 resolved 告警颜色相同——从正文读出状态一事延后处理。
