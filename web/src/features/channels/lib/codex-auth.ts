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

type JsonObject = Record<string, unknown>

function isJsonObject(value: unknown): value is JsonObject {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

function readString(value: unknown): string {
  return typeof value === 'string' ? value.trim() : ''
}

/**
 * Normalize Codex CLI's nested auth.json or an already-flat credential export
 * into the credential stored on a Codex channel. The file stays in the browser;
 * only the extracted credential is submitted with the channel form.
 */
export function codexAuthFileToChannelKey(raw: string): string {
  let parsed: unknown
  try {
    parsed = JSON.parse(raw)
  } catch {
    throw new Error('Codex auth.json is not valid JSON')
  }
  if (!isJsonObject(parsed)) {
    throw new Error('Codex auth.json must be a JSON object')
  }
  const tokenSource = isJsonObject(parsed.tokens) ? parsed.tokens : parsed
  const accessToken = readString(tokenSource.access_token)
  const accountID = readString(tokenSource.account_id)
  if (!accessToken || !accountID) {
    throw new Error(
      'Codex auth.json is missing tokens.access_token or tokens.account_id'
    )
  }

  const channelKey: Record<string, string> = {
    access_token: accessToken,
    account_id: accountID,
  }
  const idToken = readString(tokenSource.id_token)
  const refreshToken = readString(tokenSource.refresh_token)
  const lastRefresh =
    readString(parsed.last_refresh) || readString(tokenSource.last_refresh)
  const email = readString(parsed.email) || readString(tokenSource.email)
  const expired = readString(parsed.expired) || readString(tokenSource.expired)
  const type = readString(parsed.type) || readString(tokenSource.type)
  if (idToken) channelKey.id_token = idToken
  if (refreshToken) channelKey.refresh_token = refreshToken
  if (lastRefresh) channelKey.last_refresh = lastRefresh
  if (email) channelKey.email = email
  if (expired) channelKey.expired = expired
  if (type) channelKey.type = type

  return JSON.stringify(channelKey)
}
