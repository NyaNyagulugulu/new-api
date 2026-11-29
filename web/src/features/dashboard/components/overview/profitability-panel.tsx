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
import { useQuery } from '@tanstack/react-query'
import {
  ChartNoAxesCombined,
  TrendingDown,
  TrendingUp,
  type LucideIcon,
} from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Skeleton } from '@/components/ui/skeleton'
import { getProfitSummary } from '@/features/dashboard/api'
import { CompactDateTimeRangePicker } from '@/features/usage-logs/components/compact-date-time-range-picker'
import dayjs from '@/lib/dayjs'
import { formatCNYAmount } from '@/lib/currency'
import { formatNumber } from '@/lib/format'
import { requireServerSuccess } from '@/lib/server-error-message'
import { cn } from '@/lib/utils'

import { StatCard } from '../ui/stat-card'

const PROFIT_REFRESH_INTERVAL = 30 * 1000

function defaultProfitRange(): { start: Date; end: Date } {
  const now = dayjs()
  return {
    start: now.startOf('month').toDate(),
    end: now.endOf('day').toDate(),
  }
}

function normalizeProfitRange(range: {
  start?: Date
  end?: Date
}): { start: Date; end: Date } {
  if (range.start && range.end) {
    if (range.start <= range.end) {
      return { start: range.start, end: range.end }
    }
    return { start: range.end, end: range.start }
  }
  if (range.start) {
    return {
      start: range.start,
      end: dayjs(range.start).endOf('day').toDate(),
    }
  }
  if (range.end) {
    return {
      start: dayjs(range.end).startOf('day').toDate(),
      end: range.end,
    }
  }
  return defaultProfitRange()
}

function formatProfitAmount(value: number): string {
  return formatCNYAmount(value, {
    digitsLarge: 4,
    digitsSmall: 6,
    abbreviate: false,
    minimumNonZero: 0.000001,
  })
}

function getNetValueClassName(
  hasData: boolean,
  netPositive: boolean
): string | undefined {
  if (!hasData) return undefined
  return netPositive ? 'text-success' : 'text-destructive'
}

export function ProfitabilityPanel() {
  const { t } = useTranslation()
  const [range, setRange] = useState(defaultProfitRange)
  const startTimestamp = Math.floor(range.start.getTime() / 1000)
  const endTimestamp = Math.floor(range.end.getTime() / 1000)
  const query = useQuery({
    queryKey: [
      'dashboard',
      'overview',
      'profit-summary',
      startTimestamp,
      endTimestamp,
    ],
    queryFn: async () =>
      requireServerSuccess(
        await getProfitSummary({
          start_timestamp: startTimestamp,
          end_timestamp: endTimestamp,
        })
      ).data,
    placeholderData: (previousData) => previousData,
    refetchInterval: PROFIT_REFRESH_INTERVAL,
    staleTime: 15 * 1000,
  })
  const data = query.data
  const netPositive = (data?.net_cny ?? 0) >= 0
  const syncIssues = data?.unpriced_consume_count ?? 0

  return (
    <section
      className='bg-card overflow-hidden rounded-2xl border shadow-xs'
      aria-labelledby='profitability-panel-title'
    >
      <div className='flex flex-wrap items-start justify-between gap-3 border-b px-4 py-3 sm:px-5'>
        <div className='flex min-w-0 items-start gap-3'>
          <span className='bg-success/10 text-success mt-0.5 flex size-9 shrink-0 items-center justify-center rounded-xl'>
            <ChartNoAxesCombined className='size-4' aria-hidden='true' />
          </span>
          <div className='min-w-0'>
            <h3
              id='profitability-panel-title'
              className='text-sm font-semibold sm:text-base'
            >
              {t('Revenue and upstream cost')}
            </h3>
            <p className='text-muted-foreground mt-0.5 text-xs'>
              {t(
                'Wallet top-ups minus synchronized upstream deductions, refreshed automatically.'
              )}
            </p>
          </div>
        </div>
        <div className='flex w-full min-w-0 flex-col gap-2 sm:w-auto sm:items-end'>
          <CompactDateTimeRangePicker
            start={range.start}
            end={range.end}
            onChange={(next) => setRange(normalizeProfitRange(next))}
            className='w-full sm:w-auto sm:min-w-[360px]'
          />
          <div className='text-muted-foreground flex flex-wrap items-center gap-2 text-[11px] tabular-nums'>
            {data && data.last_sync_time > 0 ? (
              <span>
                {t('Last upstream cost sync: {{time}}', {
                  time: dayjs
                    .unix(data.last_sync_time)
                    .format('MM-DD HH:mm:ss'),
                })}
              </span>
            ) : null}
            <span className='flex items-center gap-1.5'>
              <span className='bg-success size-1.5 rounded-full' />
              {t('Auto refresh')}
            </span>
          </div>
        </div>
      </div>

      <div className='grid gap-3 p-4 sm:grid-cols-3 sm:p-5'>
        <ProfitCard
          title={t('Total income')}
          value={data?.income_cny}
          description={t('Wallet top-ups in the selected period')}
          icon={TrendingUp}
          loading={query.isLoading}
          error={query.isError}
          details={[
            {
              label: t('Top-up records'),
              value: data ? formatNumber(data.income_count) : '-',
            },
          ]}
        />
        <ProfitCard
          title={t('Upstream expense')}
          value={data?.expense_cny}
          description={t('Synchronized New API upstream deductions')}
          icon={TrendingDown}
          loading={query.isLoading}
          error={query.isError}
          details={[
            {
              label: t('Priced requests'),
              value: data
                ? formatNumber(data.priced_consume_count)
                : '-',
            },
          ]}
        />
        <ProfitCard
          title={t('Net income')}
          value={data?.net_cny}
          description={t('Income after upstream deductions')}
          icon={ChartNoAxesCombined}
          loading={query.isLoading}
          error={query.isError}
          valueClassName={getNetValueClassName(Boolean(data), netPositive)}
          details={[
            {
              label: t('Sync issues'),
              value: data ? formatNumber(syncIssues) : '-',
              tone: syncIssues > 0 ? 'warning' : 'success',
            },
          ]}
        />
      </div>

      {syncIssues > 0 ? (
        <div className='border-warning/30 bg-warning/5 text-warning border-t px-4 py-2.5 text-xs sm:px-5'>
          {t(
            '{{count}} consumption records are pending or have no synchronized upstream cost.',
            { count: formatNumber(syncIssues) }
          )}
        </div>
      ) : null}
    </section>
  )
}

function ProfitCard(props: {
  title: string
  value?: number
  description: string
  icon: LucideIcon
  loading: boolean
  error: boolean
  valueClassName?: string
  details: {
    label: string
    value: string
    tone?: 'default' | 'muted' | 'success' | 'warning' | 'destructive'
  }[]
}) {
  if (props.loading) {
    return (
      <div className='rounded-xl border p-4'>
        <Skeleton className='h-4 w-24' />
        <Skeleton className='mt-4 h-7 w-32' />
        <Skeleton className='mt-3 h-8 w-full' />
      </div>
    )
  }
  return (
    <div
      className={cn(
        'bg-background/60 rounded-xl border p-3.5',
        props.error && 'border-dashed'
      )}
    >
      <StatCard
        title={props.title}
        value={formatProfitAmount(props.value ?? 0)}
        description={props.description}
        icon={props.icon}
        loading={false}
        error={props.error}
        valueClassName={props.valueClassName}
        details={props.details}
      />
    </div>
  )
}
