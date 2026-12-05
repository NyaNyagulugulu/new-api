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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { cn } from '@/lib/utils'

import { ContentAuditRecordsView } from './content-audit-records-view'
import { ContentAuditSessionsView } from './content-audit-sessions-view'

type ContentAuditView = 'conversations' | 'records'

export function ContentAuditViewer(props: { enabled: boolean }) {
  const { t } = useTranslation()
  const [view, setView] = useState<ContentAuditView>('conversations')

  return (
    <Tabs
      value={view}
      onValueChange={(value) => setView(value as ContentAuditView)}
      className='flex h-full min-h-0 flex-col gap-2'
    >
      <TabsList className='w-fit shrink-0'>
        <TabsTrigger value='conversations'>{t('Conversations')}</TabsTrigger>
        <TabsTrigger value='records'>{t('Records')}</TabsTrigger>
      </TabsList>
      <TabsContent
        value='conversations'
        className={cn('min-h-0 flex-1', view !== 'conversations' && 'hidden')}
      >
        <ContentAuditSessionsView
          enabled={props.enabled && view === 'conversations'}
        />
      </TabsContent>
      <TabsContent
        value='records'
        className={cn('min-h-0 flex-1', view !== 'records' && 'hidden')}
      >
        <ContentAuditRecordsView
          enabled={props.enabled && view === 'records'}
        />
      </TabsContent>
    </Tabs>
  )
}
