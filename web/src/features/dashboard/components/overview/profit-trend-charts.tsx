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
import { useQuery } from '@tanstack/react-query'
import { VChart } from '@visactor/react-vchart'
import { BarChart3, ChartNoAxesCombined } from 'lucide-react'
import { useMemo, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { Skeleton } from '@/components/ui/skeleton'
import { getProfitTrends } from '@/features/dashboard/api'
import type {
  ProfitTrendGranularity,
  ProfitTrendPoint,
} from '@/features/dashboard/types'
import { formatCNYAmount } from '@/lib/currency'
import dayjs from '@/lib/dayjs'
import { requireServerSuccess } from '@/lib/server-error-message'
import { useChartTheme } from '@/lib/use-chart-theme'
import { cn } from '@/lib/utils'
import { VCHART_OPTION } from '@/lib/vchart'

const PROFIT_TREND_REFRESH_INTERVAL = 30 * 1000
const PROFIT_TREND_COLOR = '#5b76d5'

type ProfitMetric = 'income_cny' | 'expense_cny' | 'net_cny'
type ProfitChartType = 'bar' | 'area'

const PROFIT_METRICS: Array<{
  value: ProfitMetric
  labelKey: string
}> = [
  { value: 'income_cny', labelKey: 'Usage revenue' },
  { value: 'expense_cny', labelKey: 'Upstream expense' },
  { value: 'net_cny', labelKey: 'Net income' },
]

function formatChartAmount(value: number): string {
  return formatCNYAmount(value, {
    digitsLarge: 2,
    digitsSmall: 4,
    abbreviate: true,
    minimumNonZero: 0.000001,
  })
}

function trendValues(
  points: ProfitTrendPoint[],
  metric: ProfitMetric,
  granularity: ProfitTrendGranularity
) {
  return points.map((point) => ({
    period: granularity === 'day' ? point.period.slice(5) : point.period,
    fullPeriod: point.period,
    value: point[metric],
  }))
}

function buildTrendSpec(
  values: ReturnType<typeof trendValues>,
  metricLabel: string,
  type: ProfitChartType,
  theme: string
) {
  const common = {
    data: [{ id: `profit-${type}`, values }],
    xField: 'period',
    yField: 'value',
    padding: { top: 16, right: 16, bottom: 8, left: 8 },
    legends: { visible: false },
    background: { fill: 'transparent' },
    animation: true,
    theme,
    axes: [
      {
        orient: 'bottom',
        label: { style: { fontSize: 11 } },
      },
      {
        orient: 'left',
        label: {
          formatMethod: (value: number) => formatChartAmount(value),
        },
      },
    ],
    tooltip: {
      mark: {
        content: [
          {
            key: (datum: Record<string, unknown>) => datum?.fullPeriod,
            value: (datum: Record<string, unknown>) =>
              formatCNYAmount(Number(datum?.value) || 0, {
                digitsLarge: 2,
                digitsSmall: 6,
                abbreviate: false,
                minimumNonZero: 0.000001,
              }),
          },
        ],
      },
      dimension: {
        content: [
          {
            key: metricLabel,
            value: (datum: Record<string, unknown>) =>
              formatCNYAmount(Number(datum?.value) || 0, {
                digitsLarge: 2,
                digitsSmall: 6,
                abbreviate: false,
                minimumNonZero: 0.000001,
              }),
          },
        ],
      },
    },
  }

  if (type === 'bar') {
    return {
      ...common,
      type: 'bar',
      bar: {
        style: {
          fill: PROFIT_TREND_COLOR,
          cornerRadius: [4, 4, 0, 0],
        },
      },
    }
  }
  return {
    ...common,
    type: 'area',
    area: {
      style: {
        fill: PROFIT_TREND_COLOR,
        fillOpacity: 0.38,
      },
    },
    line: {
      style: {
        stroke: PROFIT_TREND_COLOR,
        lineWidth: 2,
      },
    },
    point: {
      visible: true,
      style: {
        fill: PROFIT_TREND_COLOR,
        stroke: '#ffffff',
        lineWidth: 1.5,
        size: 4,
      },
    },
  }
}

export function ProfitTrendCharts() {
  const { t } = useTranslation()
  const { resolvedTheme, themeReady } = useChartTheme()
  const [metric, setMetric] = useState<ProfitMetric>('expense_cny')

  const dailyEnd = dayjs().endOf('day')
  const dailyStart = dailyEnd.subtract(13, 'day').startOf('day')
  const monthlyEnd = dayjs().endOf('day')
  const monthlyStart = monthlyEnd.subtract(11, 'month').startOf('month')

  const dailyQuery = useQuery({
    queryKey: [
      'dashboard',
      'overview',
      'profit-trends',
      'day',
      dailyStart.unix(),
      dailyEnd.unix(),
    ],
    queryFn: async () =>
      requireServerSuccess(
        await getProfitTrends({
          granularity: 'day',
          start_timestamp: dailyStart.unix(),
          end_timestamp: dailyEnd.unix(),
        })
      ).data,
    placeholderData: (previousData) => previousData,
    refetchInterval: PROFIT_TREND_REFRESH_INTERVAL,
  })
  const monthlyQuery = useQuery({
    queryKey: [
      'dashboard',
      'overview',
      'profit-trends',
      'month',
      monthlyStart.unix(),
      monthlyEnd.unix(),
    ],
    queryFn: async () =>
      requireServerSuccess(
        await getProfitTrends({
          granularity: 'month',
          start_timestamp: monthlyStart.unix(),
          end_timestamp: monthlyEnd.unix(),
        })
      ).data,
    placeholderData: (previousData) => previousData,
    refetchInterval: PROFIT_TREND_REFRESH_INTERVAL,
  })

  const metricLabel = t(
    PROFIT_METRICS.find((item) => item.value === metric)?.labelKey ??
      'Usage revenue'
  )
  const dailyValues = useMemo(
    () => trendValues(dailyQuery.data?.items ?? [], metric, 'day'),
    [dailyQuery.data?.items, metric]
  )
  const monthlyValues = useMemo(
    () => trendValues(monthlyQuery.data?.items ?? [], metric, 'month'),
    [monthlyQuery.data?.items, metric]
  )
  const dailySpec = useMemo(
    () =>
      buildTrendSpec(
        dailyValues,
        metricLabel,
        'bar',
        resolvedTheme === 'dark' ? 'dark' : 'light'
      ),
    [dailyValues, metricLabel, resolvedTheme]
  )
  const monthlySpec = useMemo(
    () =>
      buildTrendSpec(
        monthlyValues,
        metricLabel,
        'area',
        resolvedTheme === 'dark' ? 'dark' : 'light'
      ),
    [monthlyValues, metricLabel, resolvedTheme]
  )

  return (
    <section aria-labelledby='profit-trends-title'>
      <div className='mb-3 flex flex-wrap items-center justify-between gap-3'>
        <h3 id='profit-trends-title' className='text-sm font-semibold'>
          {t('Profit statistics')}
        </h3>
        <div className='bg-muted/60 inline-flex w-full overflow-x-auto rounded-lg border p-0.5 sm:w-auto'>
          {PROFIT_METRICS.map((item) => (
            <button
              key={item.value}
              type='button'
              aria-pressed={metric === item.value}
              onClick={() => setMetric(item.value)}
              className={cn(
                'inline-flex min-w-0 flex-1 items-center justify-center rounded-md px-3 py-1.5 text-xs font-medium whitespace-nowrap transition-colors sm:flex-none',
                metric === item.value
                  ? 'bg-background text-foreground shadow-sm'
                  : 'text-muted-foreground hover:text-foreground'
              )}
            >
              {t(item.labelKey)}
            </button>
          ))}
        </div>
      </div>

      <div className='grid gap-4 lg:grid-cols-2'>
        <TrendChartCard
          title={t('Daily statistics')}
          icon={BarChart3}
          loading={dailyQuery.isLoading}
          error={dailyQuery.isError}
          onRetry={() => dailyQuery.refetch()}
          empty={!dailyQuery.isLoading && dailyValues.length === 0}
        >
          {themeReady ? (
            <VChart
              key={`daily-${metric}-${resolvedTheme}-${dailyValues.length}`}
              spec={dailySpec}
              option={VCHART_OPTION}
            />
          ) : (
            <Skeleton className='h-full w-full' />
          )}
        </TrendChartCard>

        <TrendChartCard
          title={t('Monthly statistics')}
          icon={ChartNoAxesCombined}
          loading={monthlyQuery.isLoading}
          error={monthlyQuery.isError}
          onRetry={() => monthlyQuery.refetch()}
          empty={!monthlyQuery.isLoading && monthlyValues.length === 0}
        >
          {themeReady ? (
            <VChart
              key={`monthly-${metric}-${resolvedTheme}-${monthlyValues.length}`}
              spec={monthlySpec}
              option={VCHART_OPTION}
            />
          ) : (
            <Skeleton className='h-full w-full' />
          )}
        </TrendChartCard>
      </div>
    </section>
  )
}

function TrendChartCard(props: {
  title: string
  icon: typeof BarChart3
  loading: boolean
  error: boolean
  empty: boolean
  onRetry: () => void
  children: ReactNode
}) {
  const { t } = useTranslation()
  const Icon = props.icon
  let content: ReactNode
  if (props.loading) {
    content = <Skeleton className='h-full w-full' />
  } else if (props.error) {
    content = <ErrorState className='min-h-full' onRetry={props.onRetry} />
  } else if (props.empty) {
    content = (
      <div className='text-muted-foreground flex h-full items-center justify-center text-sm'>
        {t('No data available')}
      </div>
    )
  } else {
    content = props.children
  }

  return (
    <div className='bg-card overflow-hidden rounded-2xl border shadow-xs'>
      <div className='flex items-center gap-2 border-b px-4 py-3 sm:px-5'>
        <Icon className='text-muted-foreground size-4' aria-hidden='true' />
        <h4 className='text-sm font-semibold'>{props.title}</h4>
      </div>
      <div className='h-[280px] p-2 sm:h-[320px]'>{content}</div>
    </div>
  )
}
