/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import type { CustomOAuthProviderInfo, SystemStatus } from '../types'
import { hasOAuthProviders } from './oauth'

export interface RegistrationAvailability {
  local: boolean
  oauth: boolean
}

/**
 * Resolve the custom OAuth provider whose authorization server exposes a
 * human registration page.
 *
 * Custom OAuth providers expose registration at `/register` on the
 * authorization server origin. Built-in providers do not share this
 * convention, so only a single custom provider without built-in providers is
 * considered.
 */
export function getExternalOAuthRegistrationProvider(
  status: SystemStatus | null
): CustomOAuthProviderInfo | null {
  const providers = status?.custom_oauth_providers
  if (providers?.length !== 1) return null
  const hasBuiltInProvider = Boolean(
    status?.github_oauth ||
    status?.discord_oauth ||
    status?.oidc_enabled ||
    status?.linuxdo_oauth ||
    status?.telegram_oauth ||
    status?.wechat_login
  )
  if (hasBuiltInProvider) return null

  const provider = providers[0]
  if (!provider?.authorization_endpoint || !provider.client_id) return null

  try {
    const authorizationUrl = new URL(provider.authorization_endpoint)
    if (
      authorizationUrl.protocol !== 'https:' &&
      authorizationUrl.protocol !== 'http:'
    ) {
      return null
    }
    return provider
  } catch {
    return null
  }
}

/**
 * Build the authorization-server registration URL and carry the complete
 * authorization request through its `redirect` query parameter.
 */
export function buildExternalOAuthRegistrationUrl(
  provider: CustomOAuthProviderInfo,
  state: string,
  redirectUri: string
): string | null {
  if (!state || !redirectUri) return null

  try {
    const authorizationUrl = new URL(provider.authorization_endpoint)
    if (
      authorizationUrl.protocol !== 'https:' &&
      authorizationUrl.protocol !== 'http:'
    ) {
      return null
    }

    authorizationUrl.searchParams.set('client_id', provider.client_id)
    authorizationUrl.searchParams.set(
      'redirect_uri',
      encodeURIComponent(redirectUri)
    )
    authorizationUrl.searchParams.set('response_type', 'code')
    authorizationUrl.searchParams.set('state', state)
    if (provider.scopes) {
      authorizationUrl.searchParams.set('scope', provider.scopes)
    }

    const authorizationQuery = authorizationUrl.searchParams
      .toString()
      .replaceAll('&', '%26')
      .replaceAll('+', '%2B')
    const registrationUrl = new URL('/register', authorizationUrl.origin)
    registrationUrl.search = `?redirect=${authorizationUrl.pathname}?${authorizationQuery}`
    return registrationUrl.toString()
  } catch {
    return null
  }
}

/**
 * Resolve which registration paths the sign-in and sign-up pages may expose.
 * Local registration remains hidden when an administrator disables it, while
 * OAuth registration stays available whenever global registration is enabled.
 */
export function getRegistrationAvailability(
  status: SystemStatus | null
): RegistrationAvailability {
  const globallyEnabled = status?.register_enabled !== false
  const oauthRegisterEnabled =
    status?.oauth_register_enabled ??
    status?.data?.oauth_register_enabled ??
    true

  return {
    local: globallyEnabled && status?.local_registration_disabled !== true,
    oauth: globallyEnabled && oauthRegisterEnabled && hasOAuthProviders(status),
  }
}
