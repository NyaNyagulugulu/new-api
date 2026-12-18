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
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import {
  getCodexPoolProxy,
  updateCodexPoolProxy,
} from '@/features/channels/api'
import { handleServerError } from '@/lib/handle-server-error'
import { requireServerSuccess } from '@/lib/server-error-message'

type PoolProxySettingsDialogProps = {
  open: boolean
  onOpenChange: (open: boolean) => void
}

export function PoolProxySettingsDialog(props: PoolProxySettingsDialogProps) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const [draft, setDraft] = useState<string | null>(null)
  const query = useQuery({
    queryKey: ['account-pool', 'proxy'],
    queryFn: async () => requireServerSuccess(await getCodexPoolProxy()),
    enabled: props.open,
  })
  const proxy = draft ?? query.data?.data?.proxy ?? ''
  const mutation = useMutation({
    mutationFn: () => updateCodexPoolProxy(proxy.trim()),
    onSuccess: async () => {
      setDraft(null)
      toast.success(t('Save changes'))
      await queryClient.invalidateQueries({
        queryKey: ['account-pool', 'proxy'],
      })
      props.onOpenChange(false)
    },
    onError: (error) => handleServerError(error),
  })

  function handleOpenChange(open: boolean) {
    if (!open) setDraft(null)
    props.onOpenChange(open)
  }

  const footer = (
    <>
      <Button
        variant='outline'
        disabled={mutation.isPending}
        onClick={() => handleOpenChange(false)}
      >
        {t('Cancel')}
      </Button>
      <Button
        disabled={mutation.isPending || query.isLoading || query.isError}
        onClick={() => mutation.mutate()}
      >
        {t('Save changes')}
      </Button>
    </>
  )

  return (
    <Dialog
      open={props.open}
      onOpenChange={handleOpenChange}
      title={t('Global settings')}
      contentClassName='sm:max-w-lg'
      footer={footer}
    >
      <div className='flex flex-col gap-2'>
        <Label htmlFor='pool-proxy'>{t('Default proxy')}</Label>
        <Input
          id='pool-proxy'
          value={proxy}
          placeholder='http://127.0.0.1:7890'
          disabled={mutation.isPending || query.isLoading}
          onChange={(event) => setDraft(event.target.value)}
        />
        <p className='text-muted-foreground text-xs'>
          {t(
            'Used when a Codex account or Account Pool channel has no proxy configured.'
          )}
        </p>
      </div>
    </Dialog>
  )
}
