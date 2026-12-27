# 邮件文章

[English](email-posts.md) | 中文

邮件文章是 markpost 从一封 RFC 5322 邮件（而非 Markdown 文档）创建的文章：包括它的数据模型、接收契约、渲染流水线、页面与飞书卡片。设计缘由见[邮件文章 RFC](../.agents/rfcs/implemented/feature/2026-12-20-email-posts.zh.md)；把 mailrise 接到 markpost 见[邮件通知指南](email-notifications.zh.md)。

## 数据模型

邮件文章是 `posts` 中 `kind = email` 的一行，加上 `post_emails` 中恰好一行以 `post_id` 为键的记录（迁移 `000012_email_posts`；模型在 `backend/internal/domain/post/`）。每篇文章都需要的字段留在 `posts` 上，因此任何读取路径都不必触碰邮件本身。`post_emails` 保存 `user_id`、时间戳、指向 `posts` 与 `users` 的级联外键、页面和卡片要展示的邮件头字段、`notify_type`（`info`、`success`、`warning`、`failure`，默认 `info`，只决定飞书卡片的标题颜色），以及以 lz4 压缩保存在 `raw_mime` 中的原始邮件；保留期清理会把两半一起删除。

`posts.title` 取自去掉首尾空白的 `Subject`，按 `[post] title_max_length` 截断，为空时写作 `(no subject)`；`posts.body` 是摘要——纯文本部分，或把 HTML 部分转为文本，合并空白并去掉表格边框字符，最多 2000 个 rune，超出则加 `…`。

**一封邮件对每个用户只对应一篇文章。** 部分唯一索引 `post_emails_user_message_uidx` 覆盖 `message_id <> ''` 的 `(user_id, message_id)`。接收时先按 Message-ID 查找，遇到两次投递同时越过查找产生的唯一约束冲突时再查一次；无论哪种情况都返回已有文章的 QID，不会重复推送。中继会重试，因此没有 Message-ID 的邮件无法识别，每次都会新建一篇文章。

## 接收

`POST /:post_key` 创建两种文章，位于 Post Key 中间件与 `public_write` 限流之后。处理器先从原始请求字节中读取 `kind`，再绑定其他字段（`backend/internal/api/rest/v1/post.go`）：缺省、`null` 或 `"markdown"` 绑定 `{ title, body }`；`"email"` 绑定 `{ kind, raw, notify_type? }`，其中 `raw` 为 base64 编码的 MIME；其他取值不绑定，并以 `kind` 字段返回 422。两种成功路径都返回 201 `{ id }`。

邮件请求的 422 都带字段错误：`kind` 或 `notify_type` 不是已知取值（`not_one_of`）、缺少 `raw`（`required`）、`raw` 不是标准 base64（`field_violation`）、解码后的邮件超过 `[post] email_max_bytes`（`email_too_large`），或者字节根本不是邮件——没有邮件头或 MIME 头行格式错误（`email_unparseable`）。

部分损坏的邮件（缺少结束边界、传输编码被截断、未知字符集）仍按可读内容解析并保存。接收阶段只读取邮件头字段与摘要（`backend/internal/service/post/email.go` 中的 `parseEmail`，由 `enmime/v2` 解析）：`Subject` 与 `From` 按 RFC 2047 解码，`To` 与 `Cc` 保留「显示名 + 地址」形式，未列出地址时保留原邮件头，`Date` 写入 `sent_at`，`Message-ID` 去掉尖括号。

## 渲染

页面走与 Markdown 文章相同的带缓存路径：缓存未命中时由 `renderEmailResult`（`backend/internal/service/post/post.go`）读取 `post_emails`、执行流水线并缓存结果。ETag 对页面展示的每个字段求哈希，而不仅是 frame 文档，因此发件人或时间变化同样会使它失效。

流水线是 `backend/internal/service/post/email_render.go` 中的 `renderEmail` 与 `prepareEmailHTML`：

1. `enmime/v2` 把保存的邮件解析为邮件头字段、纯文本与 HTML 部分、内联部分与附件。
2. `golang.org/x/net/html` 解析 HTML 部分；嵌套超过 512 个打开元素的标记会使解析失败，回退到纯文本部分。
3. 移除 `<style>` 元素并把其 CSS 留给 frame 文档；`cid:` 引用在预算内变成它所指向内联图片的 data URI，其余 `cid:` 引用被丢弃。
4. 不带 scheme 的链接被丢弃（文内 `#fragment` 链接除外），再由 `bluemonday` 按邮件策略清洗正文；随后给 `<img>` 标签加上 `referrerpolicy="no-referrer"`。

邮件策略在 `UGCPolicy` 的基础上扩展（与 Markdown 策略一样），加入邮件常用的写法：用于已校验 CSS 属性的内联 `style` 属性、`class`、表格与 `font` 的表现型属性、data URI 图片，以及外部链接上的 `target="_blank"` 与 `rel="nofollow noreferrer noopener"`。它跳过 `svg`、`math`、`template` 与 `form` 的内容，从不放行 `script`、`iframe`、表单控件、`meta` 刷新或 `mso-` 厂商前缀声明。

