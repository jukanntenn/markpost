# Frontend

English | [中文](frontend.zh.md)

The console is a Next.js 16 App Router application on React 19, exported as a pure static bundle (`output: "export"`) with no Node runtime; Caddy serves the exported files and reverse-proxies API paths to the Go backend ([docker.md](docker.md)). This page owns the static-export constraints, the route table and guard architecture, state management, the API client, and the provider stack. Localization lives in [localization.md](localization.md), authentication flows in [auth.md](auth.md), and the rationale for the static export in [its decision record](../.agents/rfcs/implemented/architecture/2026-07-15-frontend-static-export.md).

## Static export and capability boundary

- `frontend/next.config.ts` pins `output: "export"` unconditionally. Development only (`NODE_ENV !== "production"`) it also attaches `rewrites()` proxying `/api/v1/*` and `/swagger/*` to `BACKEND_URL` (default `http://127.0.0.1:7330`); production withholds the key because its mere presence triggers a static-export build warning, and production routing belongs to Caddy.
- Turbopack is the default bundler in Next.js 16 for both `next dev` and `next build`. `next.config.ts` has no `webpack` field — Next.js 16 fails the build when one is present.
- No `NEXT_PUBLIC_` environment variables exist. Their values are inlined into the bundle at build time and frozen, which would tie the artifact to one backend address; the client sends relative paths (`/api/v1/...`) instead, and the reverse proxy decides the backend per deployment.

| Capability                            | Available | Note                                                       |
| ------------------------------------- | --------- | ---------------------------------------------------------- |
| Static HTML/CSS/JS in `out/`          | ✅        | one prerendered HTML per route                             |
| `next/font` self-hosted fonts         | ✅        | downloaded and embedded at build time                      |
| Client-side routing and data fetching | ✅        | relative-path fetches through the proxy                    |
| middleware / proxy                    | ❌        | a static export runs no server                             |
| API Routes, Server Actions            | ❌        | all server behavior lives in the Go backend                |
| Server-side i18n assembly             | ❌        | pure client next-intl ([localization.md](localization.md)) |
| ISR                                   | ❌        | output is fully static                                     |
| `NEXT_PUBLIC_` runtime variables      | ❌        | frozen at build time; none are used                        |

- `next build` emits `out/`; the runtime image copies it to `/app/frontend`. `package.json` has no `start` script — there is no Node runtime for `next start`; `pnpm serve` previews `out/` locally.
- The root layout is a server component that only assembles fonts and providers and calls no next-intl server API. Page files under `frontend/src/app/` are server components that export metadata and delegate to client components; all interactivity lives in `'use client'` components.

## Routes and access control

| Path                       | Route group       | Guard          | When the condition fails                                                    | Page                                                 |
| -------------------------- | ----------------- | -------------- | --------------------------------------------------------------------------- | ---------------------------------------------------- |
| `/`                        | —                 | —              | —                                                                           | landing page                                         |
| `/login`                   | (auth)            | PublicRoute    | authenticated → `/dashboard` (or the safe `?next=` target)                  | login (configured providers, then password)          |
| `/auth/callback`           | —                 | —              | —                                                                           | OAuth / OpenID Connect callback; owns its navigation |
| `/dashboard`               | (dashboard)       | ProtectedRoute | unauthenticated → `/login?next=…`                                           | dashboard                                            |
| `/posts`                   | (dashboard)       | ProtectedRoute | unauthenticated → `/login?next=…`                                           | post list                                            |
| `/delivery`                | (dashboard)       | ProtectedRoute | unauthenticated → `/login?next=…`                                           | redirects to `/delivery/channels`                    |
| `/delivery/channels`       | (dashboard)       | ProtectedRoute | unauthenticated → `/login?next=…`                                           | channel list                                         |
| `/delivery/channel`        | (dashboard)       | ProtectedRoute | unauthenticated → `/login?next=…`                                           | channel detail, channel id in `?id=`                 |
| `/delivery/history`        | (dashboard)       | ProtectedRoute | unauthenticated → `/login?next=…`                                           | delivery history                                     |
| `/post-key`                | (dashboard)       | ProtectedRoute | unauthenticated → `/login?next=…`                                           | post key                                             |
| `/settings`                | (dashboard)       | ProtectedRoute | unauthenticated → `/login?next=…`                                           | settings                                             |
| `/admin`                   | (dashboard)/admin | AdminRoute     | unauthenticated → `/login?next=…`; authenticated non-admin → ForbiddenState | redirects to `/admin/dashboard`                      |
| `/admin/dashboard`         | (dashboard)/admin | AdminRoute     | same as above                                                               | admin dashboard                                      |
| `/admin/users`             | (dashboard)/admin | AdminRoute     | same as above                                                               | user management                                      |
| `/admin/posts`             | (dashboard)/admin | AdminRoute     | same as above                                                               | post management                                      |
| `/admin/audit-logs`        | (dashboard)/admin | AdminRoute     | same as above                                                               | audit logs                                           |
| `/admin/delivery/channels` | (dashboard)/admin | AdminRoute     | same as above                                                               | channel management                                   |
| `/admin/delivery/history`  | (dashboard)/admin | AdminRoute     | same as above                                                               | delivery history                                     |

Every provider returns to the single `/auth/callback` route — there is no provider path segment ([auth.md](auth.md)). The route sits outside `(auth)` on purpose: its page stores the session and then navigates itself to the intended `?next=` page, and the group's `PublicRoute` guard would race that navigation and send the user to `/dashboard` instead. Health checks come from the backend `/api/v1/health`; a static export ships no API Routes.

