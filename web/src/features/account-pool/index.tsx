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
import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  Gauge,
  Plus,
  Power,
  PowerOff,
  RefreshCw,
  Settings,
  Trash2,
} from 'lucide-react'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { SectionPageLayout } from '@/components/layout'
import { LoadingState } from '@/components/loading-state'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { Progress } from '@/components/ui/progress'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import {
  deleteCodexPoolAccount,
  getCodexAccountUsage,
  getCodexPoolAccounts,
  refreshCodexPoolAccount,
  updateCodexPoolAccountStatus,
  type CodexPoolAccount,
} from '@/features/channels/api'
import { CodexUsageDialog } from '@/features/channels/components/dialogs/codex-usage-dialog'
import { handleServerError } from '@/lib/handle-server-error'
import {
  requireServerSuccess,
  translateServerText,
} from '@/lib/server-error-message'

import { AccountVerificationForm } from './components/account-verification-form'
import { AddAccountDialog } from './components/add-account-dialog'
import { PoolProxySettingsDialog } from './components/pool-proxy-settings-dialog'

const EMPTY_ACCOUNTS: CodexPoolAccount[] = []

type Usage = {
  rate_limit?: {
    allowed?: boolean
    limit_reached?: boolean
    plan_type?: string
    primary_window?: { used_percent?: number }
    secondary_window?: { used_percent?: number }
  }
  plan_type?: string
}

function percent(value: unknown): number | null {
  const parsed = Number(value)
  return Number.isFinite(parsed) ? Math.max(0, Math.min(100, parsed)) : null
}

function usageFor(data: Usage | undefined) {
  const rateLimit = data?.rate_limit
  return {
    primary: percent(rateLimit?.primary_window?.used_percent),
    secondary: percent(rateLimit?.secondary_window?.used_percent),
    available:
      rateLimit !== undefined && rateLimit.allowed && !rateLimit.limit_reached,
    limited:
      rateLimit !== undefined &&
      (rateLimit.allowed === false || rateLimit.limit_reached === true),
    plan: data?.plan_type || rateLimit?.plan_type || '-',
  }
}

function QuotaCell(props: { label: string; value: number | null }) {
  return (
    <div>
      <div className='mb-1 flex justify-between gap-2 text-xs'>
        <span>{props.label}</span>
        <span className='tabular-nums'>
          {props.value === null ? '-' : `${props.value}%`}
        </span>
      </div>
      <Progress value={props.value ?? 0} />
    </div>
  )
}

function UsageStatus(props: { usage: ReturnType<typeof usageFor> }) {
  const { t } = useTranslation()
  if (props.usage.limited) {
    return <span className='text-destructive'>{t('Limited')}</span>
  }
  if (props.usage.available) {
    return <span className='text-success'>{t('Available')}</span>
  }
  return <span className='text-muted-foreground'>{t('Pending')}</span>
}

type AccountRowProps = {
  account: CodexPoolAccount
  usage?: Usage
  onRefresh: () => void
  onToggle: () => void
  onDelete: () => void
  onUsage: () => void
  onVerifyChanged: () => void
  busy: boolean
}

function AccountAuthStatus(props: { status?: string }) {
  const { t } = useTranslation()
  switch (props.status) {
    case 'banned':
      return (
        <div className='text-destructive text-xs'>{t('Account banned')}</div>
      )
    case 'email_verification_required':
      return (
        <div className='text-destructive text-xs'>
          {t('Email verification required')}
        </div>
      )
    case 'totp_verification_required':
      return (
        <div className='text-destructive text-xs'>
          {t('TOTP verification required')}
        </div>
      )
    case 'reauth_required':
      return (
        <div className='text-destructive text-xs'>{t('Re-login required')}</div>
      )
    case 'login_failed':
      return (
        <div className='text-destructive text-xs'>
          {t('Automatic re-login failed')}
        </div>
      )
    case 'relogin_pending':
      return (
        <div className='text-warning text-xs'>{t('Re-login in progress')}</div>
      )
    default:
      return null
  }
}

