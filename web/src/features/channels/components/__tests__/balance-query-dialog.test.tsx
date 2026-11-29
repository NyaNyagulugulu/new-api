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
*/
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, within } from '@testing-library/react'
import { useEffect } from 'react'
import { expect, test } from 'vitest'

import { channelSchema, type Channel } from '../../types'
import { ChannelsProvider, useChannels } from '../channels-provider'
import { BalanceQueryDialog } from '../dialogs/balance-query-dialog'

function OpenBalanceDialog(props: { channel: Channel }) {
  const { setCurrentRow } = useChannels()
  useEffect(() => {
    setCurrentRow(props.channel)
  }, [props.channel, setCurrentRow])
  return <BalanceQueryDialog open onOpenChange={() => {}} />
}

test('shows each key balance beside the aggregate for a multi-key channel', async () => {
  const channel = channelSchema.parse({
    id: 30,
    type: 60,
    key: '',
    name: 'Multi-key upstream',
    status: 1,
    created_time: 1,
    test_time: 0,
    response_time: 0,
    balance: 5,
    balance_updated_time: 123,
    balance_detail: {
      amount: 5,
      currency: 'USD',
      unlimited: false,
      windows: [],
      keys: {
        '0': { amount: 2, currency: 'USD', unlimited: false, windows: [] },
        '1': { amount: 3, currency: 'USD', unlimited: false, windows: [] },
      },
    },
    channel_info: {
      is_multi_key: true,
      multi_key_size: 2,
      multi_key_polling_index: 0,
      multi_key_mode: 'random',
    },
  })

  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenBalanceDialog channel={channel} />
      </ChannelsProvider>
    </QueryClientProvider>
  )

  const section = await screen.findByRole('region', {
    name: 'Per-key balance',
  })
  expect(within(section).getByText('#1')).toBeVisible()
  expect(within(section).getByText('#2')).toBeVisible()
  expect(within(section).getByText('$2')).toBeVisible()
  expect(within(section).getByText('$3')).toBeVisible()
})
