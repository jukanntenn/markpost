# 邮件通知

[English](email-notifications.md) | 中文

markpost 把一封机器邮件——Grafana 告警、CI 结果、备份报告——变成一个渲染后的页面，以及一张链接到该页面的飞书卡片。邮件由 mailrise 交出：mailrise 配置里写了 markpost 地址的收件人被转投给 markpost，其余收件人照旧收到直投的 apprise 通知。本指南涵盖如何把 mailrise 接到 markpost、markpost 地址、验证与排障。markpost 如何处理这封邮件，见[邮件文章规范](../specs/backend/email-posts.zh.md)；为何这样处理，见[邮件文章 RFC](../.agents/rfcs/implemented/feature/2026-12-20-email-posts.zh.md)。

## 把收件人转到 markpost 之前

- **页面是公开的。** 邮件文章与所有 markpost 文章一样，按其未列出的 URL 提供给任何持有链接的人。只转投链接持有者可以阅读的邮件。
- **飞书卡片来自文章所有者的推送通道。** markpost 地址中的 Post Key 决定哪位用户拥有这篇文章；该用户启用的通道会收到卡片，通道的关键词过滤针对主题匹配。
- **markpost 实例必须包含邮件文章功能。** 不包含该功能的实例会拒绝请求，mailrise 在每次重试时都向发送方应答 `450`。

## markpost 地址

地址是 Apprise URL `markpost://<post-key>@<host>[:<port>]`，其中 `<post-key>` 是控制台里该用户的 Post Key，`<host>` 是 markpost 实例去掉 scheme 之后的公开 URL。

| 实例       | 地址                                              | 原因                        |
| ---------- | ------------------------------------------------- | --------------------------- |
| dev        | `markpost://<post-key>@192.168.5.200:8089`        | 端口不是 443，即为明文 HTTP |
| staging    | `markpost://<post-key>@markpost.lan.bytehome.fun` | 不带端口，即为 HTTPS        |
| production | `markpost://<post-key>@markpost.cc`               | 不带端口，即为 HTTPS        |

`?scheme=http` 或 `?scheme=https` 查询参数可以覆盖端口规则，用于在其他端口上提供 HTTPS、或在 443 上提供 HTTP 的实例。各环境的说明见[部署指南](deployment.zh.md)。

## 接入 mailrise

mailrise 通过它自己的扩展点之一 `import_code` 加载桥接文件，本身不做修改。桥接文件是本仓库中的 [`devops/mailrise/markpost_bridge.py`](../devops/mailrise/markpost_bridge.py)；它针对下面这个 mailrise 镜像测试，因此请按 digest 运行该镜像。

1. 把 `markpost_bridge.py` 放到 mailrise 容器能读取的位置，与 `mailrise.conf` 并列。

   ```yaml
   services:
     mailrise:
       image: yoryan/mailrise:latest@sha256:0b8b1ce3447c83b625c9e8896cd9c3db0205590f92ce4d4adaae69729830f52b
       volumes:
         - ./mailrise.conf:/etc/mailrise.conf:ro
         - ./markpost_bridge.py:/etc/mailrise/markpost_bridge.py:ro
       ports:
         - "8025:8025"
   ```

2. 加载桥接文件，并在每个要转投的收件人下写上 markpost 地址。

   ```yaml
   import_code: "/etc/mailrise/markpost_bridge.py"
   configs:
     grafana:
       urls:
         - markpost://mpk-REPLACE-WITH-POST-KEY@192.168.5.200:8089
     "*@*":
       urls:
         - <the Apprise URL of the direct notification>
   ```

   收件人键沿用 mailrise 自己的地址规则：`grafana` 匹配 `grafana@mailrise.xyz`，本地部分的后缀仍然决定 notify type——`grafana.failure@…` 以 `failure` 到达。一个收件人可以同时列出 markpost 地址与其他 URL；其他 URL 仍会收到直投通知。

3. 重启 mailrise。它会记录 `Discovered a custom router`，随后是 `Loaded configuration with <n> recipient(s)`；无法读取的地址会在启动时以 `Invalid markpost address` 使它停止。

## 验证

在 mailrise 镜像内运行桥接文件的测试，在仓库根目录执行：

```bash
docker run --rm --entrypoint python \
  -v "$PWD/devops/mailrise:/bridge:ro" -w /bridge \
  yoryan/mailrise:latest@sha256:0b8b1ce3447c83b625c9e8896cd9c3db0205590f92ce4d4adaae69729830f52b \
  -m unittest -v markpost_bridge_test
```

经 mailrise 向一个被转投的收件人发送一封邮件；除 `250` 以外的任何应答都会让 `send_message` 抛出异常：

```python
import smtplib
from email.message import EmailMessage

message = EmailMessage()
message["From"] = "Grafana <grafana-alert@example.com>"
message["To"] = "grafana.failure@mailrise.xyz"
message["Subject"] = "[FIRING] Disk almost full"
message.set_content("Disk usage is above 90%.")
message.add_alternative(
    "<html><body><table><tr><td>Disk usage is above <b>90%</b>.</td></tr></table></body></html>",
    subtype="html",
)
with smtplib.SMTP("mailrise.example.com", 8025, timeout=30) as smtp:
    smtp.send_message(message)
```

然后逐跳核对：

1. mailrise 记录 `Markpost stored the message as post <qid>`，发送方得到 `250 OK`。
2. 控制台的文章列表里出现这篇文章，带 `Email` 标记与发件人；它的页面把表格渲染出来，并列出邮件的附件。
3. 飞书收到一张卡片，主题为标题，发件人为副标题，标题栏为红色（`.failure` 后缀），链接到该页面。

## 排障

| 现象                                            | 原因                                                             | 处理                                                                                |
| ----------------------------------------------- | ---------------------------------------------------------------- | ----------------------------------------------------------------------------------- |
| mailrise 启动即退出：`Invalid markpost address` | URL 没有写 Post Key、没有写主机，或 scheme 不是 `http` / `https` | 修正 `mailrise.conf` 中的地址                                                       |
| 发送方收到 `450 failed to send notification`    | markpost 拒绝或未应答：Post Key 错误、邮件超过大小上限、没有响应 | 在 mailrise 的 `Markpost did not take the message` 日志行与 markpost 日志里查看原因 |
| 邮件到达了，但没有飞书卡片                      | Post Key 所属用户没有启用的通道，或关键词过滤排除了该主题        | 新增或启用通道，或调整其过滤表达式                                                  |
| 第二封测试邮件没有出现                          | 它带有与第一封相同的 `Message-ID`，被识别为一次重复投递          | 重新发一封；邮件客户端每次都会生成新的 `Message-ID`                                 |
| 卡片颜色与告警不符                              | 颜色跟随收件地址中的 notify type，而不是邮件内容                 | 在收件人上使用 `.info`、`.success`、`.warning` 或 `.failure` 后缀                   |
| 页面显示的是文本部分而不是 HTML                 | HTML 部分净化后为空，或嵌套超过了解析器能打开的深度              | 用 `?format=raw` 查看邮件；简化模板                                                 |
