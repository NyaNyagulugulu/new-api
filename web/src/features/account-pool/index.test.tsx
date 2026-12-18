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
    createCodexPoolAccount: vi.fn(),
    getCodexUsage: vi.fn(),
    refreshCodexPoolAccount: vi.fn(),
    updateCodexPoolAccountStatus: vi.fn(),
    deleteCodexPoolAccount: vi.fn(),
  }
})

const account = {
  id: 21,
  type: 57,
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
  vi.mocked(channelApi.getCodexUsage).mockResolvedValue({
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
