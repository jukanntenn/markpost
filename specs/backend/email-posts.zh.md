# 邮件文章

[English](email-posts.md) | 中文

本文档规定邮件文章：markpost 从一封 RFC 5322 邮件而不是一篇 Markdown 文档创建的文章。内容涵盖数据模型、接收契约、渲染管线、页面、飞书卡片与各项限额。设计为何如此，见[邮件文章 RFC](../../.agents/rfcs/implemented/feature/2026-12-20-email-posts.zh.md)；如何把 mailrise 接到 markpost，见[邮件通知指南](../../docs/email-notifications.zh.md)。

## 模型

邮件文章是 `posts` 中 `kind = email` 的一行，加上 `post_emails` 中恰好一行（迁移 `000012_email_posts`；模型在 `backend/internal/domain/post/`）。每篇文章都需要的内容留在 `posts` 上，因此列表、搜索、关键词过滤、保留期清理、删除与投递队列从不读取邮件本身。

| 列            | 来源                               | 说明                                                                                                                                    |
| ------------- | ---------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------- |
| `posts.title` | `Subject`                          | 去除首尾空白，截断到 `[post] title_max_length`；为空时取 `(no subject)`                                                                 |
| `posts.body`  | 文本部分，或由 HTML 部分转出的文本 | 空白折叠为单个空格，表格边框线被去掉；最多 2000 个 rune，超出部分以 `…` 结尾                                                            |
| `post_emails` | 头部字段与邮件                     | `subject`、`from_name`、`from_address`、`to_addrs`、`cc_addrs`、`sent_at`、`message_id`、`notify_type`、`raw_mime`（`bytea`，lz4 压缩） |

`post_emails` 跟随其文章：删除时外键级联，保留期清理同时移除两半。`notify_type` 取 `info`、`success`、`warning`、`failure` 之一，默认 `info`；它只决定飞书卡片标题栏的颜色。

**一封邮件在每位用户下只是一篇文章。** 建在 `(user_id, message_id)` 上的部分唯一索引 `post_emails_user_message_uidx` 覆盖带 Message-ID 的行。接收在存储前先查找这封邮件，遇到唯一约束冲突——两次投递同时越过查找——再查找一次；两种情况下都返回已有文章的 QID，不会二次投递。SMTP 中继在失败后会重试，所以同一封邮件可能到达多次。没有 Message-ID 的邮件无法识别，每次都会被存储。

## 接收

`POST /:post_key` 创建两种 kind 的文章，同受 Post Key 中间件与 `public_write` 限流约束。handler 在绑定其他内容之前先读取 `kind`（`backend/internal/api/rest/v1/post.go`）。

| `kind`                       | 绑定为                                              | 响应         |
| ---------------------------- | --------------------------------------------------- | ------------ |
| 缺省、`null` 或 `"markdown"` | `{ title, body }`，校验方式与此前完全相同           | 201 `{ id }` |
| `"email"`                    | `{ kind, raw, notify_type? }`——`raw` 为 base64 MIME | 201 `{ id }` |
| 其他任何值                   | 不绑定                                              | 422，`kind`  |

| 状态码 | 字段                  | 错误码              | 条件                                                   |
| ------ | --------------------- | ------------------- | ------------------------------------------------------ |
| 422    | `kind`、`notify_type` | `not_one_of`        | 取值不是任何 post kind，或不是任何 notify type         |
| 422    | `raw`                 | `required`          | 缺少 `raw`                                             |
| 422    | `raw`                 | `field_violation`   | `raw` 不是标准 base64                                  |
| 422    | `raw`                 | `email_too_large`   | 解码后的邮件超过 `[post] email_max_bytes`              |
| 422    | `raw`                 | `email_unparseable` | 字节不是一封邮件：没有邮件头部，或 MIME 头部行格式错误 |

部分损坏的邮件——缺少结束边界、传输编码被截断、字符集未知——按能读出的内容解析并被存储。接收时只读取头部字段与摘要（`backend/internal/service/post/email.go` 中的 `parseEmail`）；解析由 `enmime/v2` 完成。`Subject` 与 `From` 按 RFC 2047 解码；`To` 与 `Cc` 存为「显示名 + 地址」，头部列不出地址时按原文存储；`Date` 存为 `sent_at`；`Message-ID` 去掉尖括号。

## 渲染

页面走与 Markdown 文章相同的、带前置缓存的渲染路径：未命中时，`renderEmailResult`（`backend/internal/service/post/post.go`）读取 `post_emails`，执行下面的管线并缓存结果；`RenderPostHTML` 与 `RenderPost` 返回它。ETag 是页面所展示的全部字段的 xxhash，而不只是 frame 文档的，因此发件人或时间变化同样会使它失效。

管线是 `backend/internal/service/post/email_render.go` 中的 `renderEmail` 与 `prepareEmailHTML`：

1. `enmime/v2` 把存储的邮件解析为头部字段、文本与 HTML 部分、内嵌部分与附件。
2. `golang.org/x/net/html` 把 HTML 部分解析为树。嵌套超过解析器 512 个开放元素的标记会导致解析失败，邮件回退到文本部分。
3. 移除树中的 `<style>` 元素，其 CSS 留给 frame 文档使用。
4. 每个 `cid:` 引用，在它指向的内嵌部分是限额内的图片时，被替换为该部分的 data URI；其余 `cid:` 引用一律丢弃。
5. 链接保持原样；不带 scheme 的链接被丢弃，文档内的 `#fragment` 链接除外。
6. `bluemonday` 在邮件策略下净化正文；随后 `<img>` 标签获得 `referrerpolicy="no-referrer"`。