function AccountRow(props: AccountRowProps) {
  const { t } = useTranslation()
  const usage = usageFor(props.usage)
  const enabled = props.account.status === 1
  const verificationKind =
    props.account.verification_type === 'email' ||
    props.account.verification_type === 'totp'
      ? props.account.verification_type
      : null
  const banned = props.account.auth_status === 'banned'
  return (
    <Card size='sm'>
      <CardContent className='grid gap-4 p-4 lg:grid-cols-[minmax(200px,1.3fr)_90px_minmax(150px,1fr)_minmax(150px,1fr)_auto] lg:items-center'>
        <div className='min-w-0'>
          <div className='truncate font-medium' title={props.account.email}>
            {props.account.email || t('Unknown')}
            <AccountAuthStatus status={props.account.auth_status} />
            {!props.account.valid && (
              <div className='text-destructive text-xs'>
                {t('Invalid credentials')}
              </div>
            )}
            {props.account.status !== 1 &&
              props.account.auth_status !== 'banned' && (
                <div className='text-muted-foreground text-xs'>
                  {props.account.disabled_reason
                    ? translateServerText(t, props.account.disabled_reason)
                    : t('Disabled')}
                </div>
              )}
          </div>
          <div className='text-muted-foreground mt-1 truncate text-xs'>
            #{props.account.id} · {props.account.name}
          </div>
          {verificationKind !== null && props.account.status !== 2 && (
            <AccountVerificationForm
              key={`${props.account.id}-${verificationKind}`}
              accountId={props.account.id}
              kind={verificationKind}
              onChanged={props.onVerifyChanged}
            />
          )}
        </div>
        <div>
          <StatusBadge
            label={enabled ? t('Enabled') : t('Disabled')}
            variant={enabled ? 'success' : 'neutral'}
            copyable={false}
          />
          <div className='text-muted-foreground mt-1 text-xs'>{usage.plan}</div>
        </div>
        <QuotaCell label={t('5-Hour Window')} value={usage.primary} />
        <div>
          <QuotaCell label={t('Weekly Window')} value={usage.secondary} />
          <div className='mt-1 text-xs'>
            <UsageStatus usage={usage} />
          </div>
        </div>
        <div className='flex justify-end gap-1'>
          <Button
            variant='ghost'
            size='icon-sm'
            onClick={props.onUsage}
            aria-label={t('Usage')}
          >
            <Gauge />
          </Button>
          <Button
            variant='ghost'
            size='icon-sm'
            onClick={props.onRefresh}
            disabled={props.busy}
            aria-label={t('Refresh')}
          >
            <RefreshCw className={props.busy ? 'animate-spin' : ''} />
          </Button>
          <Button
            variant='ghost'
            size='icon-sm'
            onClick={props.onToggle}
            disabled={props.busy || banned}
            aria-label={enabled ? t('Disable') : t('Enable')}
          >
            {enabled ? <PowerOff /> : <Power />}
          </Button>
          <Button
            variant='ghost'
            size='icon-sm'
            className='text-destructive'
            onClick={props.onDelete}
            aria-label={t('Delete')}
          >
            <Trash2 />
          </Button>
        </div>
      </CardContent>
    </Card>
  )
}

