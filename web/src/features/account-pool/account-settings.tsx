import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import {
  configureCodexPoolAccount,
  type CodexPoolAccount,
} from '@/features/channels/api'
import { handleServerError } from '@/lib/handle-server-error'

export function AccountSettings(props: {
  account: CodexPoolAccount
  onClose: () => void
}) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const [form, setForm] = useState(() => ({
    name: props.account.name,
    models: props.account.models,
    group: props.account.pool_group || props.account.group,
    priority: props.account.priority,
    weight: props.account.weight || 0,
    base_url: props.account.base_url || 'https://chatgpt.com/backend-api/codex',
    proxy: props.account.proxy || '',
    test_model: props.account.test_model || '',
  }))
  const mutation = useMutation({
    mutationFn: async () => {
      const response = await configureCodexPoolAccount(props.account.id, {
        ...form,
        pool_group: form.group,
        weight: form.weight,
      })
      if (!response.success) {
        throw new Error(response.message || t('Save failed'))
      }
      return response
    },
    onSuccess: async () => {
      await client.invalidateQueries({ queryKey: ['account-pool'] })
      props.onClose()
    },
    onError: (error) => handleServerError(error),
  })
  return (
    <Dialog open onOpenChange={(open) => !open && props.onClose()}>
      <DialogContent className='max-h-[90vh] overflow-auto sm:max-w-xl'>
        <DialogHeader>
          <DialogTitle>{t('Account settings')}</DialogTitle>
          <DialogDescription>
            {t(
              'This is the pool membership group, not the customer routing group. Set the same group on an Account Pool channel.'
            )}
          </DialogDescription>
        </DialogHeader>
        <div className='grid gap-4'>
          <Field label={t('Name')}>
            <Input
              value={form.name}
              onChange={(e) => setForm({ ...form, name: e.target.value })}
            />
          </Field>
          <Field label={t('Models')}>
            <Input
              value={form.models}
              onChange={(e) => setForm({ ...form, models: e.target.value })}
            />
          </Field>
          <Field label={t('Account pool group')}>
            <Input
              value={form.group}
              onChange={(e) => setForm({ ...form, group: e.target.value })}
            />
          </Field>
          <Field label={t('Priority')}>
            <Input
              type='number'
              value={form.priority}
              onChange={(e) =>
                setForm({ ...form, priority: Number(e.target.value) })
              }
            />
          </Field>
          <Field label={t('Weight')}>
            <Input
              type='number'
              min={0}
              value={form.weight}
              onChange={(e) =>
                setForm({ ...form, weight: Number(e.target.value) })
              }
            />
          </Field>
          <Field label={t('API Base URL')}>
            <Input
              value={form.base_url}
              onChange={(e) => setForm({ ...form, base_url: e.target.value })}
            />
          </Field>
          <Field label={t('Proxy')}>
            <Input
              value={form.proxy}
              onChange={(e) => setForm({ ...form, proxy: e.target.value })}
            />
          </Field>
          <Field label={t('Test Model')}>
            <Input
              value={form.test_model}
              onChange={(e) => setForm({ ...form, test_model: e.target.value })}
            />
          </Field>
          <p className='text-muted-foreground text-xs'>
            {t(
              'Account and channel use the same routing pool: priority, then weight. Group matching uses the token group and model abilities.'
            )}
          </p>
        </div>
        <DialogFooter>
          <Button variant='outline' onClick={props.onClose}>
            {t('Cancel')}
          </Button>
          <Button
            disabled={mutation.isPending}
            onClick={() => mutation.mutate()}
          >
            {t('Save changes')}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
function Field(props: { label: string; children: React.ReactNode }) {
  return (
    <div className='grid gap-2'>
      <Label>{props.label}</Label>
      {props.children}
    </div>
  )
}
