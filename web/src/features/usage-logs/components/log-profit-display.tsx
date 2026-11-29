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
import { useTranslation } from 'react-i18next'

import { StatusBadge } from '@/components/status-badge'
import { formatCNYAmount } from '@/lib/currency'
import { useSystemConfigStore } from '@/stores/system-config-store'

import type { LogOtherData } from '../types'

interface LogProfitDisplayProps {
  quota: number
  upstreamCostCNY?: number
  upstreamBillingStatus?: string
  other: LogOtherData | null
}

function formatProfit(valueCNY: number): string {
  const sign = valueCNY >= 0 ? '+' : '-'
  return `${sign}${formatCNYAmount(Math.abs(valueCNY), {
    digitsLarge: 4,
    digitsSmall: 6,
    abbreviate: false,
    minimumNonZero: 0.000001,
  })}`
}

export function LogProfitDisplay(props: LogProfitDisplayProps) {
  const { t } = useTranslation()
  const quotaPerUnit = useSystemConfigStore(
    (state) => state.config.currency?.quotaPerUnit
  )

  if (props.upstreamBillingStatus === 'pending') {
    return (
      <StatusBadge
        label={t('Syncing upstream cost')}
        variant='neutral'
        size='sm'
        copyable={false}
      />
    )
  }

  if (props.upstreamBillingStatus === 'unavailable') {
    return (
      <StatusBadge
        label={t('Upstream cost unavailable')}
        variant='warning'
        size='sm'
        copyable={false}
      />
    )
  }

  if (
    props.upstreamBillingStatus !== 'synced' &&
    props.upstreamBillingStatus !== 'estimated'
  ) {
    return null
  }

  const chargedQuota =
    props.other?.billing_source === 'subscription'
      ? (props.other.subscription_consumed ?? props.quota)
      : props.quota
  const effectiveQuotaPerUnit =
    quotaPerUnit && quotaPerUnit > 0 ? quotaPerUnit : 500000
  const chargedCNY = chargedQuota / effectiveQuotaPerUnit
  const upstreamCostCNY = props.upstreamCostCNY ?? 0
  const profitCNY = chargedCNY - upstreamCostCNY
  const upstreamCost = formatCNYAmount(upstreamCostCNY, {
    digitsLarge: 4,
    digitsSmall: 6,
    abbreviate: false,
    minimumNonZero: 0.000001,
  })
  const profit = formatProfit(profitCNY)

  return (
    <div className='inline-flex min-w-0 flex-wrap items-center gap-1'>
      <StatusBadge
        label={profit}
        variant={profitCNY >= 0 ? 'success' : 'red'}
        size='sm'
        copyable={false}
        title={`${t('Profit')}: ${profit}`}
      />
      <span
        className='text-muted-foreground text-[10px] leading-none tabular-nums'
        title={`${t(
          props.upstreamBillingStatus === 'estimated'
            ? 'Estimated upstream cost'
            : 'Upstream cost'
        )}: ${upstreamCost}`}
      >
        {t('Upstream {{amount}}', { amount: upstreamCost })}
      </span>
    </div>
  )
}