export function AccountPool() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const [tab, setTab] = useState('codex')
  const [addOpen, setAddOpen] = useState(false)
  const [settingsOpen, setSettingsOpen] = useState(false)
  const [now] = useState(() => Date.now())
  const [filter, setFilter] = useState('')
  const [busy, setBusy] = useState<number | null>(null)
  const [deleteTarget, setDeleteTarget] = useState<CodexPoolAccount | null>(
    null
  )
  const [usageTarget, setUsageTarget] = useState<CodexPoolAccount | null>(null)
  const [usageResponse, setUsageResponse] = useState<{
    success: boolean
    data?: Record<string, unknown>
  } | null>(null)
  const [usageLoading, setUsageLoading] = useState(false)

  const accountsQuery = useQuery({
    queryKey: ['account-pool', 'codex'],
    queryFn: async () => requireServerSuccess(await getCodexPoolAccounts()),
    refetchInterval: (query) => {
      const items = query.state.data?.data?.items ?? []
      return items.some(
        (account) =>
          account.auth_status === 'relogin_pending' ||
          account.verification_pending === true
      )
        ? 5_000
        : 60_000
    },
  })
  const accounts = accountsQuery.data?.data?.items ?? EMPTY_ACCOUNTS
  const visibleAccounts = useMemo(() => {
    const keyword = filter.trim().toLowerCase()
    return keyword === ''
      ? accounts
      : accounts.filter((account) =>
          `${account.email} ${account.name} ${account.id}`
            .toLowerCase()
            .includes(keyword)
        )
  }, [accounts, filter])
  const usagesQuery = useQuery({
    queryKey: ['account-pool', 'codex-usage', accounts.map((a) => a.id)],
    queryFn: async () =>
      Object.fromEntries(
        await Promise.all(
          accounts.map(async (account) => {
            try {
              const response = await getCodexAccountUsage(account.id)
              return [account.id, (response.data || {}) as Usage]
            } catch {
              return [account.id, undefined]
            }
          })
        )
      ),
    enabled: accounts.length > 0,
    refetchInterval: 60_000,
  })

  const invalidate = () =>
    queryClient.invalidateQueries({ queryKey: ['account-pool'] })

  async function action(id: number, operation: () => Promise<unknown>) {
    setBusy(id)
    try {
      await operation()
      await invalidate()
    } catch (error) {
      handleServerError(error)
    } finally {
      setBusy(null)
    }
  }

  async function showUsage(account: CodexPoolAccount) {
    setUsageTarget(account)
    setUsageResponse(null)
    setUsageLoading(true)
    try {
      const response = await getCodexAccountUsage(account.id)
      setUsageResponse(response)
    } catch (error) {
      handleServerError(error, t('Failed to fetch usage'))
    } finally {
      setUsageLoading(false)
    }
  }

  const enabled = accounts.filter((account) => account.status === 1).length
  const limited = accounts.filter(
    (account) => usageFor(usagesQuery.data?.[account.id]).limited
  ).length
  const expired = accounts.filter((account) => {
    if (!account.expired) return false
    const timestamp = Date.parse(account.expired)
    return Number.isFinite(timestamp) && timestamp <= now
  }).length
  let accountsContent
  if (accountsQuery.isLoading) {
    accountsContent = <LoadingState className='mx-auto' />
  } else if (accountsQuery.isError) {
    accountsContent = (
      <ErrorState
        onRetry={() => void accountsQuery.refetch()}
        title={t('Error')}
      />
    )
  } else if (visibleAccounts.length === 0) {
    accountsContent = (
      <EmptyState title={t('No Data')} description={t('Add account')} />
    )
  } else {
    accountsContent = (
      <div className='grid gap-2'>
        {visibleAccounts.map((account) => (
          <AccountRow
            key={account.id}
            account={account}
            usage={usagesQuery.data?.[account.id]}
            busy={busy === account.id}
            onRefresh={() =>
              void action(account.id, () => refreshCodexPoolAccount(account.id))
            }
            onToggle={() =>
              void action(account.id, () =>
                updateCodexPoolAccountStatus(
                  account.id,
                  account.status === 1 ? 2 : 1
                )
              )
            }
            onDelete={() => setDeleteTarget(account)}
            onUsage={() => void showUsage(account)}
            onVerifyChanged={() => void invalidate()}
          />
        ))}
      </div>
    )
  }

  return (
    <>
      <SectionPageLayout>
        <SectionPageLayout.Title>{t('Account Pool')}</SectionPageLayout.Title>
        <SectionPageLayout.Actions>
          <Input
            className='w-48'
            placeholder={t('Search')}
            aria-label={t('Search')}
            value={filter}
            onChange={(event) => setFilter(event.target.value)}
          />
          <Button variant='outline' onClick={() => setSettingsOpen(true)}>
            <Settings />
            {t('Global settings')}
          </Button>
          <Button onClick={() => setAddOpen(true)}>
            <Plus />
            {t('Add account')}
          </Button>
        </SectionPageLayout.Actions>
        <SectionPageLayout.Content>
          <div className='flex h-full flex-col gap-4 overflow-auto'>
            <Tabs value={tab} onValueChange={setTab}>
              <TabsList>
                <TabsTrigger value='codex'>Codex</TabsTrigger>
                <TabsTrigger value='workbuddy'>WorkBuddy</TabsTrigger>
              </TabsList>
            </Tabs>
            {tab === 'workbuddy' ? (
              <Card>
                <CardHeader>
                  <CardTitle>{t('Not available')}</CardTitle>
                </CardHeader>
                <CardContent className='text-muted-foreground'>
                  {t(
                    'WorkBuddy account pool is reserved for a future release.'
                  )}
                </CardContent>
              </Card>
            ) : (
              <>
                <div className='grid grid-cols-2 gap-3 md:grid-cols-4'>
                  {[
                    [t('Total'), accounts.length],
                    [t('Enabled'), enabled],
                    [t('Limited'), limited],
                    [t('Expired'), expired],
                  ].map(([label, value]) => (
                    <Card key={String(label)}>
                      <CardContent className='p-4'>
                        <div className='text-muted-foreground text-xs'>
                          {label}
                        </div>
                        <div className='text-2xl font-semibold'>{value}</div>
                      </CardContent>
                    </Card>
                  ))}
                </div>
                {accountsContent}
              </>
            )}
          </div>
        </SectionPageLayout.Content>
      </SectionPageLayout>
      <ConfirmDialog
        open={deleteTarget !== null}
        onOpenChange={(open) => !open && setDeleteTarget(null)}
        title={t('Delete')}
        desc={
          deleteTarget
            ? `${deleteTarget.email || deleteTarget.name} #${deleteTarget.id}`
            : ''
        }
        destructive
        isLoading={busy !== null}
        handleConfirm={() => {
          if (!deleteTarget) return
          const id = deleteTarget.id
          setDeleteTarget(null)
          void action(id, () => deleteCodexPoolAccount(id))
        }}
      />
      <CodexUsageDialog
        open={usageTarget !== null}
        onOpenChange={(open) => !open && setUsageTarget(null)}
        channelName={usageTarget?.name}
        channelId={usageTarget?.id}
        usageScope='account'
        response={usageResponse}
        onRefresh={async () => {
          if (usageTarget) await showUsage(usageTarget)
        }}
        isRefreshing={usageLoading}
      />
      <AddAccountDialog
        open={addOpen}
        onOpenChange={setAddOpen}
        onAdded={() => void invalidate()}
      />
      <PoolProxySettingsDialog
        open={settingsOpen}
        onOpenChange={setSettingsOpen}
      />
    </>
  )
}
