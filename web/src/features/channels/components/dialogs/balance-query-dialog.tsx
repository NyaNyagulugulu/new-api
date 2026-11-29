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
import { useQueryClient } from '@tanstack/react-query'
import { Loader2, RefreshCw, DollarSign } from 'lucide-react'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import {
  CodeBlock,
  CodeBlockCopyButton,
} from '@/components/ai-elements/code-block'
import { Dialog } from '@/components/dialog'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { IconBadge } from '@/components/ui/icon-badge'
import { StatusBadge } from '@/components/status-badge'
import { toIntlLocale } from '@/i18n/languages'
import { formatTimestampToDate } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { createServerError } from '@/lib/server-error-message'
import { cn } from '@/lib/utils'

import { getCodexUsage, updateChannelBalance } from '../../api'
import { channelsQueryKeys } from '../../lib'
import { formatChannelBalanceSummary } from '../../lib/channel-balance'
import type { Channel } from '../../types'
import { ChannelBalanceDetails } from '../channel-balance-details'
import { useChannels } from '../channels-provider'
import {
  CodexUsageDialog,
  type CodexUsageDialogData,
} from './codex-usage-dialog'

type BalanceQueryDialogProps = {
  initialRawResponse?: string
  open: boolean
  onOpenChange: (open: boolean) => void
}