### Guard architecture

Guards are declarative and composable: `AuthGate` is the single executor, and `PublicRoute`, `ProtectedRoute`, and `AdminRoute` are thin wrappers that hand it a route-class config from `frontend/src/components/auth/route-configs.ts`.

- Each route-class config declares `shouldShow(isAuthenticated, isAdmin)`, `redirectPath`, and optionally `withNext`, `showForbidden`, and `showSpinnerWhen`.
- `AuthGate` consumes `useAuthGuard` and renders `AppShellSkeleton` until the persisted auth store finishes hydrating. After hydration it redirects when `shouldShow` fails; with `withNext` the redirect carries `?next=<current path>`; when a refresh has failed, `reason=session_expired` is appended and the login page shows an expired-session notice.
- `publicRoute` redirects to `/dashboard`; `protectedRoute` redirects to `/login`; `adminRoute` also redirects to `/login` with `withNext`, but sets `showForbidden`, so an authenticated non-admin sees `ForbiddenState` (with a back-to-dashboard action) instead of a redirect.
- Guards attach at layout level: `(auth)/layout.tsx` wraps in `PublicRoute`; `(dashboard)/layout.tsx` wraps `AppShell` in `ProtectedRoute`; `(dashboard)/admin/layout.tsx` wraps in `AdminRoute`.
- The `_hasHydrated` flag exists because Zustand persist rehydrates from `localStorage` asynchronously: before hydration the store's default empty state looks unauthenticated, and deciding on it would flash a redirect.
- The navigation tree (`frontend/src/hooks/useNavigation.ts`) is shared by the desktop sidebar and the mobile sheet; admins get an extra admin section.

### Security boundary

**Client guards control UX only; they provide no security.**

A static export cannot run middleware or server components for route protection, so client guards are the only option. They suffice because the frontend ships zero server code: every data access goes through the backend REST API, where JWT authentication and admin middleware enforce the authoritative check. With tampered localStorage the console may render a shell, but every request is rejected with 401 or 403 and no data leaks. See [auth.md](auth.md) and [api.md](api.md).

### Landing page

`/` is a static marketing page with no guard and no data requests; it reads auth state only after hydration and never redirects. Signed-out visitors see "Get started" → `/login`; signed-in visitors see "Open console" → `/dashboard`. Copy lives under the `landing.*` namespaces. The site footer carries copyright, license, the release version from `package.json` (`frontend/src/lib/site.ts`), and project links; the app shell has a slimmer footer with the version and docs/source links.

## State management

- Server state is TanStack Query (`QueryProvider`, default `staleTime` 60 seconds); query keys live in `frontend/src/lib/api/query-keys.ts`.
- Client auth state is a Zustand store (`frontend/src/stores/auth.ts`) persisted to `localStorage` under `markpost_auth` (token, refresh token, user); it also holds the `_hasHydrated` flag and a `sessionExpired` marker. A `storage` event listener rehydrates the store so another tab's token rotation or logout propagates — replaying a consumed refresh token would trip the backend's reuse detection. Token storage security is in [auth.md](auth.md).
- `useAuthReady` derives `hasHydrated`, `isAuthenticated` (token and user present), and `isAdmin` (`user.role === 'admin'`). `useProfileSync` refetches the profile once per page load so admin-flipped fields (vip, role, ban state) do not stay stale in the persisted snapshot.
- Theme (next-themes) and toasts (a base-ui toast manager) are small separate stores. Visual tokens — colors, typography, radii — live in `frontend/src/app/globals.css`, the single source for the design system.

## API client

`frontend/src/lib/api/base.ts` provides `request<T>()`; typed domain modules sit beside it, with wire types in `frontend/src/types`.

- The URL is relative (`/api/v1/...`); requests add `Authorization: Bearer <token>` when signed in and `Accept-Language: <current locale>` on every call ([localization.md](localization.md)).
- Each request has a 30-second timeout through `AbortController`; a timeout, network failure, or unparseable body becomes an `ApiError` with a client-side code (`timeout`, `network_error`, `parse_error`) and a message from the `network.*` catalog.
- A 401 triggers one refresh and a retry of the original request. Refreshes are single-flight: a module-level promise deduplicates within a tab, and a Web Lock (`markpost:auth:refresh`) serializes across tabs; inside the lock the store rehydrates from `localStorage` and skips the call when another tab already rotated the token. A failed refresh marks the session expired, logs out locally, and the guards redirect to `/login?reason=session_expired`.
- Error bodies map to `ApiError` carrying `code`, `fieldErrors`, and, for 429 responses, `retryAfter` parsed from the `Retry-After` header. Error codes and messages are owned by [errors.md](errors.md).

## Provider stack

The root layout (`frontend/src/app/layout.tsx`) wraps the application, outermost first:

1. `LocaleProvider` — pure client next-intl bootstrap; renders `AppShellSkeleton` until the first messages chunk resolves.
2. `QueryProvider` — the TanStack Query client.
3. `ThemeProvider` — next-themes (dark / light / system).
4. `ToastProvider` — the base-ui toast context.

The root layout also declares three `next/font/google` families (Playfair Display, Source Sans 3, Fira Code) as CSS variables; they self-host at build time. `AppShell` (top bar, role-based sidebar, footer) wraps the dashboard route group; the auth group has no shell.
