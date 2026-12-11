'use client'

import { useEffect, useState } from 'react'
import { useSearchParams } from 'next/navigation'
import { backendUrl } from '@/lib/backend'

/**
 * Magic-link landing page. Served at /magic-link (the "(auth)" directory is a
 * route group and contributes no URL segment).
 *
 * Why this navigates instead of fetching:
 *
 *   1. On success the backend does not return JSON: it sets the session cookies
 *      and issues an HTTP redirect, which a fetch() cannot turn into a signed-in
 *      page.
 *   2. When the account has 2FA enabled, the backend redirects to the TOTP
 *      challenge. A fetch cannot honour that either.
 *
 * Handing the browser to the backend handles both: cookies are set on a real
 * navigation (COOKIE_DOMAIN=.trims.app, so they are valid on this origin too),
 * the 2FA hop works because the browser follows it, and the final redirect lands
 * on the dashboard, the same as Google OAuth.
 *
 * Keeping this page in front of the backend, rather than emailing the backend URL
 * directly, also protects the token from link scanners. Corporate mail security
 * (Outlook Safe Links and similar) fetches URLs in incoming mail; pointed at the
 * verify endpoint it would consume the single-use token before the recipient ever
 * clicked. A scanner that does not execute JavaScript loads this page harmlessly.
 */
export default function MagicLinkPage() {
  const searchParams = useSearchParams()
  const [error, setError] = useState('')

  useEffect(() => {
    const token = searchParams.get('token')
    if (!token) {
      setError('This sign-in link is missing its token. Request a new one.')
      return
    }
    // replace(), not assign(): the token should not sit in session history where
    // a Back navigation would re-submit an already-consumed link.
    window.location.replace(backendUrl(`/auth/magic-link/${encodeURIComponent(token)}`))
  }, [searchParams])

  return (
    <div className="flex min-h-[60vh] items-center justify-center px-4">
      <div className="space-y-4 text-center">
        {error ? (
          <>
            <div className="text-3xl text-[var(--danger)]" aria-hidden="true">✕</div>
            <p role="alert" className="text-sm font-medium text-[var(--danger)]">{error}</p>
            <a href="/login" className="inline-block text-sm text-[var(--brand)] hover:underline">
              Back to sign in
            </a>
          </>
        ) : (
          <>
            <div
              className="mx-auto h-8 w-8 animate-spin rounded-full border-2 border-[var(--brand)] border-t-transparent"
              aria-hidden="true"
            />
            <p className="text-sm text-[var(--text-300)]" role="status">Signing you in…</p>
          </>
        )}
      </div>
    </div>
  )
}
