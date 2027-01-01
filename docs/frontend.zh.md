# 前端

[English](frontend.md) | 中文

控制台是运行在 React 19 上的 Next.js 16 App Router 应用，以纯静态包导出（`output: "export"`），不带 Node 运行时；Caddy 提供导出的静态文件，并把 API 路径反向代理到 Go 后端（见 [docker.zh.md](docker.zh.md)）。本页拥有静态导出的约束、路由表与守卫架构、状态管理、API 客户端以及 Provider 栈。本地化见 [localization.zh.md](localization.zh.md)，认证流程见 [auth.zh.md](auth.zh.md)，静态导出的决策理由见[其决策记录](../.agents/rfcs/implemented/architecture/2026-07-15-frontend-static-export.zh.md)。

## 静态导出与能力边界

- `frontend/next.config.ts` 无条件固定 `output: "export"`。仅在开发环境（`NODE_ENV !== "production"`）额外挂载 `rewrites()`，把 `/api/v1/*` 与 `/swagger/*` 代理到 `BACKEND_URL`（默认 `http://127.0.0.1:7330`）；生产环境不写该键，因为它一旦出现就会触发静态导出的构建警告，且生产路由属于 Caddy。
- Turbopack 是 Next.js 16 中 `next dev` 与 `next build` 的默认打包器。`next.config.ts` 不含 `webpack` 字段：Next.js 16 在该字段存在时会直接让构建失败。
- 不存在任何 `NEXT_PUBLIC_` 环境变量。这类变量的值在构建时被内联进产物并冻结，会把产物绑死到一个后端地址；客户端改为发送相对路径（`/api/v1/...`），由反向代理按部署决定后端。

| 能力                        | 可用 | 说明                                                              |
| --------------------------- | ---- | ----------------------------------------------------------------- |
| `out/` 中的静态 HTML/CSS/JS | ✅   | 每条路由一个预渲染的 HTML                                         |
| `next/font` 自托管字体      | ✅   | 构建时下载并内嵌                                                  |
| 客户端路由与数据获取        | ✅   | 通过代理发送相对路径请求                                          |
| middleware / proxy          | ❌   | 静态导出不运行服务端                                              |
| API Routes、Server Actions  | ❌   | 所有服务端行为都在 Go 后端                                        |
| 服务端 i18n 组装            | ❌   | 纯客户端 next-intl（见 [localization.zh.md](localization.zh.md)） |
| ISR                         | ❌   | 产物完全静态                                                      |
| `NEXT_PUBLIC_` 运行时变量   | ❌   | 构建时冻结；当前一个也没有使用                                    |

- `next build` 产出 `out/`；运行时镜像把它复制到 `/app/frontend`。`package.json` 没有 `start` 脚本，因为不存在可供 `next start` 使用的 Node 运行时；`pnpm serve` 用于本地预览 `out/`。
- 根布局是只组装字体与 Provider 的服务端组件，不调用任何 next-intl 服务端 API。`frontend/src/app/` 下的页面文件是服务端组件，负责导出元数据并委托给客户端组件；所有交互都在 `'use client'` 组件中。

## 路由与访问控制

