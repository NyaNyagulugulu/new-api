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
import { createFileRoute, redirect } from '@tanstack/react-router'

import { createOAuthFlow } from '@/features/auth/api'
import { rememberOAuthLoginRedirect } from '@/features/auth/lib/oauth-callback-mode'
import {
  buildExternalOAuthRegistrationUrl,
  getExternalOAuthRegistrationProvider,
  getRegistrationAvailability,
} from '@/features/auth/lib/registration'
import { SignUp } from '@/features/auth/sign-up'
import { statusQueryOptions } from '@/lib/status-query'
import { useAuthStore } from '@/stores/auth-store'

export const Route = createFileRoute('/(auth)/sign-up')({
  component: SignUp,
  beforeLoad: async ({ context, location }) => {
    const { auth } = useAuthStore.getState()

    // 如果已经有用户信息，说明已登录，注册页对其无意义，跳转到 dashboard
    if (auth.user) {
      throw redirect({ to: '/dashboard' })
    }

    const status = await context.queryClient
      .fetchQuery(statusQueryOptions)
      .catch(() => null)
    if (
      status?.local_registration_disabled === true &&
      !getRegistrationAvailability(status).oauth
    ) {
      throw redirect({ to: '/sign-in' })
    }

    const externalProvider =
      status?.local_registration_disabled === true
        ? getExternalOAuthRegistrationProvider(status)
        : null
    if (externalProvider) {
      const state = await createOAuthFlow(externalProvider.slug, 'login')
      const redirectTo =
        typeof location.search === 'object' &&
        location.search !== null &&
        'redirect' in location.search &&
        typeof location.search.redirect === 'string'
          ? location.search.redirect
          : undefined
      rememberOAuthLoginRedirect(state, redirectTo)
      const externalRegistrationUrl = buildExternalOAuthRegistrationUrl(
        externalProvider,
        state,
        `${window.location.origin}/oauth/${externalProvider.slug}`
      )
      if (!externalRegistrationUrl) {
        throw new Error('Failed to initialize OAuth registration')
      }
      throw redirect({ href: externalRegistrationUrl, replace: true })
    }
  },
})
