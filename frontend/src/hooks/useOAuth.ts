import { useState } from 'react'
import { authApi } from '@/lib/api'
import type { OAuthProviderId } from '@/types/auth'

const OAUTH_STATE_KEY = 'oauth_state'
const OAUTH_PROVIDER_KEY = 'oauth_provider'
const OAUTH_NEXT_KEY = 'oauth_next'

// The state a sign-in was started with: which provider, and the state the
// callback must echo back.
export interface OAuthAttempt {
  state: string
  provider: OAuthProviderId
}

// useOAuth implements the same-page redirect sign-in flow (auth.md §3.1-3.3)
// for every provider. startOAuth fetches {url, state} from the backend,
// stores the expected state and the provider in sessionStorage for the
// callback page's second-layer check, then navigates the whole page to the
// provider (no popup). The popup model is deliberately rejected (auth.md
// §3.1) — same-page redirect avoids popup blockers, cross-window messaging,
// and mobile UX problems.
export function useOAuth() {
  const [loading, setLoading] = useState(false)

  // B1.2 #4 intended-URL：发起时把 next 存入 sessionStorage，回调页登录
  // 成功后跳回（K.3 safeNext 把关）。
  const startOAuth = async (provider: OAuthProviderId, next?: string) => {
    setLoading(true)
    try {
      const { url, state } = await authApi.getOAuthUrl(provider)
      sessionStorage.setItem(OAUTH_STATE_KEY, state)
      sessionStorage.setItem(OAUTH_PROVIDER_KEY, provider)
      if (next) sessionStorage.setItem(OAUTH_NEXT_KEY, next)
      window.location.href = url
    } catch (err) {
      setLoading(false)
      throw err
    }
  }

  return { startOAuth, loading }
}

// consumeExpectedOAuthState returns (and clears) the state and provider
// stored before the redirect, used by the callback page for the front-end
// second-layer state check (the backend is the primary defense; auth.md
// §3.3). The provider decides which endpoint completes the sign-in, so a
// callback is only ever posted back to where it started.
export function consumeExpectedOAuthState(): OAuthAttempt | null {
  const state = sessionStorage.getItem(OAUTH_STATE_KEY)
  const provider = sessionStorage.getItem(OAUTH_PROVIDER_KEY)
  sessionStorage.removeItem(OAUTH_STATE_KEY)
  sessionStorage.removeItem(OAUTH_PROVIDER_KEY)
  if (!state || !provider) return null
  return { state, provider: provider as OAuthProviderId }
}

// consumeOAuthNext returns (and clears) the intended-URL stored before the
// provider redirect (B1.2 #4). Falls back to null so the callback page lands
// on /dashboard.
export function consumeOAuthNext(): string | null {
  const next = sessionStorage.getItem(OAUTH_NEXT_KEY)
  sessionStorage.removeItem(OAUTH_NEXT_KEY)
  return next
}
