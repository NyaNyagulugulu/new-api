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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { afterAll, afterEach, beforeAll, expect, it, vi } from 'vitest'

import en from '@/i18n/locales/en.json'
import { api } from '@/lib/api'

import type { ContentAuditSession, ContentAuditSessionDetail } from '../api'
import { HighlightedText } from '../components/content-audit-highlight'
import { ContentAuditViewer } from '../components/content-audit-viewer'
import { cleanContentAuditTitle } from '../lib/content-audit'

// jsdom lacks the Web Animations API the scroll area waits on.
const getAnimationsDescriptor = Object.getOwnPropertyDescriptor(
  HTMLElement.prototype,
  'getAnimations'
)

beforeAll(() => {
  Object.defineProperty(HTMLElement.prototype, 'getAnimations', {
    configurable: true,
    value: () => [],
  })
})

afterAll(() => {
  if (getAnimationsDescriptor) {
    Object.defineProperty(
      HTMLElement.prototype,
      'getAnimations',
      getAnimationsDescriptor
    )
  } else {
    Reflect.deleteProperty(HTMLElement.prototype, 'getAnimations')
  }
})

const session: ContentAuditSession = {
  session_id: 'conversation-politics',
  user_id: 7,
  username: 'audit-user',
  token_id: 11,
  token_name: 'audit-token',
  channel_id: 21,
  channel_name: 'audit-channel',
  model_name: 'gpt-audit',
  kind: 'chat',
  title: '政治对话',
  started_at: 1788600000,
  last_activity_at: 1788600600,
  expires_at: 1788600600 + 30 * 24 * 60 * 60,
  request_count: 1,
  message_count: 2,
  node_name: 'node-a',
}

const detail: ContentAuditSessionDetail = {
  ...session,
  next_before: '',
  messages: [
    {
      id: 1,
      session_id: session.session_id,
      event_id: 'event-1',
      user_id: 7,
      role: 'user',
      text: '讨论政治局势',
      created_at: 1788600000,
    },
    {
      id: 2,
      session_id: session.session_id,
      event_id: 'event-1',
      user_id: 7,
      role: 'assistant',
      text: '这是回答',
      created_at: 1788600001,
    },
  ],
}

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

async function renderViewer() {
  const i18n = createInstance()
  await i18n.init({ lng: 'en', resources: { en } })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <I18nextProvider i18n={i18n}>
        <ContentAuditViewer enabled />
      </I18nextProvider>
    </QueryClientProvider>
  )
}

function mockAuditApi(
  sessions: ContentAuditSession[],
  detailValue: ContentAuditSessionDetail = detail
) {
  return vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/content_audit/') {
      return { data: { success: true, data: { items: [], total: 0 } } } as never
    }
    if (url === '/api/content_audit_sessions/') {
      return {
        data: {
          success: true,
          data: { items: sessions, total: sessions.length },
        },
      } as never
    }
    if (url === `/api/content_audit_sessions/${detailValue.session_id}`) {
      return { data: { success: true, data: detailValue } } as never
    }
    throw new Error(`unexpected request: ${url}`)
  })
}

it('renders retained conversations as a chat thread', async () => {
  mockAuditApi([session])
  await renderViewer()

  expect((await screen.findAllByText('政治对话')).length).toBeGreaterThan(0)
  expect(await screen.findByText('讨论政治局势')).toBeVisible()
  expect(await screen.findByText('这是回答')).toBeVisible()
})

it('submits a keyword search and highlights matching conversation text', async () => {
  const searchSession: ContentAuditSession = {
    ...session,
    match_snippet: '…讨论政治局势…',
    match_count: 1,
  }
  const get = mockAuditApi([searchSession])
  await renderViewer()
  await screen.findAllByText('政治对话')

  const searchInput = screen.getByRole('textbox', {
    name: 'Search conversation content',
  })
  await userEvent.type(searchInput, '政治{Enter}')

  await waitFor(() => {
    expect(get).toHaveBeenCalledWith(
      '/api/content_audit_sessions/',
      expect.objectContaining({
        params: expect.objectContaining({ q: '政治' }),
      })
    )
  })
  const marks = await waitFor(() => {
    const found = document.querySelectorAll('mark')
    expect(found.length).toBeGreaterThan(0)
    return found
  })
  expect([...marks].some((mark) => mark.textContent === '政治')).toBe(true)
})

