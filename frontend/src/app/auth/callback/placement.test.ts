import fs from 'node:fs'
import path from 'node:path'
import { describe, expect, it } from 'vitest'

// The OAuth callback owns its own navigation: after a successful sign-in it
// replaces the URL with the intended page (K.3 next). The (auth) route group
// wraps every page in PublicRoute, whose guard redirects an authenticated
// visitor to /dashboard — which raced the callback and dropped the intended
// page. The callback therefore lives outside the group; the route URL is
// unchanged (/auth/callback).
describe('OAuth callback route placement', () => {
  it('is outside the guarded (auth) route group', () => {
    const app = path.resolve(__dirname, '../..')
    expect(fs.existsSync(path.join(app, '(auth)', 'auth'))).toBe(false)
    expect(fs.existsSync(path.join(app, 'auth', 'callback', 'page.tsx'))).toBe(
      true,
    )
  })
})
