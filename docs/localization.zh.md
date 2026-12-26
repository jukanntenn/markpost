# 本地化

[English](localization.md) | 中文

markpost 在链路两侧都说四种 locale：后端按请求的 `Accept-Language` 头解析服务端消息，前端在浏览器里用 next-intl 渲染自己的消息。本页拥有语言集合、后端消息源模式、前端消息目录与检测，以及两侧之间的契约。错误渲染本身见 [errors.zh.md](errors.zh.md)，客户端引导见 [frontend.zh.md](frontend.zh.md)。

## 语言集合

| 标签      | 语言             | 默认 |
| --------- | ---------------- | ---- |
| `en`      | 英语             | ✅   |
| `zh-Hans` | 简体中文         |      |
| `zh-Hant` | 繁体中文（台湾） |      |
| `ja`      | 日语             |      |

- 两侧标签一致，均采用 BCP 47；请求携带区分字形的 `zh-Hans` / `zh-Hant`，从不使用不区分字形的 `zh`。
- 英语处处是回退语言：缺失或不支持的语言一律解析为 `en`。
- 新增一种 locale 要同时改两棵树：新增 `backend/locales/<tag>.toml`，在 `backend/cmd/server/main.go` 的 bundle `AcceptLanguage` 列表里加入该标签，并新增 `frontend/src/i18n/locales/<tag>.json` 且在 `frontend/src/i18n/constants.ts` 的 `availableLocales` 中登记。

## 后端消息

后端 locale 文件是 `backend/locales/` 下的 TOML 表，每种 locale 一个（`en.toml`、`ja.toml`、`zh-Hans.toml`、`zh-Hant.toml`），以消息 ID 为键，文本放在 `other` 字段。

- bundle 在 `backend/cmd/server/main.go` 中注册为 Gin 中间件：根目录 `./locales`，TOML 格式，`AcceptLanguage` 为英语、简体中文、繁体中文、日语，默认语言为英语。
- locale 检测读取 `Accept-Language`；缺少该头或语言不受支持时回退到英语。

### 双消息源

消息有两个协同的来源：

| 来源                          | 内容                                              | 角色       |
| ----------------------------- | ------------------------------------------------- | ---------- |
| Go 代码里的 `ErrCode.Message` | 带 ID 与英文 `Other` 文本的 `i18n.Message` 字面量 | 权威回退   |
| locale TOML 文件              | 每个消息 ID 一张表，存放译文                      | 非英语译文 |

- 代码内嵌的英文文本是权威回退；`en.toml` 镜像相同的 ID 与英文文本，让 bundle 对每条消息都有英文条目。
- 一个消息 ID 对应一条消息：代码里的 `ID` 与每个 locale 文件中的表名必须完全一致。缺少表项时回退到英文，而不是报错。
- 占位符采用 Go `text/template` 语法（`{{.Field}}`、`{{.Min}}`），由调用方传入的模板数据填充。

### 渲染

- `apierr` 是唯一的错误渲染入口：它以错误码自带的消息作为 `DefaultMessage`、以错误的模板数据调用本地化器，查找结果为空时回退到错误码内嵌的英文文本。回退顺序为请求的 locale、默认语言（`en`）、代码内嵌的 `DefaultMessage`，最后是错误码的 `Other` 文本；渲染永不失败。
- 校验类字段错误把每个 `FieldDetail` 交给它自己的 `ErrCode` 与模板渲染；模板数据携带 `Field`、`Param` 以及错误码的占位符名（例如 `Min`）。
- 非校验类错误码通过 `Error.Data` 携带动态模板数据（例如锁定分钟数）。
- 返回人类可读的成功或提示消息的处理器，用同一个本地化器加内联默认消息与消息 ID 解析，登出响应是当前的实例。

### 消息 ID

全部小写加下划线，按功能前缀分组：

