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
import { describe, expect, test } from 'vitest'

import { codexAuthFileToChannelKey } from '../codex-auth'

describe('Codex auth.json import', () => {
  test('extracts the OAuth credential from Codex CLI auth.json', () => {
    const channelKey = codexAuthFileToChannelKey(
      JSON.stringify({
        auth_mode: 'chatgpt',
        OPENAI_API_KEY: null,
        tokens: {
          id_token: 'id-token',
          access_token: 'access-token',
          refresh_token: 'refresh-token',
          account_id: 'account-id',
        },
        last_refresh: '2026-12-13T12:00:00Z',
      })
    )

    expect(JSON.parse(channelKey)).toEqual({
      access_token: 'access-token',
      account_id: 'account-id',
      id_token: 'id-token',
      refresh_token: 'refresh-token',
      last_refresh: '2026-12-13T12:00:00Z',
    })
  })

  test('accepts a flat Codex credential export', () => {
    const channelKey = codexAuthFileToChannelKey(
      JSON.stringify({
        type: 'codex',
        id_token: 'id-token',
        access_token: 'access-token',
        refresh_token: 'refresh-token',
        account_id: 'account-id',
        last_refresh: '2026-12-13T12:00:00Z',
        email: 'user@example.com',
        expired: '2026-12-23T12:00:00Z',
      })
    )

    expect(JSON.parse(channelKey)).toEqual({
      access_token: 'access-token',
      account_id: 'account-id',
      id_token: 'id-token',
      refresh_token: 'refresh-token',
      last_refresh: '2026-12-13T12:00:00Z',
      email: 'user@example.com',
      expired: '2026-12-23T12:00:00Z',
      type: 'codex',
    })
  })

  test.each([
    ['invalid JSON', '{'],
    ['an empty object', '{}'],
    ['missing access token', '{"tokens":{"account_id":"account-id"}}'],
    ['missing account ID', '{"tokens":{"access_token":"access-token"}}'],
  ])('rejects auth.json with %s', (_case, raw) => {
    expect(() => codexAuthFileToChannelKey(raw)).toThrow()
  })
})
