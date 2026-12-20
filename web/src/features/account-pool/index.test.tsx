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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, test, vi } from 'vitest'

import * as channelApi from '@/features/channels/api'

import { AccountPool } from './index'

vi.mock('@/features/channels/api', async (importOriginal) => {
  const actual = await importOriginal<typeof channelApi>()
  return {
    ...actual,
    getCodexPoolAccounts: vi.fn(),
    getCodexPoolProxy: vi.fn(),
    updateCodexPoolProxy: vi.fn(),
    createCodexPoolAccount: vi.fn(),
    getCodexAccountUsage: vi.fn(),
    getCodexAccountResetCredits: vi.fn(),
    resetCodexAccountUsage: vi.fn(),
    refreshCodexPoolAccount: vi.fn(),
    verifyCodexPoolAccount: vi.fn(),
    updateCodexPoolAccountStatus: vi.fn(),
    deleteCodexPoolAccount: vi.fn(),
  }
})

const account = {
  id: 21,
  name: 'Legacy',
  status: 1,
  priority: 1,
  group: 'default',
  models: 'gpt-5*',
  email: 'legacy@example.com',
  expired: '',
  valid: true,
}

beforeEach(() => {
  vi.mocked(channelApi.getCodexPoolAccounts).mockResolvedValue({
    success: true,
    data: { items: [account], total: 1 },
  })
  vi.mocked(channelApi.getCodexPoolProxy).mockResolvedValue({
    success: true,
    data: { proxy: 'http://127.0.0.1:7890' },
  })
  vi.mocked(channelApi.updateCodexPoolProxy).mockResolvedValue({
    success: true,
  })
  vi.mocked(channelApi.verifyCodexPoolAccount).mockResolvedValue({
    success: true,
  })
  vi.mocked(channelApi.getCodexAccountUsage).mockResolvedValue({
    success: true,
    data: {
      plan_type: 'plus',
      rate_limit: {
        allowed: true,
        limit_reached: false,
        primary_window: { used_percent: 25 },
        secondary_window: { used_percent: 60 },
      },
    },
  })
})

function renderPage() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  return render(
    <QueryClientProvider client={client}>
      <AccountPool />
    </QueryClientProvider>
  )
}

