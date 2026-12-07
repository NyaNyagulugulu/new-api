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
import { MessagesSquare } from 'lucide-react'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import {
  Empty,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from '@/components/ui/empty'
import { useMediaQuery } from '@/hooks'
import { requireServerSuccess } from '@/lib/server-error-message'
import { cn } from '@/lib/utils'
import { useAuthStore } from '@/stores/auth-store'

import {
  getContentAuditSessions,
  type ContentAuditSession,
  type ContentAuditSessionFilters,
} from '../api'
import { ContentAuditSessionFilterPanel } from './content-audit-session-filters'
import { ContentAuditSessionList } from './content-audit-session-list'
import { ContentAuditSessionThread } from './content-audit-session-thread'

const EMPTY_SESSIONS: ContentAuditSession[] = []

export function ContentAuditSessionsView(props: { enabled: boolean }) {
  const { t } = useTranslation()
  const userId = useAuthStore((state) => state.auth.user?.id)
  const isMobile = useMediaQuery('(max-width: 767px)')
  const [filters, setFilters] = useState<ContentAuditSessionFilters>({
    p: 1,
    page_size: 30,
  })
  const [selectedId, setSelectedId] = useState<string | null>(null)
  const invalidRange =
    filters.start_timestamp !== undefined &&
    filters.end_timestamp !== undefined &&
    filters.start_timestamp > filters.end_timestamp
  const query = useQuery({
    queryKey: ['content-audit-sessions', userId, filters],
    queryFn: async () =>
      requireServerSuccess(await getContentAuditSessions(filters)),
    enabled: props.enabled && !invalidRange,
    retry: false,
  })
  const sessions = query.data?.items ?? EMPTY_SESSIONS

  useEffect(() => {
    if (isMobile) {
      setSelectedId(null)
    }
  }, [isMobile])

  useEffect(() => {
    if (!query.data) return
    const available = new Set(sessions.map((session) => session.session_id))
    if (selectedId && !available.has(selectedId)) {
      setSelectedId(isMobile ? null : (sessions[0]?.session_id ?? null))
      return
    }
    if (!selectedId && !isMobile && sessions.length > 0) {
      setSelectedId(sessions[0].session_id)
    }
  }, [isMobile, query.data, selectedId, sessions])

  const updateFilters = (patch: Partial<ContentAuditSessionFilters>) =>
    setFilters((previous) => ({ ...previous, ...patch, p: 1 }))

  return (
    <div className='bg-card flex h-full min-h-0 overflow-hidden rounded-xl border'>
      <aside
        className={cn(
          'flex w-full min-w-0 flex-col border-r',
          'md:w-[23rem] md:min-w-[23rem]',
          selectedId && 'hidden md:flex'
        )}
      >
        <ContentAuditSessionFilterPanel
          filters={filters}
          onChange={updateFilters}
          onReset={() => setFilters({ p: 1, page_size: filters.page_size })}
        />
        <ContentAuditSessionList
          sessions={sessions}
          selectedId={selectedId}
          query={filters.q}
          total={query.data?.total ?? 0}
          page={filters.p}
          pageSize={filters.page_size}
          isLoading={query.isPending && props.enabled && !invalidRange}
          isError={query.isError}
          isFetching={query.isFetching}
          onSelect={setSelectedId}
          onPageChange={(page) =>
            setFilters((previous) => ({ ...previous, p: page }))
          }
          onRetry={() => void query.refetch()}
        />
      </aside>
      <section
        className={cn(
          'min-w-0 flex-1 flex-col',
          selectedId ? 'flex' : 'hidden md:flex'
        )}
      >
        {selectedId ? (
          <ContentAuditSessionThread
            key={JSON.stringify([selectedId, filters.q])}
            sessionId={selectedId}
            query={filters.q}
            onBack={isMobile ? () => setSelectedId(null) : undefined}
          />
        ) : (
          <Empty className='m-auto border-0'>
            <EmptyHeader>
              <EmptyMedia variant='icon'>
                <MessagesSquare />
              </EmptyMedia>
              <EmptyTitle>{t('Select a conversation')}</EmptyTitle>
              <EmptyDescription>
                {t('Select a conversation to inspect retained messages.')}
              </EmptyDescription>
            </EmptyHeader>
          </Empty>
        )}
      </section>
    </div>
  )
}