| 类别           | 模式                     | 示例                                                       |
| -------------- | ------------------------ | ---------------------------------------------------------- |
| 错误消息       | `error.<code>`           | `error.invalid_credentials`、`error.not_found`             |
| 字段校验消息   | `error.validation_<tag>` | `error.validation_required`、`error.validation_min_length` |
| 成功与提示消息 | `<feature>.<action>`     | `auth.logout_success`                                      |
| 健康检查       | `health.<key>`           | `health.running`                                           |

成功消息不带 `error.` 前缀。

新增一条后端消息：在其所属领域错误文件的 `ErrCode` 上声明 `i18n.Message` 字面量（ID 加英文文本），再把同一 ID 的译文加到全部四个 locale 文件。`backend/internal/api/rest/v1/common.go` 里的 `tagRegistry` 把校验器标签映射到错误码与占位符名；新增校验规则只需在那里加一项。

## 前端消息

- next-intl 以纯客户端模式运行：`NextIntlClientProvider` 从客户端 provider 接收 locale 与消息。没有 `getRequestConfig`、没有 `i18n/request.ts`，也没有服务端的 `getLocale()` / `getMessages()`；这些仅限服务端的 API 在静态导出下不可用（见[静态导出决策](../.agents/rfcs/implemented/architecture/2026-07-15-frontend-static-export.zh.md)）。
- 目录：`frontend/src/i18n/locales/` 下每种 locale 一个 JSON 文件，按命名空间分组的嵌套对象，每种 locale 约 720 个键。`en.json` 是基线，其余三份手工同步维护。
- `frontend/src/i18n/locales.test.ts` 守卫目录：每条消息都必须能在其 locale 下解析为 ICU MessageFormat，四个文件的键集合必须完全相同。
- 键以点号分隔并带功能命名空间前缀，与路由和组件对应（`dashboard.*`、`delivery.*`、`admin.*`、`login.*`、`common.*`、`landing.*`、`network.*` 等）。组件用 `useTranslations(namespace?)` 读取；`useLocale()` 返回当前 locale。

### 检测与持久化

- `frontend/src/utils/i18n.ts` 中的检测顺序：先读 `localStorage` 中键 `locale` 下的已存偏好；再拿 `navigator.languages` 与受支持标签匹配（`zh-CN` / `zh-SG` → `zh-Hans`，`zh-TW` / `zh-HK` / `zh-MO` → `zh-Hant`，`en*` → `en`，`ja*` → `ja`）；最后回退到 `en`。
- 偏好只存放在 `localStorage` 中，不写 cookie，因为后端从 `Accept-Language` 头读取 locale。

### 客户端引导

- 切换或加载 locale 会动态导入该 locale 的 JSON 分块（`loadMessages`）。在首个分块解析完成之前，`LocaleProvider` 渲染 `AppShellSkeleton`，因此任何 `useTranslations` 调用都不会在空消息上运行。
- 应用消息时会把 locale 发布到 `frontend/src/i18n/current.ts`、把消息包发布到 `frontend/src/i18n/messages.ts`，并设置 `document.documentElement.lang`。非 React 的 API 客户端读取 locale 槽位来发送 `Accept-Language`，读取消息槽位（`tClient`）来生成客户端构造的 `network_error` / `timeout` / `parse_error` 文案。

## 前后端契约

| 维度     | 规则                                                                                           |
| -------- | ---------------------------------------------------------------------------------------------- |
| 语言集合 | 两侧一致：`en`、`zh-Hans`、`zh-Hant`、`ja`                                                     |
| 标签     | 两侧一致的 BCP 47 标签                                                                         |
| 语言传递 | 前端 API 客户端在每个请求上发送 `Accept-Language: <当前 locale>`；后端按该头翻译错误与提示消息 |
| 键风格   | 两侧都是点号分隔的功能前缀（前端 `login.username`，后端 `error.invalid_credentials`）          |

用户选择语言，选择被存入 `localStorage`，API 客户端读取当前 locale 槽位，每个请求携带 `Accept-Language`，后端便以该语言返回消息。
