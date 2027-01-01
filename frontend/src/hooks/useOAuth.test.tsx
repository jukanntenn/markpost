import { beforeEach, describe, expect, it, vi } from 'vitest'
import { renderHook, waitFor } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { server } from '@/mocks/server'
import {
  consumeExpectedOAuthState,
  consumeOAuthNext,
  useOAuth,
} from './useOAuth'

const originalLocation = window.location

// jsdom cannot navigate; give the hook a location whose href a test can read.
beforeEach(() => {
  sessionStorage.clear()
  Object.defineProperty(window, 'location', {
    configurable: true,
    value: { ...originalLocation, href: 'http://localhost/login' },
  })
  vi.restoreAllMocks()
})

describe('useOAuth', () => {
  it('stores the state and the provider, then navigates to the provider', async () => {
    server.use(
      http.get('/api/v1/oauth/oidc/url', () =>
        HttpResponse.json({
          url: 'https://id.example.com/authorize?x=1',
          state: 'oidc-state',
        }),
      ),
    )
    const { result } = renderHook(() => useOAuth(), {
      wrapper: ({ children }) => <>{children}</>,
    })

    await result.current.startOAuth('oidc', '/posts?x=1')

    await waitFor(() =>
      expect(window.location.href).toBe('https://id.example.com/authorize?x=1'),
    )
    expect(sessionStorage.getItem('oauth_state')).toBe('oidc-state')
    expect(sessionStorage.getItem('oauth_provider')).toBe('oidc')
    expect(sessionStorage.getItem('oauth_next')).toBe('/posts?x=1')
  })

  it('keeps the page in place and re-enables the button when the start fails', async () => {
    server.use(
      http.get('/api/v1/oauth/url', () =>
        HttpResponse.json(
          { code: 'internal', message: 'boom' },
          { status: 500 },
        ),
      ),
    )
    const { result } = renderHook(() => useOAuth(), {
      wrapper: ({ children }) => <>{children}</>,
    })

    await expect(result.current.startOAuth('github')).rejects.toMatchObject({
      code: 'internal',
    })
    expect(result.current.loading).toBe(false)
    expect(window.location.href).toBe('http://localhost/login')
    expect(sessionStorage.getItem('oauth_state')).toBeNull()
  })
})

describe('consumeExpectedOAuthState', () => {
  it('returns the attempt once and clears it', () => {
    sessionStorage.setItem('oauth_state', 's-1')
    sessionStorage.setItem('oauth_provider', 'github')

    expect(consumeExpectedOAuthState()).toEqual({
      state: 's-1',
      provider: 'github',
    })
    expect(consumeExpectedOAuthState()).toBeNull()
  })

  it('is null when only half an attempt was stored', () => {
    sessionStorage.setItem('oauth_state', 's-1')
    expect(consumeExpectedOAuthState()).toBeNull()
  })

  it('hands out the intended URL once', () => {
    sessionStorage.setItem('oauth_next', '/settings')
    expect(consumeOAuthNext()).toBe('/settings')
    expect(consumeOAuthNext()).toBeNull()
  })
})