邮件策略与 Markdown 策略一样从 `UGCPolicy` 出发，再加上邮件所用的写法：内联 `style` 属性，声明必须是 213 个经过校验的 CSS 属性之一；`class` 属性；表格元素上的 `bgcolor`、`border`、`cellpadding`、`cellspacing`、`background`、`align` 与 `width`；`font` 上的 `face`、`color` 与 `size`；data URI 图片；以及外部链接上的 `target="_blank"` 与 `rel="nofollow noreferrer noopener"`。它跳过 `svg`、`math`、`template` 与 `form` 的内容，从不允许 `script`、`iframe`、表单控件、`meta` refresh 或带厂商前缀（`mso-`）的声明。

| 限额                   | 取值      | 超限后的效果                      |
| ---------------------- | --------- | --------------------------------- |
| 单张内嵌图片           | 256 KiB   | 不内联；引用被丢弃，显示 alt 文本 |
| 每封邮件的内嵌图片总量 | 2 MiB     | 其余图片被丢弃                    |
| HTML 部分的元素嵌套    | 512       | 不渲染 HTML 部分；展示文本部分    |
| `posts.body` 中的摘要  | 2000 rune | 截断，其后跟 `…`                  |

三重回退保证每封邮件都可读：净化后为空的 HTML 部分改为展示文本部分；只有文本部分的邮件以 `<pre class="mp-plain">` 展示；不再能解析的已存邮件在原始邮件下载链接上方显示一条提示。

`GET /:qid?format=raw` 以 `message/rfc822` 返回存储的邮件，带 `Content-Disposition: attachment`，文件名为 `<qid>.eml`。

## 页面

`backend/templates/email.html` 是服务端渲染的公开页面：发件人首字母、显示名与地址，发送时间，可折叠的 from、to、cc、date 与 Message-ID 块，主题，frame，附件（名称与大小，只列出不提供下载），以及指向原始邮件的链接。发件人有显示名时以名称示人、地址列在其下，否则只显示地址；邮件没有写发件人时显示 `(no sender)`，没有写收件人时显示 `(undisclosed recipients)`。邮件正文是一个 `<iframe>` 的 `srcdoc`，该 frame 带 `sandbox="allow-same-origin allow-popups allow-popups-to-escape-sandbox"`——没有 `allow-scripts`，邮件中的脚本不会运行。frame 文档是完整的，并带有自己的策略：`default-src 'none'; img-src data: https:; style-src 'unsafe-inline'; script-src 'none'; form-action 'none'; base-uri 'none'`。

页面自身的策略放行外壳与 frame 所需的内容：`default-src 'none'; style-src 'self' 'unsafe-inline'; script-src 'self'; img-src https: data:; base-uri 'none'; form-action 'none'`。`backend/templates/email.js`——与样式表一样由 `cmd/buildcss` 构建为 `/static/email.<hash>.js`——按查看者所在时区显示时间，并根据 frame 文档设置 frame 高度。样式位于 `backend/templates/post.css`。

## 飞书卡片

邮件文章与其他文章一样经投递队列投递。`PostDeliveryService.Send`（`backend/internal/service/delivery/post_delivery.go`）读取邮件部分，`SendCard`（`feishu.go`）构建一张 card 2.0：

- `header.title`：主题，`plain_text`。
- `header.subtitle`：`Name · address`，`plain_text`。
- `header.template`：`blue`、`green`、`orange` 或 `red`，对应 `info`、`success`、`warning` 或 `failure`。
- 一个 `div`，以 `plain_text` 展示摘要，上限 `lines: 5`；邮件写明收件人时，随后是一个 notation 灰色的 `div`，给出 `to <recipients>`。卡片不带时间：会话已显示卡片到达的时间，页面按查看者所在时区显示发送时间。
- 渠道配置了 `card_link_url` 时：一条 `hr`，其后是通栏按钮 `View Email`，指向文章。未配置时，卡片本身就是指向文章的链接，没有按钮。
- `config.summary.content`：`<sender>: <subject>`，最多 80 个 rune，供会话列表预览。

来自邮件的文本从不使用 `lark_md` 或 `markdown`。Markdown 文章的卡片保持不变。

## 配置

| 键                       | 默认值     | 含义                                 |
| ------------------------ | ---------- | ------------------------------------ |
| `[post] email_max_bytes` | `10485760` | 解码后邮件的最大字节数；`0` 表示不限 |

## 测试

- `backend/internal/service/post/email_test.go`——解析、拒绝、去重、各回退、净化器的保留与丢弃清单、CID 内联及其额度、ETag、原始来源。
- `backend/internal/infra/post_email_repo_test.go`——事务插入、唯一索引、CHECK 约束、级联删除、列表中的发件人预加载。
- `backend/internal/service/delivery/feishu_email_test.go`——邮件卡片的精确 JSON、notify type 对应的颜色、不变的 Markdown 卡片、有无邮件读取器时的投递路径。
- `backend/internal/api/rest/v1/post_email_test.go`——差分测试，验证不带 `kind` 的请求行为与 kind 出现之前一致，以及邮件请求的成功与错误响应、页面、原始邮件下载。
- `devops/mailrise/markpost_bridge_test.py`——mailrise 桥接文件，在 mailrise 镜像内运行，方法见[邮件通知指南](../../docs/email-notifications.zh.md)。
