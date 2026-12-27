# Markdown 渲染

[English](markdown-rendering.md) | 中文

Markdown 帖子如何变成经过清洗的 HTML 页面。围绕这条管线的渲染缓存、ETag 与 HTTP 头见 [caching.md](caching.zh.md)；邮件帖子走另一条管线，见 [email-posts.md](email-posts.zh.md)。

## 管线

1. **Markdown 转 HTML** —— goldmark 配 GFM 扩展，开启原始 HTML（`WithUnsafe`）与硬换行（`WithHardWraps`）；默认强调解析器被下面的 CJK 感知解析器替换。
2. **原始文本中和** —— 原始文本与 RCDATA 元素（`script`、`style`、`iframe`、`noscript`、`noframes`、`noembed`、`textarea`、`title`、`xmp`、`plaintext`）的起始 `<` 会被转义，使正文里未闭合的字面标签无法在清洗之前让分词器吞掉余下文档。
3. **清洗** —— bluemonday 的 `UGCPolicy` 允许列表，扩展为允许 GFM 任务列表复选框属性，并对完全限定链接强制 `target="_blank"` 与 `rel="noopener noreferrer"`。script 标签、iframe、事件处理器与非 http(s) URL 方案都会被剥除。
4. **图片 referrer 策略** —— 每个渲染出的 `<img>` 都会带上 `referrerpolicy="no-referrer"`，使带 Referer 允许列表的主机仍能提供内嵌图片。
5. **压缩** —— 清洗后的 HTML 被压缩并填入 `backend/templates/post.html`，其样式表链接携带构建时带指纹的 `post.<hash>.css`。
6. **ETag 与缓存** —— ETag 是压缩后 HTML 的 xxhash64；渲染结果按帖子 QID 缓存，并由 singleflight 合并并发未命中。原始源码读取路径返回 `# <title>\n\n<body>`，拥有独立的缓存变体。

<a id="page"></a>

## 页面

`backend/templates/post.html` 是服务端渲染的公开页面：两种帖子共用的外壳、标题，以及清洗后的正文。外壳是内容上方的 markpost 品牌组合与下方居中的 `Powered by Markpost`；两者都链到 `server.public_url`，未配置时链到项目仓库（`config.SiteURL()`）。页面是 `<html lang="en">`，标题为 `<title> | Markpost`，并以标志作为 favicon。

`backend/templates/post.css` 用 `frontend/src/app/globals.css` 的 Ember Studio token 排布两个帖子页面——暖中性色、陶土橙 `#C2410C` 链接、12px 卡片——使用系统字体栈，卡片宽 `80ch`、高度随内容。它的策略 `default-src 'none'; style-src 'self'; img-src 'self' https:; base-uri 'none'; form-action 'none'` 放行样式表、标志，以及帖子内嵌的图片。邮件帖子的页面在同一外壳里排布自己的内容（[email-posts.md](email-posts.zh.md#page)）。

## CJK 强调

CommonMark 的强调边界规则把 Unicode 标点视为不利于闭合，因此紧跟 CJK 全角标点（例如全角右括号）之后的 `**` 无法闭合，定界符配对错位。`backend/internal/service/post/cjk_emphasis.go` 注册了一个自定义行内解析器，用把全角标点视为中性的 CJK 感知谓词扫描定界符。goldmark 按优先级升序排列行内解析器并取首个命中，因此该解析器注册在优先级 400，低于默认强调解析器的 500；更高的优先级永远不会被执行。

## 已知限制

### 单波浪线删除线

正文里的字面 `~` —— 最常见的是 `~/GitHub` 这类家目录路径 —— 会被解析为删除线定界符。一段里出现两个单波浪线时，它们之间的全部内容会被包进 `<del>`，两个波浪线都被吞掉。这遵循 GFM 规范（§6.5 接受一个或两个波浪线），goldmark 也没有要求 `~~` 的选项；`~~text~~` 正常生效，单波浪线内容则有风险。

已接受的修复方向是：用 GFM 的各子扩展替换 `extension.GFM` 组合，并基于长度为 2 的 `parser.ScanDelimiter` 与导出的删除线 AST 节点及渲染器，替换为双波浪线删除线扩展。帖子在读取时渲染，因此该改动不需要数据迁移。
