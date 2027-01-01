import '@testing-library/jest-dom'
import { describe, expect, it, beforeEach, afterEach, vi } from 'vitest'
import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { renderWithProviders, mockNavigation } from '@/test/utils'
import { server } from '@/mocks/server'
import { useAuthStore } from '@/stores/auth'
import { toastManager } from '@/stores/toast'
import LoginPage from './LoginPage'

const originalLocation = window.location

beforeEach(() => {
  useAuthStore.setState({
    token: null,
    refreshToken: null,
    user: null,
    _hasHydrated: true,
    sessionExpired: false,
  })
  sessionStorage.clear()
  localStorage.clear()
  mockNavigation()
  Object.defineProperty(window, 'location', {
    configurable: true,
    value: { ...originalLocation, href: 'http://localhost/login' },
  })
})

afterEach(() => {
  Object.defineProperty(window, 'location', {
    configurable: true,
    value: originalLocation,
  })
})

const providers = (
  list: Array<{ id: 'github' | 'oidc'; name: string; configured: boolean }>,
) =>
  http.get('/api/v1/oauth/providers', () =>
    HttpResponse.json({ providers: list }),
  )

describe('LoginPage provider buttons', () => {
  it('renders a button per configured provider, named as configured', async () => {
    renderWithProviders(<LoginPage />)

    const oidc = await screen.findByRole('button', {
      name: 'Continue with Pocket ID',
    })
    expect(oidc).toHaveAttribute('data-provider', 'oidc')
    expect(
      screen.getByRole('button', { name: 'Continue with GitHub' }),
    ).toHaveAttribute('data-provider', 'github')
    expect(
      screen.getByText('or sign in with your password'),
    ).toBeInTheDocument()
  })

  it('hides a provider the deployment did not configure', async () => {
    server.use(providers([{ id: 'github', name: 'GitHub', configured: false }]))
    renderWithProviders(<LoginPage />)

    await waitFor(() =>
      expect(screen.queryByRole('alert')).not.toBeInTheDocument(),
    )
    await waitFor(() =>
      expect(
        screen.queryByText('or sign in with your password'),
      ).not.toBeInTheDocument(),
    )
    expect(
      screen.queryByRole('button', { name: /continue with/i }),
    ).not.toBeInTheDocument()
    // The password form stands alone, with no divider left behind.
    expect(screen.getByRole('button', { name: 'Sign in' })).toBeInTheDocument()
    expect(
      screen.queryByText(/sign in with your password/i),
    ).not.toBeInTheDocument()
  })

  it('labels an unnamed OpenID Connect provider generically', async () => {
    server.use(providers([{ id: 'oidc', name: '', configured: true }]))
    renderWithProviders(<LoginPage />)

    expect(
      await screen.findByRole('button', {
        name: 'Continue with OpenID Connect',
      }),
    ).toBeInTheDocument()
  })

  it('starts the OpenID Connect flow at its own endpoint and records the provider', async () => {
    server.use(
      http.get('/api/v1/oauth/oidc/url', () =>
        HttpResponse.json({
          url: 'https://id.example.com/authorize?client_id=x',
          state: 'oidc-state',
        }),
      ),
    )
    renderWithProviders(<LoginPage />)
    const user = userEvent.setup()

    await user.click(
      await screen.findByRole('button', { name: 'Continue with Pocket ID' }),
    )

    await waitFor(() =>
      expect(window.location.href).toBe(
        'https://id.example.com/authorize?client_id=x',
      ),
    )
    expect(sessionStorage.getItem('oauth_state')).toBe('oidc-state')
    expect(sessionStorage.getItem('oauth_provider')).toBe('oidc')
  })

  it('keeps the GitHub flow on the GitHub endpoint', async () => {
    server.use(
      http.get('/api/v1/oauth/url', () =>
        HttpResponse.json({
          url: 'https://github.com/authorize',
          state: 'gh-state',
        }),
      ),
    )
    renderWithProviders(<LoginPage />)
    const user = userEvent.setup()

    await user.click(
      await screen.findByRole('button', { name: 'Continue with GitHub' }),
    )

    await waitFor(() =>
      expect(window.location.href).toBe('https://github.com/authorize'),
    )
    expect(sessionStorage.getItem('oauth_state')).toBe('gh-state')
    expect(sessionStorage.getItem('oauth_provider')).toBe('github')
  })

  it('shows a toast when the flow cannot start, and stays on the page', async () => {
    server.use(
      http.get('/api/v1/oauth/oidc/url', () =>
        HttpResponse.json(
          { code: 'oidc_discovery_failed', message: 'down' },
          { status: 502 },
        ),
      ),
    )
    const add = vi.spyOn(toastManager, 'add')
    renderWithProviders(<LoginPage />)
    const user = userEvent.setup()

    await user.click(
      await screen.findByRole('button', { name: 'Continue with Pocket ID' }),
    )

    await waitFor(() =>
      expect(add).toHaveBeenCalledWith({
        type: 'error',
        title: 'Could not start sign-in. Please try again later.',
      }),
    )
    expect(window.location.href).toBe('http://localhost/login')
    await waitFor(() =>
      expect(
        screen.getByRole('button', { name: 'Continue with Pocket ID' }),
      ).toBeEnabled(),
    )
  })

  it('still signs in with a password when providers are offered', async () => {
    const nav = mockNavigation()
    renderWithProviders(<LoginPage />)
    const user = userEvent.setup()
    await screen.findByRole('button', { name: 'Continue with GitHub' })

    await user.type(
      screen.getByRole('textbox', { name: 'Username' }),
      'testuser',
    )
    await user.type(screen.getByLabelText('Password'), 'password123')
    await user.click(screen.getByRole('button', { name: 'Sign in' }))

    await waitFor(() => expect(nav.push).toHaveBeenCalledWith('/dashboard'))
    expect(useAuthStore.getState().user?.username).toBe('testuser')
  })

  it('explains a provider error it has no message for', async () => {
    const nav = mockNavigation()
    nav.searchParams.set('error', 'server_error')
    renderWithProviders(<LoginPage />)
    // Let the providers query settle before the test ends.
    await screen.findByRole('button', { name: 'Continue with GitHub' })

    expect(screen.getByRole('alert')).toHaveTextContent(
      'Sign-in with the provider failed. Please try again.',
    )
  })

  it('explains a provider that is down', async () => {
    const nav = mockNavigation()
    nav.searchParams.set('error', 'oidc_discovery_failed')
    renderWithProviders(<LoginPage />)
    await screen.findByRole('button', { name: 'Continue with GitHub' })

    expect(screen.getByRole('alert')).toHaveTextContent(
      'Could not reach the sign-in provider. Please try again later.',
    )
  })
})
