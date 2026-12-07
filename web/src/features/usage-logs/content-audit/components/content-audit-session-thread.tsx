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
import { AlertCircle, ArrowLeft, ChevronDown } from 'lucide-react'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import {
  Conversation,
  ConversationContent,
  ConversationScrollButton,
} from '@/components/ai-elements/conversation'
import { Message, MessageContent } from '@/components/ai-elements/message'
import {
  Reasoning,
  ReasoningContent,
  ReasoningTrigger,
} from '@/components/ai-elements/reasoning'
import { Response } from '@/components/ai-elements/response'
import {
  Tool,
  ToolContent,
  ToolHeader,
  ToolInput,
  ToolOutput,
} from '@/components/ai-elements/tool'
import { StatusBadge } from '@/components/status-badge'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { Skeleton } from '@/components/ui/skeleton'
import dayjs from '@/lib/dayjs'
import { cn } from '@/lib/utils'

import { getContentAuditSession, type ContentAuditSessionMessage } from '../api'
import {
  cleanContentAuditTitle,
  contentAuditKindLabel,
  contentAuditKindVariant,
} from '../lib/content-audit'
import { HighlightedText } from './content-audit-highlight'

const ROLE_LABELS: Record<string, string> = {
  system: 'System',
  developer: 'Developer',
  tool: 'Tool',
  reasoning: 'Reasoning',
}

type ThreadItem =
  | {
      kind: 'tool'
      id: string
      name: string
      input?: string
      output?: string
    }
  | {
      kind: 'note'
      id: string
      label: string
      text: string
    }
  | {
      kind: 'message'
      message: ContentAuditSessionMessage
    }

const TOOL_CALL_PATTERN = /^\[tool:\s*([^\]\n]+)\]\s*\n?([\s\S]*)$/

function parseToolCall(text: string) {
  const match = TOOL_CALL_PATTERN.exec(text.trim())
  if (!match) return null
  return {
    name: match[1].trim() || 'tool',
    input: match[2].trim(),
  }
}

function parseToolInput(value: string | undefined): unknown {
  if (!value) return undefined
  try {
    return JSON.parse(value)
  } catch {
    return value
  }
}

function noteLabel(text: string): string | null {
  const trimmed = text.trim()
  const lower = trimmed.toLowerCase()
  if (lower.startsWith('<system-reminder')) return 'System reminder'
  if (lower.startsWith('background subagent')) return 'Background event'
  if (lower.startsWith('time sampled while preparing')) return 'Session context'
  if (lower.startsWith('you are an ai agent')) return 'System prompt'
  if (
    trimmed.startsWith('{') ||
    trimmed.startsWith('[') ||
    trimmed.split('"').length > 9
  ) {
    return 'Tool result'
  }
  return null
}

function buildThreadItems(
  messages: ContentAuditSessionMessage[]
): ThreadItem[] {
  const items: ThreadItem[] = []
  for (const message of messages) {
    if (message.role === 'assistant') {
      const tool = parseToolCall(message.text)
      if (tool) {
        items.push({
          kind: 'tool',
          id: `tool-${message.id}`,
          name: tool.name,
          input: tool.input,
        })
        continue
      }
      items.push({ kind: 'message', message })
      continue
    }
    if (message.role === 'tool') {
      if (message.name) {
        items.push({
          kind: 'tool',
          id: `tool-${message.id}`,
          name: message.name,
          input: message.text,
        })
        continue
      }
      const previous = items.at(-1)
      if (previous?.kind === 'tool' && !previous.output) {
        previous.output = message.text
        continue
      }
      items.push({
        kind: 'tool',
        id: `tool-${message.id}`,
        name: 'tool',
        output: message.text,
      })
      continue
    }
    if (message.role === 'user') {
      const label = noteLabel(message.text)
      if (label) {
        const previous = items.at(-1)
        if (
          previous?.kind === 'note' &&
          previous.label === label &&
          previous.text === message.text
        ) {
          continue
        }
        items.push({
          kind: 'note',
          id: `note-${message.id}`,
          label,
          text: message.text,
        })
        continue
      }
      items.push({ kind: 'message', message })
      continue
    }
    if (
      message.role === 'system' ||
      message.role === 'developer' ||
      message.role === 'reasoning'
    ) {
      const label = ROLE_LABELS[message.role] ?? message.role
      const previous = items.at(-1)
      if (
        previous?.kind === 'note' &&
        previous.label === label &&
        previous.text === message.text
      ) {
        continue
      }
      items.push({
        kind: 'note',
        id: `note-${message.id}`,
        label,
        text: message.text,
      })
      continue
    }
    items.push({ kind: 'message', message })
  }
  return items
}

