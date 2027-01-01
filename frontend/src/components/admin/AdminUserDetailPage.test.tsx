import '@testing-library/jest-dom'
import { beforeEach, describe, expect, it } from 'vitest'
import { screen } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import {
  renderWithProviders,
  mockMatchMedia,
  mockNavigation,
} from '@/test/utils'
import { server } from '@/mocks/server'
import { AdminUserDetailPage } from './AdminUserDetailPage'

// The admin detail page lists how an account can sign in: GitHub, the
// OpenID Connect provider, either, or neither.
const account = (overrides: Record<string, unknown>) => ({
  id: 4,
  username: 'alice',
  name: 'Alice',
  email: 'alice@example.test',
  is_email_verified: true,
  github_id: null,
  oidc_issuer: null,
  oidc_subject: null,
  avatar_url: null,
  role: 'user',
  is_active: true,
  vip: false,
  retention_days: null,
  post_key: 'mpk-test',
  last_login_at: null,
  created_at: '2026-08-09T00:00:00Z',
  ...overrides,
})

function renderDetail(user: ReturnType<typeof account>) {
  server.use(http.get('/api/v1/admin/users/:id', () => HttpResponse.json(user)))
  const nav = mockNavigation()
  nav.searchParams.set('id', String(user.id))
  renderWithProviders(<AdminUserDetailPage />)
}

beforeEach(() => {
  mockMatchMedia()
})

describe('AdminUserDetailPage sign-in row', () => {
  it('names the OpenID Connect provider by its issuer host', async () => {
    renderDetail(
      account({
        oidc_issuer: 'https://pocket.example.test/',
        oidc_subject: 'd48fd26f-1',
      }),
    )
    expect(
      await screen.findByText('Linked to pocket.example.test'),
    ).toBeInTheDocument()
    expect(screen.queryByText('Not linked')).not.toBeInTheDocument()
  })

  it('falls back to the raw issuer when it is not a URL', async () => {
    renderDetail(
      account({ oidc_issuer: 'idp.internal', oidc_subject: 'd48fd26f-1' }),
    )
    expect(
      await screen.findByText('Linked to idp.internal'),
    ).toBeInTheDocument()
  })

  it('lists GitHub and the provider side by side', async () => {
    renderDetail(
      account({
        github_id: 123,
        oidc_issuer: 'https://pocket.example.test',
        oidc_subject: 'd48fd26f-1',
      }),
    )
    expect(await screen.findByText('Linked as #123')).toBeInTheDocument()
    expect(
      screen.getByText('Linked to pocket.example.test'),
    ).toBeInTheDocument()
  })

  it('says so when the account has no provider identity', async () => {
    renderDetail(account({}))
    expect(await screen.findByText('Not linked')).toBeInTheDocument()
  })
})
