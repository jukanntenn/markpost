import { Fingerprint } from 'lucide-react'

// Icon-only marker beside usernames for accounts bound to the OpenID Connect
// provider (oidc_sub set) — the counterpart of the GitHub badge. The provider
// is named by the deployment, so the mark is provider-neutral; its title is
// locale-invariant like the GitHub badge's.
export function OidcBadge() {
  return (
    <span
      title="OpenID Connect"
      className="inline-flex shrink-0 text-muted-foreground"
    >
      <Fingerprint className="size-3.5" aria-hidden="true" />
    </span>
  )
}