| 路径                       | 路由组            | 守卫           | 条件不满足时                                                | 页面                                      |
| -------------------------- | ----------------- | -------------- | ----------------------------------------------------------- | ----------------------------------------- |
| `/`                        | —                 | —              | —                                                           | 着陆页                                    |
| `/login`                   | (auth)            | PublicRoute    | 已登录 → `/dashboard`（或安全的 `?next=` 目标）             | 登录页（已配置的提供商，其次密码）        |
| `/auth/callback`           | —                 | —              | —                                                           | OAuth / OpenID Connect 回调；自行掌管跳转 |
| `/dashboard`               | (dashboard)       | ProtectedRoute | 未登录 → `/login?next=…`                                    | 仪表盘                                    |
| `/posts`                   | (dashboard)       | ProtectedRoute | 未登录 → `/login?next=…`                                    | 帖子列表                                  |
| `/delivery`                | (dashboard)       | ProtectedRoute | 未登录 → `/login?next=…`                                    | 重定向到 `/delivery/channels`             |
| `/delivery/channels`       | (dashboard)       | ProtectedRoute | 未登录 → `/login?next=…`                                    | 渠道列表                                  |
| `/delivery/channel`        | (dashboard)       | ProtectedRoute | 未登录 → `/login?next=…`                                    | 渠道详情，渠道 id 取自 `?id=`             |
| `/delivery/history`        | (dashboard)       | ProtectedRoute | 未登录 → `/login?next=…`                                    | 投递历史                                  |
| `/post-key`                | (dashboard)       | ProtectedRoute | 未登录 → `/login?next=…`                                    | post key                                  |
| `/settings`                | (dashboard)       | ProtectedRoute | 未登录 → `/login?next=…`                                    | 设置                                      |
| `/admin`                   | (dashboard)/admin | AdminRoute     | 未登录 → `/login?next=…`；已登录但非 admin → ForbiddenState | 重定向到 `/admin/dashboard`               |
| `/admin/dashboard`         | (dashboard)/admin | AdminRoute     | 同上                                                        | 管理仪表盘                                |
| `/admin/users`             | (dashboard)/admin | AdminRoute     | 同上                                                        | 用户管理                                  |
| `/admin/posts`             | (dashboard)/admin | AdminRoute     | 同上                                                        | 帖子管理                                  |
| `/admin/audit-logs`        | (dashboard)/admin | AdminRoute     | 同上                                                        | 审计日志                                  |
| `/admin/delivery/channels` | (dashboard)/admin | AdminRoute     | 同上                                                        | 渠道管理                                  |
| `/admin/delivery/history`  | (dashboard)/admin | AdminRoute     | 同上                                                        | 投递历史                                  |

每个提供商都回到唯一的 `/auth/callback` 路由，没有提供商路径段（见 [auth.zh.md](auth.zh.md)）。该路由有意位于 `(auth)` 之外：页面保存会话后自行跳转到目标 `?next=` 页面，而路由组的 `PublicRoute` 守卫会与这次跳转竞争，把用户送到 `/dashboard`。健康检查由后端的 `/api/v1/health` 提供；静态导出不带 API Routes。

### 守卫架构

守卫是声明式且可组合的：`AuthGate` 是唯一的执行器，`PublicRoute`、`ProtectedRoute`、`AdminRoute` 只是薄封装，把 `frontend/src/components/auth/route-configs.ts` 中的路由类配置交给它。

- 每个路由类配置声明 `shouldShow(isAuthenticated, isAdmin)`、`redirectPath`，以及可选的 `withNext`、`showForbidden` 和 `showSpinnerWhen`。
- `AuthGate` 消费 `useAuthGuard`，在持久化的 auth store 完成水合之前渲染 `AppShellSkeleton`。水合后若 `shouldShow` 不成立则重定向；带 `withNext` 时重定向地址附带 `?next=<当前路径>`；若此前刷新失败，还会追加 `reason=session_expired`，登录页据此展示会话过期提示。
- `publicRoute` 重定向到 `/dashboard`；`protectedRoute` 重定向到 `/login`；`adminRoute` 同样带 `withNext` 重定向到 `/login`，但设置了 `showForbidden`，因此已登录的非 admin 看到的是 `ForbiddenState`（带返回仪表盘的操作），而不是被重定向。
- 守卫在布局层挂载：`(auth)/layout.tsx` 包 `PublicRoute`；`(dashboard)/layout.tsx` 用 `ProtectedRoute` 包住 `AppShell`；`(dashboard)/admin/layout.tsx` 包 `AdminRoute`。
- `_hasHydrated` 标志存在的原因是 Zustand persist 从 `localStorage` 异步水合：水合之前 store 的默认空状态看起来像未登录，据此决策会导致重定向闪烁。
- 导航树（`frontend/src/hooks/useNavigation.ts`）由桌面侧栏与移动端抽屉共用；admin 额外获得一个管理分组。

### 安全边界

**客户端守卫只控制 UX，不提供任何安全保证。**