it('shows the conversation list first on mobile and returns with the back button', async () => {
  const originalMatchMedia = window.matchMedia
  vi.spyOn(window, 'matchMedia').mockImplementation((query) => ({
    ...originalMatchMedia(query),
    matches: query.includes('max-width: 767px'),
  }))
  mockAuditApi([session])
  await renderViewer()

  await screen.findAllByText('政治对话')
  expect(screen.queryByText('讨论政治局势')).toBeNull()

  await userEvent.click(screen.getByRole('button', { name: /政治对话/ }))
  expect(await screen.findByText('讨论政治局势')).toBeVisible()

  await userEvent.click(
    screen.getByRole('button', { name: 'Back to conversations' })
  )
  await waitFor(() => {
    expect(screen.queryByText('讨论政治局势')).toBeNull()
  })
})

it('renders embedded tool calls as compact tool cards', async () => {
  const toolDetail: ContentAuditSessionDetail = {
    ...detail,
    messages: [
      detail.messages[0],
      {
        id: 2,
        session_id: session.session_id,
        event_id: 'event-1',
        user_id: 7,
        role: 'assistant',
        text: '[tool: pwsh]\n{"command":"gradlew assembleRelease"}',
        created_at: 1788600001,
      },
      {
        id: 3,
        session_id: session.session_id,
        event_id: 'event-1',
        user_id: 7,
        role: 'tool',
        text: 'BUILD SUCCESSFUL',
        created_at: 1788600002,
      },
      {
        id: 4,
        session_id: session.session_id,
        event_id: 'event-1',
        user_id: 7,
        role: 'assistant',
        text: '构建完成。',
        created_at: 1788600003,
      },
    ],
  }
  mockAuditApi([session], toolDetail)
  await renderViewer()

  expect(await screen.findByText('pwsh')).toBeVisible()
  expect(screen.queryByText(/^\[tool: pwsh\]/)).toBeNull()
  expect(await screen.findByText('构建完成。')).toBeVisible()
})

it('replaces the current message page when browsing older search results', async () => {
  vi.spyOn(api, 'get').mockImplementation(async (url, config) => {
    const before = (config?.params as { before?: string } | undefined)?.before
    const data = url.endsWith('/')
      ? { items: [session], total: 1 }
      : {
          ...detail,
          messages: [before ? detail.messages[0] : detail.messages[1]],
          next_before: before ? '' : '1788600001:2',
        }
    return { data: { success: true, data } } as never
  })
  await renderViewer()
  await userEvent.type(
    screen.getByRole('textbox', { name: 'Search conversation content' }),
    '政治{Enter}'
  )
  expect(await screen.findByText('这是回答')).toBeVisible()
  await userEvent.click(await screen.findByText('Previous page'))
  expect(await screen.findByText('政治', { selector: 'mark' })).toBeVisible()
  expect(screen.queryByText('这是回答')).toBeNull()
  await userEvent.click(screen.getByText('Next page'))
  expect(await screen.findByText('这是回答')).toBeVisible()
})

it('hides noisy background titles instead of showing them as conversation names', () => {
  expect(
    cleanContentAuditTitle(
      'Background subagent tilebroker finished and will do no further work'
    )
  ).toBe('')
  expect(cleanContentAuditTitle('Implement tiled split workflow')).toBe(
    'Implement tiled split workflow'
  )
})

it('keeps the full audit text without mounting a mark for every repeated search hit', () => {
  const text = `${'SQL '.repeat(1024)}end`
  const { container } = render(<HighlightedText text={text} query='sql' />)
  expect(container.textContent).toBe(text)
  expect(container.querySelector('mark')?.textContent).toBe('SQL')
  expect(container.querySelectorAll('mark').length).toBeLessThanOrEqual(64)
})
