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
import { useMutation } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Spinner } from '@/components/ui/spinner'
import {
  verifyCodexPoolAccount,
  type CodexPoolVerificationKind,
} from '@/features/channels/api'
import {
  getServerErrorCode,
  getServerErrorMessage,
} from '@/lib/server-error-message'

type AccountVerificationFormProps = {
  accountId: number
  kind: CodexPoolVerificationKind
  onChanged: () => void
}

type VerificationFeedback = {
  tone: 'error' | 'info'
  message: string
}

export function AccountVerificationForm(props: AccountVerificationFormProps) {
  const { t } = useTranslation()
  const [code, setCode] = useState('')
  const [feedback, setFeedback] = useState<VerificationFeedback | null>(null)
  const inputId = `codex-verification-code-${props.accountId}`

  const verifyMutation = useMutation({
    mutationFn: async (verificationCode: string) => {
      const response = await verifyCodexPoolAccount(props.accountId, {
        code: verificationCode,
        kind: props.kind,
      })
      if (!response.success) throw response
      return response
    },
    onSuccess: () => {
      setCode('')
      setFeedback(null)
      toast.success(t('Verification succeeded'))
      props.onChanged()
    },
    onError: (error) => {
      const errorCode = getServerErrorCode(error)
      const message = getServerErrorMessage(error, t('Verification failed'))
      if (
        errorCode === 'codex_totp_required' ||
        errorCode === 'codex_verification_required'
      ) {
        setCode('')
        setFeedback({ tone: 'info', message })
      } else {
        setFeedback({ tone: 'error', message })
      }
      props.onChanged()
    },
  })

  function submit() {
    if (!/^\d{6}$/.test(code)) {
      setFeedback({
        tone: 'error',
        message: t('Enter a 6-digit verification code'),
      })
      return
    }
    setFeedback(null)
    verifyMutation.mutate(code)
  }

  const label =
    props.kind === 'email' ? t('Verify email code') : t('Verify TOTP code')
  const placeholder =
    props.kind === 'email'
      ? t('Email verification code')
      : t('TOTP verification code')

  return (
    <form
      className='mt-2 flex flex-wrap items-center gap-1.5'
      onSubmit={(event) => {
        event.preventDefault()
        submit()
      }}
    >
      <label
        htmlFor={inputId}
        className='text-destructive w-full text-xs font-medium'
      >
        {label}
      </label>
      <Input
        id={inputId}
        className='h-7 w-32 text-xs'
        value={code}
        onChange={(event) => {
          setCode(event.target.value.replaceAll(/\D/g, '').slice(0, 6))
          if (feedback?.tone === 'error') setFeedback(null)
        }}
        placeholder={placeholder}
        inputMode='numeric'
        autoComplete='one-time-code'
        maxLength={6}
        disabled={verifyMutation.isPending}
        aria-invalid={feedback?.tone === 'error'}
        aria-describedby={feedback ? `${inputId}-feedback` : undefined}
      />
      <Button
        type='submit'
        size='sm'
        disabled={verifyMutation.isPending || code.length !== 6}
      >
        {verifyMutation.isPending && <Spinner data-icon='inline-start' />}
        {t('Verify')}
      </Button>
      {feedback && (
        <p
          id={`${inputId}-feedback`}
          role={feedback.tone === 'error' ? 'alert' : 'status'}
          className={
            feedback.tone === 'error'
              ? 'text-destructive w-full text-xs'
              : 'text-muted-foreground w-full text-xs'
          }
        >
          {feedback.message}
        </p>
      )}
    </form>
  )
}
