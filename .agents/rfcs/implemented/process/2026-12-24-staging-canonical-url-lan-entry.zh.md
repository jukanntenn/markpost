# RFC: Staging's canonical URL is its LAN entry

Status: implemented

[English](2026-12-24-staging-canonical-url-lan-entry.md) | 中文

## Problem

`public_url` 是 markpost 对外交付的每一个链接的基址:飞书卡片里的文章 URL(`backend/internal/service/delivery/post_delivery.go` 的 `buildPostURL`)、唯一的 CORS 源,以及 OAuth 回调地址(`devops/ansible/templates/config.toml.j2`)。staging 的生产者与投递路径都在内网:mailrise 把 Grafana 的告警邮件转投到 `markpost://<post-key>@markpost.lan.bytehome.fun`,即[邮件通知指南](../../../../docs/email-notifications.zh.md)给 staging 的地址。当 staging 的 `public_url` 指向隧道入口时,每张卡片的链接都要离开内网绕道 VPS,指向的主机却不是邮件抵达的那一个:实例以两个名字对外应答,而被称作规范名的,恰恰不是它的消费者使用的那个。

## Decision

staging 的 `public_url` 是 `https://markpost.lan.bytehome.fun`(`devops/ansible/group_vars/staging/vars.yml`)。它是内网边缘:staging 主机上的 nginx-proxy-manager 用 `*.lan.bytehome.fun` 证书终结 TLS,再转发到发布的 `host_port`,容器继续提供明文 HTTP(`tls_profile: http`)。对各消费者而言:

- **卡片链接**是 `https://markpost.lan.bytehome.fun/<qid>`,在该域名可解析、可路由之处打开:内网与 EasyTier。
- **CORS** 只放行这一个源,以及——gin-contrib/cors 的规则——`Origin` 与所发往的主机名相同的请求;前端对 API 的调用是同源的,因此内网入口在浏览器里照常可用,隧道入口尚存时亦然。
- **OAuth** 在 staging 保持关闭(那里没有 vault 化的 client id),回调地址不参与。
- **部署校验**仍从控制机轮询 `{public_url}`,所以部署 staging 的控制机必须能解析并访问该内网域名。
- **隧道入口**(`https://markpost.bytehome.fun`)在公网边缘于 2026-12-25 退役之前作为别名服务同一个容器;它不是 `public_url` 的值,也没有监控盯着它。[可用性监控](../../../../docs/monitoring.zh.md)盯着内网入口——首页与 `/api/v1/ready`——并自 2026-12-26 起以同样的方式盯着 dev 自己的内网入口(见[按域名接线的可观测性](2026-12-26-observability-wiring-by-name.zh.md))。

## Alternatives considered

- **保留隧道入口作为 `public_url`**(链接在任何网络都能打开)。落选:告警链路端到端都在内网(mailrise → 内网边缘 → staging),每次点击卡片都要离开内网去访问一台近在咫尺的主机,而且实例的规范名与邮件抵达的地址不一致。
- **像 dev 当时的做法那样直接写发布端口**(`http://<内网 IP>:<host_port>`)。落选:环境已有 TLS 入口却给出明文 HTTP 链接;mailrise 的地址用的是域名,这里却是字面 IP——这两条理由在 2026-12-26 把 dev 也带到了它自己的内网入口。

## Consequences

换来:卡片链接在告警邮件自己走的那条路径上解析,实例只有一个规范名。

代价:staging 的链接只在该内网域名可达之处打开:内网与 EasyTier,不含公网;部署 staging 须从能访问该域名的控制机执行。

验证:staging 主机上渲染出的 `config.toml` 在 `[server]` 与 `[cors]` 里都是内网 URL;该配置运行时,发往内网入口、带内网 `Origin` 的请求通过 CORS 中间件,带隧道 Origin 的得到 403,而发往隧道入口、带隧道 Origin 的请求照常通过;playbook 收尾的健康与版本校验对内网 URL 通过;一封经 mailrise 转投的 Grafana 测试通知入库、经 `alert` 渠道投递成功,其文章页在内网 URL 返回 200。