export function BalanceQueryDialog(props: BalanceQueryDialogProps) {
  const { t, i18n } = useTranslation()
  const { currentRow, setCurrentRow } = useChannels()
  const queryClient = useQueryClient()
  const [isQuerying, setIsQuerying] = useState(false)
  const [balance, setBalance] = useState<number | null>(null)
  const [balanceUpdatedTime, setBalanceUpdatedTime] = useState<number | null>(
    null
  )
  const [rawResponse, setRawResponse] = useState<string | null>(
    props.initialRawResponse ?? null
  )
  const [codexUsageResponse, setCodexUsageResponse] =
    useState<CodexUsageDialogData | null>(null)

  const isCodex = currentRow?.type === 57
  const isMultiKey = currentRow?.channel_info.is_multi_key === true

  const handleQueryCodexUsage = async () => {
    const row = currentRow
    if (!row) return
    setIsQuerying(true)
    try {
      const res = await getCodexUsage(row.id)
      if (!res.success) {
        throw createServerError(res, t('Failed to fetch usage'))
      }
      setCodexUsageResponse(res)
    } catch (error: unknown) {
      handleServerError(error, t('Failed to fetch usage'))
    } finally {
      setIsQuerying(false)
    }
  }

  useEffect(() => {
    if (!isCodex) return
    if (!props.open) return
    handleQueryCodexUsage()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [props.open, isCodex])

  if (!currentRow) return null

  const handleQueryBalance = async () => {
    setIsQuerying(true)
    try {
      const response = await updateChannelBalance(currentRow.id)
      if (response.success && response.balance !== undefined) {
        const newBalance = response.balance
        const now = Math.floor(Date.now() / 1000)

        setBalance(newBalance)
        setBalanceUpdatedTime(now)
        toast.success(t('Balance updated successfully'))

        // Update currentRow immediately with new balance and timestamp
        setCurrentRow({
          ...currentRow,
          balance: newBalance,
          balance_updated_time: now,
          balance_detail: response.balance_detail ?? currentRow.balance_detail,
        })

        // Invalidate queries to refresh the table
        await queryClient.invalidateQueries({
          queryKey: channelsQueryKeys.lists(),
        })
        setRawResponse(null)
      } else if (response.success && response.raw_response !== undefined) {
        setRawResponse(response.raw_response)
      } else {
        if (response.balance_detail !== undefined) {
          setCurrentRow({
            ...currentRow,
            balance_detail: response.balance_detail,
          })
        }
        handleServerError(response, t('Failed to query balance'))
      }
    } catch (error: unknown) {
      handleServerError(error, t('Failed to query balance'))
    } finally {
      setIsQuerying(false)
    }
  }

  const handleClose = () => {
    setBalance(null)
    setBalanceUpdatedTime(null)
    setRawResponse(null)
    setCodexUsageResponse(null)
    props.onOpenChange(false)
  }

  // The detail is the upstream's own currency and limits, kept on the row.
  const formatBalance = (bal: number) =>
    formatChannelBalanceSummary(currentRow.balance_detail, bal, {
      digitsLarge: 2,
      digitsSmall: 4,
      abbreviate: false,
      locale: toIntlLocale(i18n.resolvedLanguage || i18n.language),
    })

  const formatDate = (timestamp: number) => {
    if (!timestamp) return 'Never'
    return formatTimestampToDate(timestamp)
  }

  if (isCodex) {
    return (
      <CodexUsageDialog
        open={props.open}
        onOpenChange={(v) => {
          if (!v) handleClose()
        }}
        channelName={currentRow.name}
        channelId={currentRow.id}
        response={codexUsageResponse}
        onRefresh={handleQueryCodexUsage}
        isRefreshing={isQuerying}
      />
    )
  }

  return (
    <Dialog
      open={props.open}
      onOpenChange={handleClose}
      title={t('Query Balance')}
      description={
        <>
          {t('Update balance for:')}
          <strong>{currentRow.name}</strong>
        </>
      }
      contentHeight='auto'
      bodyClassName='space-y-4'
      contentClassName={cn(isMultiKey && 'sm:max-w-4xl')}
      footer={
        <Button variant='outline' onClick={handleClose} disabled={isQuerying}>
          {t('Close')}
        </Button>
      }
    >
      <div
        className={cn(
          'grid gap-4 py-4',
          isMultiKey &&
            'md:grid-cols-[minmax(0,0.9fr)_minmax(0,1.3fr)] md:items-start'
        )}
      >
        {rawResponse !== null ? (
          <>
            <Alert>
              <AlertTitle>{t('Balance response not recognized')}</AlertTitle>
              <AlertDescription>
                {t(
                  'The upstream response is valid JSON, but it does not match the OpenAI credit_summary format. The channel balance was not updated.'
                )}
              </AlertDescription>
            </Alert>
            <CodeBlock
              code={rawResponse}
              language='json'
              maxExpandedLines={24}
              showLineNumbers
              title={t('Upstream JSON response')}
            >
              <CodeBlockCopyButton />
            </CodeBlock>
          </>
        ) : (
          <>
            <div className='space-y-4'>
              {/* Current Balance Display */}
              <div className='bg-muted/50 rounded-lg border p-4'>
                <div className='text-muted-foreground mb-2 flex items-center gap-2 text-sm'>
                  <IconBadge tone='success' size='xs'>
                    <DollarSign />
                  </IconBadge>
                  <span>{t('Current Balance')}</span>
                </div>
                <div className='text-2xl font-bold'>
                  {balance !== null
                    ? formatBalance(balance)
                    : formatBalance(currentRow.balance)}
                </div>
                <ChannelBalanceDetails
                  result={currentRow.balance_detail}
                  className='mt-2'
                />
                <div className='text-muted-foreground mt-2 text-xs'>
                  {t('Last updated:')}{' '}
                  {formatDate(
                    balanceUpdatedTime ?? currentRow.balance_updated_time
                  )}
                </div>
              </div>

              {/* Balance Update Button */}
              <Button
                className='w-full'
                onClick={handleQueryBalance}
                disabled={isQuerying}
              >
                {isQuerying && (
                  <Loader2 className='mr-2 h-4 w-4 animate-spin' />
                )}
                {!isQuerying && <RefreshCw className='mr-2 h-4 w-4' />}
                {isQuerying ? t('Querying...') : t('Update Balance')}
              </Button>
            </div>

            {isMultiKey ? (
              <PerKeyBalanceDetails
                channel={currentRow}
                locale={toIntlLocale(
                  i18n.resolvedLanguage || i18n.language
                )}
              />
            ) : null}
          </>
        )}
      </div>
    </Dialog>
  )
}

function PerKeyBalanceDetails(props: {
  channel: Channel
  locale: Intl.LocalesArgument
}) {
  const { t } = useTranslation()
  const keyBalances = props.channel.balance_detail?.keys
  const statusList = props.channel.channel_info.multi_key_status_list

  return (
    <section
      aria-label={t('Per-key balance')}
      className='overflow-hidden rounded-lg border'
    >
      <div className='bg-muted/40 flex items-center justify-between border-b px-4 py-2.5'>
        <h3 className='text-sm font-semibold'>{t('Per-key balance')}</h3>
      </div>
      <div className='divide-y'>
        {Array.from(
          { length: props.channel.channel_info.multi_key_size },
          (_, index) => {
            const result = keyBalances?.[String(index)]
            const status = statusList?.[String(index)]
            const enabled = status == null || status === 1
            return (
              <div
                key={index}
                className='grid grid-cols-[4rem_minmax(0,1fr)] gap-x-3 gap-y-1 px-4 py-2.5 text-sm'
              >
                <span className='text-muted-foreground font-mono'>
                  #{index + 1}
                </span>
                <div className='flex min-w-0 items-center justify-between gap-3'>
                  <StatusBadge
                    label={enabled ? t('Enabled') : t('Disabled')}
                    variant={enabled ? 'success' : 'neutral'}
                    size='sm'
                    copyable={false}
                  />
                  <span className='truncate font-mono font-semibold tabular-nums'>
                    {result
                      ? formatChannelBalanceSummary(result, Number.NaN, {
                          digitsLarge: 2,
                          digitsSmall: 4,
                          abbreviate: false,
                          locale: props.locale,
                        })
                      : '-'}
                  </span>
                </div>
                {result?.error ? (
                  <p className='text-destructive col-span-2 wrap-anywhere text-xs'>
                    {result.error}
                  </p>
                ) : null}
              </div>
            )
          }
        )}
      </div>
    </section>
  )
}