describe('account pool', () => {
  test('shows migrated account identity, quota and status without exposing credentials', async () => {
    const { container } = renderPage()
    expect(await screen.findByText('legacy@example.com')).toBeInTheDocument()
    expect(await screen.findByText('25%')).toBeInTheDocument()
    expect(screen.getByText('60%')).toBeInTheDocument()
    expect(screen.getByText('plus')).toBeInTheDocument()
    expect(container.textContent).not.toContain('access_token')
    expect(container.textContent).not.toContain('refresh_token')
  })

  test('marks banned and email-verification accounts in red at their rows', async () => {
    vi.mocked(channelApi.getCodexPoolAccounts).mockResolvedValue({
      success: true,
      data: {
        items: [
          {
            ...account,
            id: 31,
            email: 'banned@example.com',
            status: 3,
            disabled_reason: 'Account banned',
            auth_status: 'banned',
          },
          {
            ...account,
            id: 32,
            email: 'verify@example.com',
            auth_status: 'email_verification_required',
            verification_type: 'email',
            has_totp: true,
          },
        ],
        total: 2,
      },
    })
    renderPage()

    const banned = await screen.findByText('Account banned')
    expect(banned).toHaveClass('text-destructive')
    expect(screen.getByText('Disabled')).toBeInTheDocument()
    const verification = screen.getByText('Email verification required')
    expect(verification).toHaveClass('text-destructive')
  })

  test('submits the email verification code for a pending account', async () => {
    const user = userEvent.setup()
    vi.mocked(channelApi.getCodexPoolAccounts).mockResolvedValue({
      success: true,
      data: {
        items: [
          {
            ...account,
            id: 32,
            email: 'verify@example.com',
            auth_status: 'email_verification_required',
            verification_type: 'email',
            has_totp: true,
          },
        ],
        total: 1,
      },
    })
    renderPage()

    const input = await screen.findByLabelText('Verify email code')
    await user.type(input, '123456')
    await user.click(screen.getByRole('button', { name: 'Verify' }))
    await waitFor(() =>
      expect(channelApi.verifyCodexPoolAccount).toHaveBeenCalledWith(32, {
        code: '123456',
        kind: 'email',
      })
    )
  })

  test('shows the TOTP verification input and an inline rejection message', async () => {
    const user = userEvent.setup()
    vi.mocked(channelApi.getCodexPoolAccounts).mockResolvedValue({
      success: true,
      data: {
        items: [
          {
            ...account,
            id: 33,
            email: 'totp@example.com',
            auth_status: 'totp_verification_required',
            verification_type: 'totp',
            has_totp: false,
          },
        ],
        total: 1,
      },
    })
    vi.mocked(channelApi.verifyCodexPoolAccount).mockResolvedValue({
      success: false,
      code: 'codex_totp_rejected',
      message_key: 'The TOTP verification code was rejected. Try again.',
      message: 'The TOTP verification code was rejected. Try again.',
    })
    renderPage()

    const input = await screen.findByLabelText('Verify TOTP code')
    await user.type(input, '654321')
    await user.click(screen.getByRole('button', { name: 'Verify' }))
    await waitFor(() =>
      expect(channelApi.verifyCodexPoolAccount).toHaveBeenCalledWith(33, {
        code: '654321',
        kind: 'totp',
      })
    )
    const feedback = await screen.findByRole('alert')
    expect(feedback).toHaveTextContent(
      'The TOTP verification code was rejected. Try again.'
    )
    expect(feedback).toHaveClass('text-destructive')
  })

  test('switches to the reserved WorkBuddy tab and back', async () => {
    const user = userEvent.setup()
    renderPage()
    await screen.findByText('legacy@example.com')
    await user.click(screen.getByRole('tab', { name: 'WorkBuddy' }))
    expect(
      screen.getByText(
        'WorkBuddy account pool is reserved for a future release.'
      )
    ).toBeInTheDocument()
    await user.click(screen.getByRole('tab', { name: 'Codex' }))
    expect(screen.getByText('legacy@example.com')).toBeInTheDocument()
  })

  test('opens global settings and saves the default proxy', async () => {
    const user = userEvent.setup()
    renderPage()
    await screen.findByText('legacy@example.com')
    await user.click(screen.getByRole('button', { name: 'Global settings' }))
    const input = await screen.findByLabelText('Default proxy')
    await waitFor(() => expect(input).toHaveValue('http://127.0.0.1:7890'))
    await user.clear(input)
    await user.type(input, 'http://127.0.0.1:7891')
    await user.click(screen.getByRole('button', { name: 'Save changes' }))
    await waitFor(() =>
      expect(channelApi.updateCodexPoolProxy).toHaveBeenCalledWith(
        'http://127.0.0.1:7891'
      )
    )
  })

  test('counts only accounts whose expiry time has passed', async () => {
    vi.mocked(channelApi.getCodexPoolAccounts).mockResolvedValue({
      success: true,
      data: {
        items: [
          {
            ...account,
            id: 1,
            email: 'expired@example.com',
            expired: '2020-01-01T00:00:00Z',
          },
          {
            ...account,
            id: 2,
            email: 'active@example.com',
            expired: '2999-01-01T00:00:00Z',
          },
        ],
        total: 2,
      },
    })
    renderPage()
    await screen.findByText('expired@example.com')
    expect(screen.getByText('Expired').nextElementSibling).toHaveTextContent(
      '1'
    )
  })

  test('uploads auth.json as a credential without exposing tokens in UI', async () => {
    const user = userEvent.setup()
    vi.mocked(channelApi.createCodexPoolAccount).mockResolvedValue({
      success: true,
    })
    renderPage()
    await screen.findByText('legacy@example.com')
    await user.click(screen.getByRole('button', { name: 'Add account' }))
    const dialog = await screen.findByRole('dialog')
    const input = dialog.querySelector('input[type=file]') as HTMLInputElement
    expect(input).not.toBeNull()
    fireEvent.change(input, {
      target: {
        files: [
          new File(
            [
              JSON.stringify({
                tokens: {
                  access_token: 'secret',
                  account_id: 'id',
                  refresh_token: 'private',
                },
              }),
            ],
            'auth.json'
          ),
        ],
      },
    })
    await waitFor(() =>
      expect(channelApi.createCodexPoolAccount).toHaveBeenCalledWith(
        expect.any(String),
        'auth.json'
      )
    )
    expect(
      vi.mocked(channelApi.createCodexPoolAccount).mock.calls[0][0]
    ).toContain('secret')
    expect(document.body.textContent).not.toContain('secret')
  })
})

test('Account Pool channel form accepts an empty key', async () => {
  const { channelFormSchema, CHANNEL_FORM_DEFAULT_VALUES } =
    await import('@/features/channels/lib/channel-form')
  const result = channelFormSchema.safeParse({
    ...CHANNEL_FORM_DEFAULT_VALUES,
    name: 'Pool',
    type: 66,
    models: 'gpt-5.4',
    group: ['default'],
    key: '',
  })
  expect(result.success).toBe(true)
})

test('account actions open their dialogs', async () => {
  renderPage()
  await screen.findByText('legacy@example.com')
  const user = userEvent.setup()
  await user.click(screen.getByRole('button', { name: 'Usage' }))
  const usageDialog = await screen.findByRole('dialog')
  expect(usageDialog).toBeInTheDocument()
  await user.keyboard('{Escape}')
  await waitFor(() =>
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  )
  expect(
    screen.queryByRole('button', { name: 'Account settings' })
  ).not.toBeInTheDocument()
})
