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
import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, test } from 'vitest'

import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import { LogProfitDisplay } from '../log-profit-display'

describe('log profit display', () => {
  beforeEach(() => {
    useSystemConfigStore.getState().setConfig({
      currency: { ...DEFAULT_CURRENCY_CONFIG },
    })
  })

  afterEach(() => {
    cleanup()
    useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
  })

  test('shows profit in green and the upstream deduction', () => {
    render(
      <LogProfitDisplay
        quota={250000}
        upstreamCostCNY={0.4}
        upstreamBillingStatus='synced'
        other={null}
      />
    )

    expect(
      screen.getByText('+¥0.1').closest('[data-slot="status-badge"]')
    ).toHaveClass('text-success')
    expect(screen.getByText('Upstream ¥0.4')).toBeVisible()
  })

  test('shows loss in red with the higher upstream deduction', () => {
    render(
      <LogProfitDisplay
        quota={250000}
        upstreamCostCNY={0.6}
        upstreamBillingStatus='synced'
        other={null}
      />
    )

    expect(
      screen.getByText('-¥0.1').closest('[data-slot="status-badge"]')
    ).toHaveClass('text-destructive')
    expect(screen.getByText('Upstream ¥0.6')).toBeVisible()
  })

  test('shows synchronization state until the upstream charge is available', () => {
    render(
      <LogProfitDisplay
        quota={250000}
        upstreamCostCNY={0}
        upstreamBillingStatus='pending'
        other={null}
      />
    )

    expect(screen.getByText('Syncing upstream cost')).toBeVisible()
  })

  test('shows configured profit for channels with estimated upstream cost', () => {
    render(
      <LogProfitDisplay
        quota={250000}
        upstreamCostCNY={0.4}
        upstreamBillingStatus='estimated'
        other={null}
      />
    )

    expect(screen.getByText('+¥0.1')).toBeVisible()
    expect(screen.getByText('Upstream ¥0.4')).toHaveAttribute(
      'title',
      'Estimated upstream cost: ¥0.4'
    )
  })

  test('keeps profit and upstream cost in currency when quotas display tokens', () => {
    useSystemConfigStore.getState().setConfig({
      currency: {
        ...DEFAULT_CURRENCY_CONFIG,
        quotaDisplayType: 'TOKENS',
      },
    })

    render(
      <LogProfitDisplay
        quota={250000}
        upstreamCostCNY={0.4}
        upstreamBillingStatus='synced'
        other={null}
      />
    )

    expect(screen.getByText('+¥0.1')).toBeVisible()
    expect(screen.getByText('Upstream ¥0.4')).toBeVisible()
  })
})