export function ContentAuditSessionThread(props: {
  sessionId: string
  query?: string
  onBack?: () => void
}) {
  const { t } = useTranslation()
  const [cursors, setCursors] = useState<string[]>([])
  const before = cursors.at(-1)
  const detail = useQuery({
    queryKey: ['content-audit-session', props.sessionId, props.query, before],
    queryFn: ({ signal }) =>
      getContentAuditSession(props.sessionId, before, props.query, signal),
    gcTime: 0,
    retry: false,
  })
  const messages = detail.data?.messages

  if (detail.isPending) {
    return (
      <div className='space-y-3 p-4'>
        <Skeleton className='h-10 w-1/2' />
        <Skeleton className='h-20 w-3/4' />
        <Skeleton className='ml-auto h-14 w-1/2' />
        <Skeleton className='h-28 w-full' />
      </div>
    )
  }
  if (detail.isError || !detail.data) {
    return (
      <div className='flex flex-1 flex-col items-center justify-center gap-3 p-6 text-center'>
        <Alert variant='destructive' className='max-w-md'>
          <AlertCircle />
          <AlertDescription>
            {t('Failed to load conversation')}
          </AlertDescription>
        </Alert>
        <Button
          type='button'
          size='sm'
          variant='outline'
          onClick={() => void detail.refetch()}
        >
          {t('Retry')}
        </Button>
      </div>
    )
  }

  const session = detail.data
  const messageList = messages ?? []
  return (
    <div className='flex h-full min-h-0 flex-col'>
      <header className='flex shrink-0 items-start gap-2 border-b p-3'>
        {props.onBack && (
          <Button
            type='button'
            size='icon-sm'
            variant='ghost'
            className='mt-0.5 md:hidden'
            onClick={props.onBack}
            aria-label={t('Back to conversations')}
          >
            <ArrowLeft />
          </Button>
        )}
        <div className='min-w-0 flex-1'>
          <h3 className='truncate text-sm font-semibold'>
            {cleanContentAuditTitle(session.title) ||
              t('Untitled conversation')}
          </h3>
          <div className='text-muted-foreground mt-1 flex flex-wrap items-center gap-x-2 gap-y-1 text-[11px]'>
            <StatusBadge
              label={t(contentAuditKindLabel(session.kind))}
              variant={contentAuditKindVariant(session.kind)}
              copyable={false}
            />
            <span>{session.username || t('Unknown user')}</span>
            <span className='font-mono'>{session.model_name || '—'}</span>
            <span>
              {t('{{count}} messages', { count: session.message_count })}
            </span>
            <span>
              {t('Last activity')}:{' '}
              {dayjs.unix(session.last_activity_at).format('YYYY-MM-DD HH:mm')}
            </span>
            <span>
              {t('Expires')}:{' '}
              {dayjs.unix(session.expires_at).format('YYYY-MM-DD HH:mm')}
            </span>
          </div>
        </div>
      </header>
      {(session.next_before || before) && (
        <nav className='flex shrink-0 justify-end gap-1 border-b px-3 py-1'>
          <Button
            size='sm'
            variant='ghost'
            disabled={!session.next_before}
            onClick={() => setCursors([...cursors, session.next_before])}
          >
            {t('Previous page')}
          </Button>
          <Button
            size='sm'
            variant='ghost'
            disabled={!before}
            onClick={() => setCursors(cursors.slice(0, -1))}
          >
            {t('Next page')}
          </Button>
        </nav>
      )}
      {messageList.length === 0 ? (
        <div className='text-muted-foreground flex flex-1 flex-col items-center justify-center gap-2 p-6 text-center text-sm'>
          <p>{t('This conversation has no searchable text.')}</p>
          <p className='text-xs'>
            {t('Open the records view to inspect raw payloads.')}
          </p>
        </div>
      ) : (
        <SessionMessages messages={messageList} query={props.query} />
      )}
    </div>
  )
}

function SessionMessages(props: {
  messages: ContentAuditSessionMessage[]
  query?: string
}) {
  const items = useMemo(
    () => buildThreadItems(props.messages),
    [props.messages]
  )
  return (
    <Conversation className='h-full min-h-0'>
      <ConversationContent className='space-y-4 p-4'>
        {items.map((item) => {
          if (item.kind === 'tool') {
            return <ToolMessage key={item.id} item={item} />
          }
          if (item.kind === 'note') {
            return <NoteMessage key={item.id} item={item} query={props.query} />
          }
          return (
            <SessionMessage
              key={item.message.id}
              message={item.message}
              query={props.query}
            />
          )
        })}
      </ConversationContent>
      <ConversationScrollButton />
    </Conversation>
  )
}

function ToolMessage(props: { item: Extract<ThreadItem, { kind: 'tool' }> }) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  return (
    <Tool open={open} onOpenChange={setOpen} className='mb-0'>
      <ToolHeader
        title={props.item.name}
        type={`tool-${props.item.name}`}
        state={props.item.output ? 'output-available' : 'input-available'}
      />
      <ToolContent>
        {open && props.item.input && (
          <ToolInput input={parseToolInput(props.item.input) as never} />
        )}
        {open && props.item.output && (
          <ToolOutput
            output={props.item.output}
            errorText=''
            className='pt-0'
          />
        )}
        {!props.item.input && !props.item.output && (
          <p className='text-muted-foreground px-3 pb-3 text-xs'>
            {t('No tool details were retained.')}
          </p>
        )}
      </ToolContent>
    </Tool>
  )
}

