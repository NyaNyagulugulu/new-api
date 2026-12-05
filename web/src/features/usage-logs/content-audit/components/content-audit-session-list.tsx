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
import { ChevronLeft, ChevronRight, Loader2, MessageSquare } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Empty,
  EmptyDescription,
  EmptyHeader,
  EmptyTitle,
} from '@/components/ui/empty'
import { ScrollArea } from '@/components/ui/scroll-area'
import dayjs from '@/lib/dayjs'
import { cn } from '@/lib/utils'

import type { ContentAuditSession } from '../api'
import {
  cleanContentAuditTitle,
  contentAuditKindLabel,
} from '../lib/content-audit'
import { HighlightedText } from './content-audit-highlight'

export function ContentAuditSessionList(props: {
  sessions: ContentAuditSession[]
  selectedId: string | null
  query?: string
  total: number
  page: number
  pageSize: number
  isLoading: boolean
  isError: boolean
  isFetching: boolean
  onSelect: (sessionId: string) => void
  onPageChange: (page: number) => void
  onRetry: () => void
}) {
  const { t } = useTranslation()
  const totalPages = Math.max(1, Math.ceil(props.total / props.pageSize))

  if (props.isLoading) {
    return (
      <div className='text-muted-foreground flex flex-1 items-center justify-center gap-2 p-6 text-sm'>
        <Loader2 className='animate-spin' />
        {t('Loading')}
      </div>
    )
  }
  if (props.isError) {
    return (
      <div className='flex flex-1 flex-col items-center justify-center gap-3 p-6 text-center'>
        <p className='text-muted-foreground text-sm'>
          {t('Failed to load conversations')}
        </p>
        <Button
          type='button'
          size='sm'
          variant='outline'
          onClick={props.onRetry}
        >
          {t('Retry')}
        </Button>
      </div>
    )
  }
  if (props.sessions.length === 0) {
    return (
      <Empty className='flex-1 border-0'>
        <EmptyHeader>
          <EmptyTitle>
            {props.query
              ? t('No matching conversations')
              : t('No conversations')}
          </EmptyTitle>
          <EmptyDescription>
            {props.query
              ? t('Try another keyword or clear the search.')
              : t('Retained conversations will appear here.')}
          </EmptyDescription>
        </EmptyHeader>
      </Empty>
    )
  }

  return (
    <div className='flex min-h-0 flex-1 flex-col'>
      <ScrollArea className='min-h-0 flex-1'>
        <div className='space-y-1 p-2'>
          {props.sessions.map((session) => {
            const selected = session.session_id === props.selectedId
            return (
              <button
                key={session.session_id}
                type='button'
                onClick={() => props.onSelect(session.session_id)}
                aria-current={selected ? 'true' : undefined}
                className={cn(
                  'hover:bg-muted/70 w-full rounded-lg border border-transparent px-3 py-2.5 text-left transition-colors',
                  selected && 'border-border bg-muted shadow-sm'
                )}
              >
                <div className='flex items-start gap-2'>
                  <MessageSquare className='text-muted-foreground mt-0.5 size-4 shrink-0' />
                  <div className='min-w-0 flex-1'>
                    <div className='flex items-center gap-2'>
                      <span className='min-w-0 flex-1 truncate text-sm font-medium'>
                        {cleanContentAuditTitle(session.title) ||
                          t('Untitled conversation')}
                      </span>
                      <span className='text-muted-foreground shrink-0 text-[11px] tabular-nums'>
                        {dayjs
                          .unix(session.last_activity_at)
                          .format('MM-DD HH:mm')}
                      </span>
                    </div>
                    {session.match_snippet && (
                      <p className='text-muted-foreground mt-1 line-clamp-2 text-xs leading-5'>
                        <HighlightedText
                          text={session.match_snippet}
                          query={props.query}
                        />
                      </p>
                    )}
                    <div className='text-muted-foreground mt-1 flex flex-wrap items-center gap-x-2 gap-y-0.5 text-[11px]'>
                      <span>{session.username || t('Unknown user')}</span>
                      <span className='font-mono'>
                        {session.model_name || '—'}
                      </span>
                      <span>{t(contentAuditKindLabel(session.kind))}</span>
                      <span>
                        {t('{{count}} messages', {
                          count: session.message_count,
                        })}
                      </span>
                      {session.match_count ? (
                        <span className='text-primary'>
                          {t('{{count}} matches', {
                            count: session.match_count,
                          })}
                        </span>
                      ) : null}
                    </div>
                  </div>
                </div>
              </button>
            )
          })}
        </div>
      </ScrollArea>
      <div className='flex items-center justify-between gap-2 border-t px-2 py-1.5'>
        <span className='text-muted-foreground text-[11px] tabular-nums'>
          {t('{{count}} conversations', { count: props.total })}
        </span>
        <div className='flex items-center gap-1'>
          <Button
            type='button'
            size='icon'
            variant='ghost'
            className='size-7'
            disabled={props.page <= 1 || props.isFetching}
            onClick={() => props.onPageChange(props.page - 1)}
            aria-label={t('Previous page')}
          >
            <ChevronLeft className='size-4' />
          </Button>
          <span className='text-muted-foreground text-[11px] tabular-nums'>
            {props.page} / {totalPages}
          </span>
          <Button
            type='button'
            size='icon'
            variant='ghost'
            className='size-7'
            disabled={props.page >= totalPages || props.isFetching}
            onClick={() => props.onPageChange(props.page + 1)}
            aria-label={t('Next page')}
          >
            <ChevronRight className='size-4' />
          </Button>
        </div>
      </div>
    </div>
  )
}
