import '@testing-library/jest-dom'
import { describe, expect, it, beforeEach } from 'vitest'
import { waitFor } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { renderWithProviders, mockNavigation } from '@/test/utils'
import { server } from '@/mocks/server'
import { useAuthStore } from '@/stores/auth'
import LoginCallbackPage from './LoginCallbackPage'

beforeEach(() => {
  useAuthStore.setState({
    token: null,
    refreshToken: null,
    user: null,
    _hasHydrated: true,
    sessionExpired: false,
  })
  sessionStorage.clear()
})

// Both providers return to this one route; the provider recorded when the
// sign-in started decides which backend endpoint completes it.
describe('LoginCallbackPage', () => {
  it('completes an OpenID Connect sign-in at the oidc endpoint, passing iss through', async () => {
    const bodies: Array<Record<string, string>> = []
    server.use(
      http.post('/api/v1/oauth/oidc/login', async ({ request }) => {
        bodies.push((await request.json()) as Record<string, string>)
        return HttpResponse.json({
          token: 'oidc-access',
          refresh_token: 'oidc-refresh',
          expires_in: 3600,
          user: { id: 9, username: 'alice', email: 'alice@example.com' },
        })
      }),
      http.post('/api/v1/oauth/login', () =>
        HttpResponse.json({ code: 'unexpected' }, { status: 500 }),
      ),
    )
    sessionStorage.setItem('oauth_state', 'st-1')
    sessionStorage.setItem('oauth_provider', 'oidc')
    sessionStorage.setItem('oauth_next', '/posts')
    const nav = mockNavigation()
    nav.searchParams.set('code', 'c-1')
    nav.searchParams.set('state', 'st-1')
    nav.searchParams.set('iss', 'https://id.example.com')

    renderWithProviders(<LoginCallbackPage />)

    await waitFor(() => expect(nav.replace).toHaveBeenCalledWith('/posts'))
    expect(bodies).toEqual([
      { code: 'c-1', state: 'st-1', iss: 'https://id.example.com' },
    ])
    expect(useAuthStore.getState().token).toBe('oidc-access')
    expect(useAuthStore.getState().user?.username).toBe('alice')
    // The one-time attempt is gone.
    expect(sessionStorage.getItem('oauth_state')).toBeNull()
    expect(sessionStorage.getItem('oauth_provider')).toBeNull()
  })

  it('completes a GitHub sign-in at the GitHub endpoint without iss', async () => {
    const bodies: Array<Record<string, string>> = []
    server.use(
      http.post('/api/v1/oauth/login', async ({ request }) => {
        bodies.push((await request.json()) as Record<string, string>)
        return HttpResponse.json({
          token: 'gh-access',
          refresh_token: 'gh-refresh',
          expires_in: 3600,
          user: { id: 3, username: 'ghuser', email: 'gh@example.com' },
        })
      }),
    )
    sessionStorage.setItem('oauth_state', 'st-2')
    sessionStorage.setItem('oauth_provider', 'github')
    const nav = mockNavigation()
    nav.searchParams.set('code', 'c-2')
    nav.searchParams.set('state', 'st-2')

    renderWithProviders(<LoginCallbackPage />)

    await waitFor(() => expect(nav.replace).toHaveBeenCalledWith('/dashboard'))
    expect(bodies).toEqual([{ code: 'c-2', state: 'st-2' }])
  })

  it('rejects a state that differs from the one it started with', async () => {
    const nav = mockNavigation()
    sessionStorage.setItem('oauth_state', 'expected')
    sessionStorage.setItem('oauth_provider', 'oidc')
    nav.searchParams.set('code', 'c')
    nav.searchParams.set('state', 'forged')

    renderWithProviders(<LoginCallbackPage />)

    await waitFor(() =>
      expect(nav.replace).toHaveBeenCalledWith('/login?error=invalid_state'),
    )
    expect(useAuthStore.getState().token).toBeNull()
  })

  it('treats a callback with no recorded attempt as an invalid state', async () => {
    const nav = mockNavigation()
    nav.searchParams.set('code', 'c')
    nav.searchParams.set('state', 'anything')

    renderWithProviders(<LoginCallbackPage />)

    await waitFor(() =>
      expect(nav.replace).toHaveBeenCalledWith('/login?error=invalid_state'),
    )
  })

  it('carries the backend error code back to the login page', async () => {
    server.use(
      http.post('/api/v1/oauth/oidc/login', () =>
        HttpResponse.json(
          { code: 'oidc_id_token_invalid', message: 'bad token' },
          { status: 401 },
        ),
      ),
    )
    sessionStorage.setItem('oauth_state', 'st-3')
    sessionStorage.setItem('oauth_provider', 'oidc')
    const nav = mockNavigation()
    nav.searchParams.set('code', 'c')
    nav.searchParams.set('state', 'st-3')

    renderWithProviders(<LoginCallbackPage />)

    await waitFor(() =>
      expect(nav.replace).toHaveBeenCalledWith(
        '/login?error=oidc_id_token_invalid',
      ),
    )
  })

  it('a user who declines at the provider lands on a quiet login page', async () => {
    const nav = mockNavigation()
    nav.searchParams.set('error', 'access_denied')
    nav.searchParams.set('state', 'st')

    renderWithProviders(<LoginCallbackPage />)

    await waitFor(() => expect(nav.replace).toHaveBeenCalledWith('/login'))
  })

  it('any other provider error is shown', async () => {
    const nav = mockNavigation()
    nav.searchParams.set('error', 'temporarily_unavailable')

    renderWithProviders(<LoginCallbackPage />)

    await waitFor(() =>
      expect(nav.replace).toHaveBeenCalledWith(
        '/login?error=temporarily_unavailable',
      ),
    )
  })
})