静态导出无法用 middleware 或服务端组件做路由保护，客户端守卫是唯一选项。它之所以足够，是因为前端不携带任何服务端代码：所有数据访问都走后端 REST API，由 JWT 认证与 admin 中间件做权威校验。即使篡改 localStorage 让控制台渲染出外壳，每个请求仍会被后端以 401 或 403 拒绝，不会泄露数据。详见 [auth.zh.md](auth.zh.md) 与 [api.zh.md](api.zh.md)。

### 着陆页

`/` 是无守卫、无数据请求的静态营销页；它只在水合之后读取登录状态，且从不重定向。未登录访客看到「Get started」→ `/login`；已登录访客看到「Open console」→ `/dashboard`。文案位于 `landing.*` 命名空间下。站点页脚包含版权、许可、来自 `package.json` 的发布版本（`frontend/src/lib/site.ts`）以及项目链接；应用外壳的页脚更精简，只带版本与文档/源码链接。

## 状态管理

- 服务端状态使用 TanStack Query（`QueryProvider`，默认 `staleTime` 60 秒）；查询键位于 `frontend/src/lib/api/query-keys.ts`。
- 客户端认证状态是 Zustand store（`frontend/src/stores/auth.ts`），以 `markpost_auth` 为键持久化到 `localStorage`（token、refresh token、user）；它还持有 `_hasHydrated` 标志与 `sessionExpired` 标记。`storage` 事件监听会让 store 重新水合，使其他标签页的令牌轮换或登出得以传播：重放已消费的 refresh token 会触发后端的复用检测。令牌存储的安全考量见 [auth.zh.md](auth.zh.md)。
- `useAuthReady` 派生出 `hasHydrated`、`isAuthenticated`（token 与 user 均在）和 `isAdmin`（`user.role === 'admin'`）。`useProfileSync` 每次页面加载重新拉取一次 profile，避免管理员可改动的字段（vip、role、封禁状态）在持久化快照中长期过期。
- 主题（next-themes）与 toast（base-ui 的 toast 管理器）是独立的小型 store。视觉 token（颜色、字体、圆角）位于 `frontend/src/app/globals.css`，是设计系统的唯一来源。

## API 客户端

`frontend/src/lib/api/base.ts` 提供 `request<T>()`；旁边是各领域的类型化模块，传输类型位于 `frontend/src/types`。

- URL 是相对路径（`/api/v1/...`）；已登录时请求附加 `Authorization: Bearer <token>`，每个调用都带 `Accept-Language: <当前 locale>`（见 [localization.zh.md](localization.zh.md)）。
- 每个请求通过 `AbortController` 设 30 秒超时；超时、网络失败或响应体无法解析都会变成带客户端错误码（`timeout`、`network_error`、`parse_error`）的 `ApiError`，文案取自 `network.*` 目录。
- 401 会触发一次刷新并重试原请求。刷新是单飞的：模块级 promise 在单标签页内去重，Web Lock（`markpost:auth:refresh`）跨标签页串行化；锁内会先从 `localStorage` 重新水合 store，若其他标签页已轮换令牌则跳过本次调用。刷新失败会标记会话过期、本地登出，守卫随即跳转到 `/login?reason=session_expired`。
- 错误响应体映射为 `ApiError`，携带 `code`、`fieldErrors`，以及 429 响应时从 `Retry-After` 头解析出的 `retryAfter`。错误码与文案由 [errors.zh.md](errors.zh.md) 拥有。

## Provider 栈

根布局（`frontend/src/app/layout.tsx`）由外到内包裹应用：

1. `LocaleProvider`：纯客户端 next-intl 引导；在首个消息分块解析前渲染 `AppShellSkeleton`。
2. `QueryProvider`：TanStack Query 客户端。
3. `ThemeProvider`：next-themes（深色 / 浅色 / 跟随系统）。
4. `ToastProvider`：base-ui 的 toast 上下文。

根布局还以 CSS 变量声明三个 `next/font/google` 字体族（Playfair Display、Source Sans 3、Fira Code），它们在构建时自托管。`AppShell`（顶栏、角色化侧栏、页脚）包裹 dashboard 路由组；auth 路由组没有外壳。
