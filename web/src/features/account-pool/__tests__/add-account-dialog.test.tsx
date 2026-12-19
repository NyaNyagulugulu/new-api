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
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, test, vi } from 'vitest'

import * as channelApi from '@/features/channels/api'

import { AddAccountDialog } from '../components/add-account-dialog'

vi.mock('@/features/channels/api', async (importOriginal) => {
  const actual = await importOriginal<typeof channelApi>()
  return {
    ...actual,
    createCodexPoolAccount: vi.fn(),
    loginCodexPoolAccount: vi.fn(),
  }
})

function renderDialog() {
  const onOpenChange = vi.fn()
  const onAdded = vi.fn()
  const client = new QueryClient({
    defaultOptions: { mutations: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <AddAccountDialog open onOpenChange={onOpenChange} onAdded={onAdded} />
    </QueryClientProvider>
  )
  return { onOpenChange, onAdded }
}

async function fillPasswordForm(
  user: ReturnType<typeof userEvent.setup>,
  options?: { totp?: string }
) {
  await user.click(screen.getByRole('tab', { name: 'Email & password' }))
  await user.type(
    screen.getByRole('textbox', { name: /^Email/ }),
    'user@example.com'
  )
  await user.type(screen.getByLabelText(/^Password/), 'secret-pass')
  if (options?.totp) {
    await user.type(screen.getByLabelText(/^TOTP secret or code/), options.totp)
  }
}

beforeEach(() => {
  vi.clearAllMocks()
  vi.mocked(channelApi.createCodexPoolAccount).mockResolvedValue({
    success: true,
  })
  vi.mocked(channelApi.loginCodexPoolAccount).mockResolvedValue({
    success: true,
    data: { id: 1 },
  })
})

describe('add account dialog', () => {
  test('offers JSON and email/password choices', () => {
    renderDialog()
    expect(screen.getByRole('tab', { name: 'JSON file' })).toBeInTheDocument()
    expect(
      screen.getByRole('tab', { name: 'Email & password' })
    ).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: 'Choose JSON files' })
    ).toBeInTheDocument()
  })

  test('signs in with email and password when TOTP is omitted', async () => {
    const user = userEvent.setup()
    const { onOpenChange, onAdded } = renderDialog()
    await fillPasswordForm(user)
    await user.click(screen.getByRole('button', { name: 'Sign in and add' }))

    await waitFor(() =>
      expect(channelApi.loginCodexPoolAccount).toHaveBeenCalledWith({
        email: 'user@example.com',
        password: 'secret-pass',
      })
    )
    await waitFor(() => expect(onAdded).toHaveBeenCalled())
    expect(onOpenChange).toHaveBeenCalledWith(false)
  })

  test('sends the normalized optional TOTP secret', async () => {
    const user = userEvent.setup()
    renderDialog()
    await fillPasswordForm(user, { totp: 'abcd efgh-ijkl mnop' })
    await user.click(screen.getByRole('button', { name: 'Sign in and add' }))

    await waitFor(() =>
      expect(channelApi.loginCodexPoolAccount).toHaveBeenCalledWith({
        email: 'user@example.com',
        password: 'secret-pass',
        totp_secret: 'ABCDEFGHIJKLMNOP',
      })
    )
  })

  test('sends a current 6-digit TOTP verification code', async () => {
    const user = userEvent.setup()
    renderDialog()
    await fillPasswordForm(user, { totp: '123 456' })
    await user.click(screen.getByRole('button', { name: 'Sign in and add' }))

    await waitFor(() =>
      expect(channelApi.loginCodexPoolAccount).toHaveBeenCalledWith({
        email: 'user@example.com',
        password: 'secret-pass',
        totp_code: '123456',
      })
    )
  })

  test('prompts for TOTP when neither a secret nor a code was entered', async () => {
    vi.mocked(channelApi.loginCodexPoolAccount).mockResolvedValue({
      success: false,
      code: 'codex_totp_required',
      message_key:
        'This account requires a TOTP secret or verification code to sign in.',
    })
    const user = userEvent.setup()
    const { onOpenChange, onAdded } = renderDialog()
    await fillPasswordForm(user)
    await user.click(screen.getByRole('button', { name: 'Sign in and add' }))

    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('TOTP required')
    expect(alert).toHaveTextContent(
      'This account requires a TOTP secret or verification code to sign in.'
    )
    expect(onAdded).not.toHaveBeenCalled()
    expect(onOpenChange).not.toHaveBeenCalledWith(false)
  })

  test('shows the server message when the email or password is rejected', async () => {
    vi.mocked(channelApi.loginCodexPoolAccount).mockResolvedValue({
      success: false,
      code: 'codex_invalid_credentials',
      message_key: 'Invalid email or password',
    })
    const user = userEvent.setup()
    const { onAdded } = renderDialog()
    await fillPasswordForm(user)
    await user.click(screen.getByRole('button', { name: 'Sign in and add' }))

    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('Invalid email or password')
    expect(onAdded).not.toHaveBeenCalled()
  })

  test('rejects invalid TOTP input before calling the login API', async () => {
    const user = userEvent.setup()
    renderDialog()
    await fillPasswordForm(user, { totp: 'not-a-valid-secret!' })
    await user.click(screen.getByRole('button', { name: 'Sign in and add' }))

    expect(
      await screen.findByText(
        'Enter a valid Base32 TOTP secret or 6-digit code'
      )
    ).toBeInTheDocument()
    expect(channelApi.loginCodexPoolAccount).not.toHaveBeenCalled()
  })
})
