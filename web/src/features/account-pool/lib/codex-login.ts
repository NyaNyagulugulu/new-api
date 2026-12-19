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
import { z } from 'zod'

const TOTP_ALPHABET = /^[A-Z2-7]+$/
const TOTP_CODE = /^\d{6}$/

export type ParsedCodexTOTPInput =
  | { kind: 'empty' }
  | { kind: 'code'; value: string }
  | { kind: 'secret'; value: string }
  | { kind: 'invalid' }

export function parseCodexTOTPInput(
  value: string | undefined
): ParsedCodexTOTPInput {
  const raw = (value ?? '').trim()
  if (raw === '') return { kind: 'empty' }

  const code = raw.replaceAll(/\s+/g, '')
  if (TOTP_CODE.test(code)) return { kind: 'code', value: code }

  const secret = normalizeCodexTOTPSecret(raw)
  if (
    secret.length >= 16 &&
    secret.length <= 256 &&
    secret.length % 2 === 0 &&
    TOTP_ALPHABET.test(secret)
  ) {
    return { kind: 'secret', value: secret }
  }
  return { kind: 'invalid' }
}

export const codexLoginFormSchema = z
  .object({
    email: z
      .string()
      .trim()
      .min(1, 'Enter an email address')
      .email('Enter a valid email address'),
    password: z.string().min(1, 'Enter a password').max(1024),
    totp: z.string().optional(),
  })
  .superRefine((values, ctx) => {
    if (parseCodexTOTPInput(values.totp).kind === 'invalid') {
      ctx.addIssue({
        code: 'custom',
        path: ['totp'],
        message: 'Enter a valid Base32 TOTP secret or 6-digit code',
      })
    }
  })

export type CodexLoginFormValues = z.infer<typeof codexLoginFormSchema>

export function normalizeCodexTOTPSecret(value: string | undefined): string {
  return (value ?? '').replaceAll(/[\s-]/g, '').toUpperCase()
}
