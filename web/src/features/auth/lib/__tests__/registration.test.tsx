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
import { render, screen } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import { SignIn } from '../../sign-in'
import { SignUpForm } from '../../sign-up/components/sign-up-form'
import type { SystemStatus } from '../../types'
import {
  buildExternalOAuthRegistrationUrl,
  getExternalOAuthRegistrationProvider,
  getRegistrationAvailability,
} from '../registration'

const status = vi.hoisted(() => ({
  current: null as SystemStatus | null,
}))

vi.mock('@/hooks/use-status', () => ({
  useStatus: () => ({ status: status.current, loading: false, error: null }),
}))

vi.mock('@tanstack/react-router', () => ({
  Link: ({
    to,
    children,
    ...props
  }: {
    to: string
    children: React.ReactNode
  }) => (
    <a href={to} {...props}>
      {children}
    </a>
  ),
  useSearch: () => ({}),
}))

vi.mock('@/features/auth/auth-layout', () => ({
  AuthLayout: ({ children }: { children: React.ReactNode }) => children,
}))

vi.mock('@/features/auth/sign-in/components/user-auth-form', () => ({
  UserAuthForm: () => null,
}))

vi.mock('@/features/auth/hooks/use-auth-redirect', () => ({
  useAuthRedirect: () => ({
    redirectToLogin: vi.fn(),
    handleLoginResult: vi.fn(),
  }),
}))

beforeEach(() => {
  status.current = null
})

const customProvider = {
  id: 1,
  name: 'Example',
  slug: 'example',
  icon: '',
  client_id: 'client-id',
  authorization_endpoint: 'https://example.com/oauth/authorize',
  scopes: 'profile',
}

describe('registration availability', () => {
  it('keeps OAuth registration available when local registration is disabled', () => {
    const status: SystemStatus = {
      register_enabled: true,
      local_registration_disabled: true,
      custom_oauth_providers: [customProvider],
    }

    expect(getRegistrationAvailability(status)).toEqual({
      local: false,
      oauth: true,
    })
  })

  it('keeps local registration available when no OAuth provider is enabled', () => {
    const status: SystemStatus = {
      register_enabled: true,
      local_registration_disabled: false,
    }

    expect(getRegistrationAvailability(status)).toEqual({
      local: true,
      oauth: false,
    })
  })

  it('requires global registration for both local and OAuth sign-up', () => {
    const status: SystemStatus = {
      register_enabled: false,
      local_registration_disabled: false,
      custom_oauth_providers: [customProvider],
    }

    expect(getRegistrationAvailability(status)).toEqual({
      local: false,
      oauth: false,
    })
  })

  it('honors an explicit OAuth registration disable', () => {
    const status: SystemStatus = {
      register_enabled: true,
      local_registration_disabled: true,
      oauth_register_enabled: false,
      custom_oauth_providers: [customProvider],
    }

    expect(getRegistrationAvailability(status)).toEqual({
      local: false,
      oauth: false,
    })
  })

  it('resolves the custom provider for external registration', () => {
    const status: SystemStatus = {
      register_enabled: true,
      local_registration_disabled: true,
      custom_oauth_providers: [
        {
          ...customProvider,
          authorization_endpoint:
            'https://auth.example.com/oauth2/authorize?tenant=public',
        },
      ],
    }

    expect(getExternalOAuthRegistrationProvider(status)?.slug).toBe('example')
  })

  it('does not derive a registration page without a custom provider', () => {
    expect(
      getExternalOAuthRegistrationProvider({
        register_enabled: true,
        github_oauth: true,
      })
    ).toBeNull()
  })

  it('builds the external registration redirect with OAuth parameters', () => {
    expect(
      buildExternalOAuthRegistrationUrl(
        {
          ...customProvider,
          scopes: 'openid profile email',
        },
        'state-token',
        'https://ai.example.com/oauth/example'
      )
    ).toBe(
      'https://example.com/register?redirect=/oauth/authorize?client_id=client-id%26redirect_uri=https%253A%252F%252Fai.example.com%252Foauth%252Fexample%26response_type=code%26state=state-token%26scope=openid%2Bprofile%2Bemail'
    )
  })

  it('links sign-up through the route that starts external registration', () => {
    status.current = {
      register_enabled: true,
      local_registration_disabled: true,
      custom_oauth_providers: [
        {
          ...customProvider,
          authorization_endpoint: 'https://auth.example.com/oauth2/authorize',
        },
      ],
    }

    render(<SignIn />)

    expect(screen.getByRole('link', { name: 'Sign up' })).toHaveAttribute(
      'href',
      '/sign-up'
    )
  })

  it('renders only the OAuth path when local registration is disabled', () => {
    status.current = {
      register_enabled: true,
      local_registration_disabled: true,
      custom_oauth_providers: [customProvider],
    }

    render(<SignUpForm />)

    expect(screen.queryByPlaceholderText('Enter your username')).toBeNull()
    expect(screen.queryByRole('button', { name: 'Create account' })).toBeNull()
    expect(
      screen.getByRole('button', { name: 'Continue with Example' })
    ).toBeInTheDocument()
    expect(screen.queryByText('Or continue with')).toBeNull()
  })
})