预算：单张内联图片 256 KiB（超限则丢弃，显示 alt 文本），每封邮件内联图片合计 2 MiB（超出部分丢弃）。回退：清洗后为空的 HTML 部分改用纯文本部分；只有纯文本的邮件以 `<pre class="mp-plain">` 展示；无法再解析的已保存邮件在原始邮件下载链接上方显示提示。`GET /:qid?format=raw` 以 `message/rfc822` 附件返回该邮件，文件名为 `<qid>.eml`。

<a id="page"></a>

## 页面

`backend/templates/email.html` 是服务端渲染的公开页面，采用两种文章共用的卡片与外壳（见 [markdown-rendering.md](markdown-rendering.zh.md#page)），不在邮件外面再画自己的框。页面依次是发件人行——首字母头像、名字、地址，以及右对齐的时间、展开发件人/收件人/抄送/日期/Message-ID 详情与原始邮件链接的 `to <recipients>` 一行、主题、邮件。附件不再列出：它们不逐个提供下载。没有发件人时显示 `(no sender)`，没有收件人时显示 `(undisclosed recipients)`。

邮件是一个 `<iframe>` 的 `srcdoc`，其 `sandbox="allow-same-origin allow-popups allow-popups-to-escape-sandbox"`——不含 `allow-scripts`，因此邮件里的脚本不会运行——由 `backend/templates/email.js`（`cmd/buildcss` 构建为 `/static/email.<hash>.js`）按文档高度定高，把以 UTC 渲染的时间按浏览者时区显示，并把排得比 frame 更宽的邮件缩放到刚好放下；frame 自身永不滚动。frame 文档先涂好纸面，排在邮件自身的样式之前——两种主题下都是卡片的表面，从上方头部起笔的位置开始，使用系统无衬线字体——再带上邮件写在 `<body>` 上的样式：`bgcolor`、`text`，以及经与任何内联样式相同的清洗器处理的 `style`，但不含浅色的页面底色，也不含 `display`、`position`、`visibility` 与 `opacity`。frame 自带策略：`default-src 'none'; img-src data: https:; style-src 'unsafe-inline'; script-src 'none'; form-action 'none'; base-uri 'none'`。

邮件跟随主题（`backend/internal/service/post/email_carry.go`）。清洗之后，搬运读到的每种颜色——颜色名、十六进制、`rgb()` 或 `hsl()`，位于样式表、style 属性、`bgcolor` 或 `font color` 中——只要在深色主题下会变，就在原声明之后再写一遍 `light-dark(原色, 搬运色)`：深色文字被提亮并保留色相，浅色表面变暗，浅色线条调暗，其余保持不变。带渐变、背景图、变量颜色或其他颜色函数的邮件按原样显示在浅色纸上（深色主题下仍是浅色），通过 `color-scheme` 或其 meta 声明只为浅色设计的邮件也是如此；带 `prefers-color-scheme` 的邮件保留自己的规则，放在跟随主题的纸面上。页面自身的策略放行外壳与 frame 所需的部分：`default-src 'none'; style-src 'self' 'unsafe-inline'; script-src 'self'; img-src 'self' https: data:; base-uri 'none'; form-action 'none'`；样式在 `backend/templates/post.css` 中。

## 飞书卡片

邮件文章与其他文章一样经推送队列发送。`PostDeliveryService.Send`（`backend/internal/service/delivery/post_delivery.go`）读取邮件部分，`SendCard`（`feishu.go`）构建 card 2.0，其形态由[品牌化的公开页面与邮件卡片 RFC](../.agents/rfcs/implemented/feature/2026-12-26-brand-aligned-post-pages-and-email-card.zh.md)决定：

- `header.icon` 是飞书图标库的信封（`standard_icon`，token 为 `mail_outlined`）。`header.template` 按 `info`、`success`、`warning`、`failure` 分别取 `blue`、`green`、`orange`、`red`，`header.text_tag_list` 带一个同色的标签——INFO、SUCCESS、WARNING 或 FAILURE。
- `header.title` 是主题，`header.subtitle` 是 `Name · address`，两者都是 `plain_text`。
- 一个用 `plain_text` 展示摘要的 `div`，上限 `lines: 5`；邮件列出了收件人时，再跟一个 `div`，其 `fields` 承载 TO 与 CC，每项 `is_short` 且为 `plain_text`。卡片不显示时间：聊天列表已经显示到达时间。
- 一个通栏的 `primary` 按钮 `View full email`，在每张卡片上都通向文章；通道的 `card_link_url` 则是整张卡片所链的地址。
- 一个 `hr`，再跟一个居中的 notation 灰色 `div`，以 `lark_md` 写着 `Powered by [Markpost](<站点地址>)`，站点地址即 `config.SiteURL()`。
- `config.summary.content` 为 `<sender>: <subject>`，最多 80 个 rune，用于聊天列表预览。

邮件中的任何文本都不会使用 `lark_md` 或 `markdown`；落款是卡片上唯一的 `lark_md`，Markdown 文章的卡片保持原有结构。

## 配置

`[post] email_max_bytes` 限制解码后邮件的字节数；默认 32768，`0` 表示不限。
