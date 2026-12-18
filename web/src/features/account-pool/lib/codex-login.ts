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

export const codexLoginFormSchema = z
  .object({
    email: z
      .string()
      .trim()
      .min(1, 'Enter an email address')
      .email('Enter a valid email address'),
    password: z.string().min(1, 'Enter a password').max(1024),
    totp_secret: z.string().optional(),
  })
  .superRefine((values, ctx) => {
    const secret = normalizeCodexTOTPSecret(values.totp_secret)
    if (secret === '') return
    if (
      secret.length < 16 ||
      secret.length > 256 ||
      secret.length % 2 !== 0 ||
      !TOTP_ALPHABET.test(secret)
    ) {
      ctx.addIssue({
        code: 'custom',
        path: ['totp_secret'],
        message: 'Enter a valid Base32 TOTP secret',
      })
    }
  })

export type CodexLoginFormValues = z.infer<typeof codexLoginFormSchema>

export function normalizeCodexTOTPSecret(value: string | undefined): string {
  return (value ?? '').replaceAll(/[\s-]/g, '').toUpperCase()
}
