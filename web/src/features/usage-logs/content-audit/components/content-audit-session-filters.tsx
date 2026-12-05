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
import { Filter, Search, X } from 'lucide-react'
import { useEffect, useState, type FormEvent } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { Combobox } from '@/components/ui/combobox'
import { Input } from '@/components/ui/input'
import {
  InputGroup,
  InputGroupAddon,
  InputGroupButton,
  InputGroupInput,
} from '@/components/ui/input-group'

import { CompactDateTimeRangePicker } from '../../components/compact-date-time-range-picker'
import type { ContentAuditSessionFilters } from '../api'
import {
  CONTENT_AUDIT_KINDS,
  contentAuditKindLabel,
} from '../lib/content-audit'

export function ContentAuditSessionFilterPanel(props: {
  filters: ContentAuditSessionFilters
  onChange: (patch: Partial<ContentAuditSessionFilters>) => void
  onReset: () => void
}) {
  const { t } = useTranslation()
  const [draft, setDraft] = useState(props.filters.q ?? '')
  const [usernameDraft, setUsernameDraft] = useState(
    props.filters.username ?? ''
  )
  const [modelDraft, setModelDraft] = useState(props.filters.model_name ?? '')
  const [advancedOpen, setAdvancedOpen] = useState(false)
  useEffect(() => {
    setDraft(props.filters.q ?? '')
  }, [props.filters.q])
  useEffect(() => {
    setUsernameDraft(props.filters.username ?? '')
  }, [props.filters.username])
  useEffect(() => {
    setModelDraft(props.filters.model_name ?? '')
  }, [props.filters.model_name])

  const submitSearch = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    props.onChange({ q: draft.trim() || undefined })
  }
  const clearSearch = () => {
    setDraft('')
    props.onChange({ q: undefined })
  }
  const advancedCount = [
    props.filters.username,
    props.filters.model_name,
    props.filters.start_timestamp,
    props.filters.end_timestamp,
  ].filter(Boolean).length

  return (
    <div className='space-y-2 border-b p-3'>
      <form onSubmit={submitSearch}>
        <InputGroup className='h-9'>
          <InputGroupAddon>
            <Search aria-hidden='true' />
          </InputGroupAddon>
          <InputGroupInput
            value={draft}
            onChange={(event) => setDraft(event.target.value)}
            placeholder={t('Search conversation content, e.g. politics')}
            aria-label={t('Search conversation content')}
            autoComplete='off'
          />
          {draft && (
            <InputGroupAddon align='inline-end'>
              <InputGroupButton
                type='button'
                onClick={clearSearch}
                aria-label={t('Clear search')}
                size='icon-xs'
              >
                <X className='size-3.5' />
              </InputGroupButton>
            </InputGroupAddon>
          )}
        </InputGroup>
      </form>
      <Collapsible
        open={advancedOpen}
        onOpenChange={setAdvancedOpen}
        className='space-y-2'
      >
        <div className='flex items-center gap-2'>
          <Combobox
            options={[
              { value: 'all', label: t('All content types') },
              ...CONTENT_AUDIT_KINDS.map((kind) => ({
                value: kind,
                label: t(contentAuditKindLabel(kind)),
              })),
            ]}
            value={props.filters.kind ?? 'all'}
            onValueChange={(value) => {
              if (value !== null) {
                props.onChange({ kind: value === 'all' ? undefined : value })
              }
            }}
            aria-label={t('Content type')}
            className='min-w-0 flex-1'
          />
          <CollapsibleTrigger
            render={
              <Button
                type='button'
                variant='ghost'
                size='sm'
                className='text-muted-foreground hover:text-foreground h-8 gap-1 px-2'
              />
            }
          >
            <Filter className='size-3.5' />
            {t('Filters')}
            {advancedCount > 0 && (
              <span className='bg-primary text-primary-foreground inline-flex size-4 items-center justify-center rounded-full text-[10px]'>
                {advancedCount}
              </span>
            )}
          </CollapsibleTrigger>
        </div>
        <CollapsibleContent className='space-y-2 pt-1'>
          <Input
            value={usernameDraft}
            onChange={(event) => setUsernameDraft(event.target.value)}
            onBlur={() =>
              props.onChange({
                username: usernameDraft.trim() || undefined,
              })
            }
            onKeyDown={(event) => {
              if (event.key === 'Enter') {
                event.currentTarget.blur()
              }
            }}
            placeholder={t('Username')}
            aria-label={t('Username')}
            autoComplete='off'
          />
          <Input
            value={modelDraft}
            onChange={(event) => setModelDraft(event.target.value)}
            onBlur={() =>
              props.onChange({
                model_name: modelDraft.trim() || undefined,
              })
            }
            onKeyDown={(event) => {
              if (event.key === 'Enter') {
                event.currentTarget.blur()
              }
            }}
            placeholder={t('Model')}
            aria-label={t('Model')}
            autoComplete='off'
          />
          <CompactDateTimeRangePicker
            start={
              props.filters.start_timestamp === undefined
                ? undefined
                : new Date(props.filters.start_timestamp * 1000)
            }
            end={
              props.filters.end_timestamp === undefined
                ? undefined
                : new Date(props.filters.end_timestamp * 1000)
            }
            onChange={({ start, end }) =>
              props.onChange({
                start_timestamp: start
                  ? Math.floor(start.getTime() / 1000)
                  : undefined,
                end_timestamp: end
                  ? Math.floor(end.getTime() / 1000)
                  : undefined,
              })
            }
          />
          <Button
            type='button'
            variant='ghost'
            size='sm'
            className='text-muted-foreground h-7 px-2 text-xs'
            onClick={() => {
              setDraft('')
              props.onReset()
            }}
          >
            {t('Reset filters')}
          </Button>
        </CollapsibleContent>
      </Collapsible>
    </div>
  )
}