function NoteMessage(props: {
  item: Extract<ThreadItem, { kind: 'note' }>
  query?: string
}) {
  const { t } = useTranslation()
  return (
    <Collapsible className='group bg-muted/20 rounded-lg border'>
      <CollapsibleTrigger className='flex w-full items-center justify-between gap-3 px-3 py-2 text-left'>
        <span className='text-muted-foreground text-xs font-medium tracking-wide uppercase'>
          {t(props.item.label)}
        </span>
        <ChevronDown className='text-muted-foreground size-4 transition-transform group-data-[panel-open]:rotate-180' />
      </CollapsibleTrigger>
      <CollapsibleContent className='px-3 pb-3'>
        <div className='text-muted-foreground max-h-64 overflow-auto text-xs break-words whitespace-pre-wrap'>
          <HighlightedText text={props.item.text} query={props.query} />
        </div>
      </CollapsibleContent>
    </Collapsible>
  )
}

function SessionMessage(props: {
  message: ContentAuditSessionMessage
  query?: string
}) {
  const { t } = useTranslation()
  const role = props.message.role
  if (role === 'error') {
    return (
      <Alert variant='destructive'>
        <AlertCircle />
        <AlertDescription>
          <p className='font-medium'>{t('Request failed')}</p>
          <p className='mt-1 break-words whitespace-pre-wrap'>
            <HighlightedText text={props.message.text} query={props.query} />
          </p>
        </AlertDescription>
      </Alert>
    )
  }
  const isUser = role === 'user'
  const isNarrowRole =
    role === 'system' ||
    role === 'developer' ||
    role === 'tool' ||
    role === 'reasoning'
  const content = (
    <div className='min-w-0 space-y-2'>
      {props.message.reasoning &&
        (props.query ? (
          <Collapsible className='group bg-muted/20 rounded-xl border'>
            <CollapsibleTrigger className='flex w-full items-center justify-between gap-3 px-3 py-2 text-left'>
              <span className='text-muted-foreground text-xs font-medium tracking-wide uppercase'>
                {t('Reasoning')}
              </span>
              <ChevronDown className='text-muted-foreground size-4 transition-transform group-data-[panel-open]:rotate-180' />
            </CollapsibleTrigger>
            <CollapsibleContent className='px-3 pb-3'>
              <div className='max-h-64 overflow-auto text-xs break-words whitespace-pre-wrap'>
                <HighlightedText
                  text={props.message.reasoning}
                  query={props.query}
                />
              </div>
            </CollapsibleContent>
          </Collapsible>
        ) : (
          <Reasoning defaultOpen={false} isStreaming={false}>
            <ReasoningTrigger>{t('Reasoning')}</ReasoningTrigger>
            <ReasoningContent>{props.message.reasoning}</ReasoningContent>
          </Reasoning>
        ))}
      {props.message.text && (
        <MessageContent
          variant='flat'
          className={cn(
            'max-w-none',
            isUser &&
              'rounded-2xl rounded-br-md border border-border/70 bg-muted/70 px-4 py-2.5 text-foreground shadow-sm shadow-black/5',
            !isUser && 'w-full px-0 py-0'
          )}
        >
          {props.query ? (
            <div className='text-sm break-words whitespace-pre-wrap'>
              <HighlightedText text={props.message.text} query={props.query} />
            </div>
          ) : (
            <Response final>{props.message.text}</Response>
          )}
        </MessageContent>
      )}
    </div>
  )
  if (isNarrowRole) {
    return (
      <Collapsible
        className='group bg-muted/20 rounded-xl border'
        defaultOpen={false}
      >
        <CollapsibleTrigger className='flex w-full items-center justify-between gap-3 px-3 py-2 text-left'>
          <span className='text-muted-foreground text-xs font-medium tracking-wide uppercase'>
            {t(ROLE_LABELS[role] ?? role)}
            {props.message.name ? ` · ${props.message.name}` : ''}
          </span>
          <ChevronDown className='text-muted-foreground size-4 transition-transform group-data-[panel-open]:rotate-180' />
        </CollapsibleTrigger>
        <CollapsibleContent className='px-3 pb-3'>{content}</CollapsibleContent>
      </Collapsible>
    )
  }
  return (
    <Message
      className='group flex-row-reverse py-1'
      from={isUser ? 'user' : 'assistant'}
    >
      <div className='w-full min-w-0 flex-1 basis-full'>
        <div className='mb-1 flex items-center gap-2 text-xs font-medium'>
          <span>
            {isUser ? t('User') : t('Assistant')}
            {props.message.name ? ` · ${props.message.name}` : ''}
          </span>
          <span className='text-muted-foreground font-normal tabular-nums'>
            {dayjs.unix(props.message.created_at).format('HH:mm:ss')}
          </span>
        </div>
        {content}
      </div>
    </Message>
  )
}
