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
import { zodResolver } from '@hookform/resolvers/zod'
import { useMutation } from '@tanstack/react-query'
import { AlertCircle } from 'lucide-react'
import { useRef, useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { PasswordInput } from '@/components/password-input'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import {
  Form,
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import { Spinner } from '@/components/ui/spinner'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import {
  createCodexPoolAccount,
  loginCodexPoolAccount,
} from '@/features/channels/api'
import { codexAuthFileToChannelKey } from '@/features/channels/lib/codex-auth'
import { handleServerError } from '@/lib/handle-server-error'
import {
  getServerErrorMessage,
  getServerErrorSources,
} from '@/lib/server-error-message'

import {
  codexLoginFormSchema,
  parseCodexTOTPInput,
  type CodexLoginFormValues,
} from '../lib/codex-login'

const LOGIN_FORM_ID = 'codex-pool-login-form'

type AddAccountDialogProps = {
  open: boolean
  onOpenChange: (open: boolean) => void
  onAdded: () => void
}

type LoginError = {
  code: string
  message: string
}

function serverErrorCode(value: unknown): string | undefined {
  for (const source of getServerErrorSources(value)) {
    if (typeof source.code === 'string' && source.code) return source.code
  }
  return undefined
}

export function AddAccountDialog(props: AddAccountDialogProps) {
  const { t } = useTranslation()
  const fileInput = useRef<HTMLInputElement>(null)
  const [tab, setTab] = useState<'file' | 'password'>('file')
  const [fileBusy, setFileBusy] = useState(false)
  const [loginError, setLoginError] = useState<LoginError | null>(null)
  const form = useForm<CodexLoginFormValues>({
    resolver: zodResolver(codexLoginFormSchema),
    defaultValues: { email: '', password: '', totp: '' },
  })

  function closeDialog() {
    setTab('file')
    setLoginError(null)
    form.reset()
    props.onOpenChange(false)
  }

  const loginMutation = useMutation({
    mutationFn: async (values: CodexLoginFormValues) => {
      const totp = parseCodexTOTPInput(values.totp)
      const response = await loginCodexPoolAccount({
        email: values.email.trim(),
        password: values.password,
        ...(totp.kind === 'secret' ? { totp_secret: totp.value } : {}),
        ...(totp.kind === 'code' ? { totp_code: totp.value } : {}),
      })
      if (!response.success) throw response
      return response
    },
    onSuccess: () => {
      toast.success(t('Account added'))
      props.onAdded()
      closeDialog()
    },
    onError: (error) => {
      const code = serverErrorCode(error)
      if (code === 'codex_totp_required') {
        setLoginError({
          code,
          message: t(
            'This account requires a TOTP secret or verification code to sign in.'
          ),
        })
        form.setFocus('totp')
        return
      }
      if (code?.startsWith('codex_')) {
        setLoginError({
          code,
          message: getServerErrorMessage(
            error,
            t('Codex login failed. Please try again.')
          ),
        })
        return
      }
      handleServerError(error)
    },
  })

  const busy = fileBusy || loginMutation.isPending

  async function uploadFiles(files: FileList | null) {
    if (!files || files.length === 0) return
    setFileBusy(true)
    let added = 0
    let failed = 0
    try {
      for (const file of files) {
        try {
          const credential = codexAuthFileToChannelKey(await file.text())
          const response = await createCodexPoolAccount(credential, file.name)
          if (!response.success) {
            failed++
            continue
          }
          added++
        } catch {
          failed++
        }
      }
    } finally {
      setFileBusy(false)
    }
    if (added > 0) props.onAdded()
    if (failed > 0) {
      toast.error(t('Invalid credentials'))
      return
    }
    if (added > 0) {
      toast.success(t('Account added'))
      closeDialog()
    }
  }

  function onSubmit(values: CodexLoginFormValues) {
    setLoginError(null)
    loginMutation.mutate(values)
  }

  const footer = (
    <>
      <Button
        type='button'
        variant='outline'
        disabled={busy}
        onClick={closeDialog}
      >
        {t('Cancel')}
      </Button>
      {tab === 'file' ? (
        <Button
          type='button'
          disabled={busy}
          onClick={() => fileInput.current?.click()}
        >
          {fileBusy && <Spinner data-icon='inline-start' />}
          {t('Choose JSON files')}
        </Button>
      ) : (
        <Button type='submit' form={LOGIN_FORM_ID} disabled={busy}>
          {loginMutation.isPending && <Spinner data-icon='inline-start' />}
          {loginMutation.isPending ? t('Signing in...') : t('Sign in and add')}
        </Button>
      )}
    </>
  )

  return (
    <Dialog
      open={props.open}
      onOpenChange={(open) => {
        if (busy) return
        if (open) {
          props.onOpenChange(true)
        } else {
          closeDialog()
        }
      }}
      title={t('Add account')}
      contentClassName='sm:max-w-lg'
      bodyClassName='flex flex-col gap-4'
      footer={footer}
    >
      <Tabs
        value={tab}
        onValueChange={(value) => {
          if (busy) return
          setTab(value as 'file' | 'password')
          setLoginError(null)
        }}
      >
        <TabsList className='w-full'>
          <TabsTrigger value='file'>{t('JSON file')}</TabsTrigger>
          <TabsTrigger value='password'>{t('Email & password')}</TabsTrigger>
        </TabsList>

        <TabsContent value='file' className='pt-2'>
          <p className='text-muted-foreground text-sm'>
            {t(
              'Choose the auth.json file generated by Codex CLI. The OAuth tokens are read in your browser and only the channel credential is saved.'
            )}
          </p>
          <input
            ref={fileInput}
            hidden
            type='file'
            accept='.json,application/json'
            multiple
            onChange={(event) => {
              void uploadFiles(event.target.files)
              event.target.value = ''
            }}
          />
        </TabsContent>

        <TabsContent value='password' className='pt-2'>
          <Form {...form}>
            <form
              id={LOGIN_FORM_ID}
              className='flex flex-col gap-4'
              onSubmit={form.handleSubmit(onSubmit)}
            >
              {loginError && (
                <Alert variant='destructive'>
                  <AlertCircle />
                  <AlertTitle>
                    {loginError.code === 'codex_totp_required'
                      ? t('TOTP required')
                      : t('Login failed')}
                  </AlertTitle>
                  <AlertDescription>{loginError.message}</AlertDescription>
                </Alert>
              )}

              <FormField
                control={form.control}
                name='email'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel required>{t('Email')}</FormLabel>
                    <FormControl>
                      <Input
                        {...field}
                        type='email'
                        autoComplete='off'
                        spellCheck={false}
                        placeholder='name@example.com'
                        disabled={busy}
                      />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />

              <FormField
                control={form.control}
                name='password'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel required>{t('Password')}</FormLabel>
                    <FormControl>
                      <PasswordInput
                        {...field}
                        autoComplete='off'
                        placeholder={t('Password')}
                        disabled={busy}
                      />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />

              <FormField
                control={form.control}
                name='totp'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('TOTP secret or code')}</FormLabel>
                    <FormControl>
                      <PasswordInput
                        {...field}
                        autoComplete='off'
                        spellCheck={false}
                        placeholder={t('TOTP secret or code')}
                        disabled={busy}
                      />
                    </FormControl>
                    <FormDescription>
                      {t(
                        'Optional. Enter an authenticator secret to enable automatic re-login, or a current 6-digit code for a one-time sign-in.'
                      )}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />
            </form>
          </Form>
        </TabsContent>
      </Tabs>
    </Dialog>
  )
}
