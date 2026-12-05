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
import { Fragment } from 'react'

import { escapeRegExp } from '../lib/highlight'

function splitHighlightedText(text: string, query: string) {
  const regex = new RegExp(`(${escapeRegExp(query)})`, 'gi')
  return text.split(regex).map((part, index) => ({
    key: `${index}:${part.length}`,
    text: part,
    match: part.toLowerCase() === query.toLowerCase(),
  }))
}

export function HighlightedText(props: {
  text: string
  query?: string
  className?: string
}) {
  const keyword = props.query?.trim()
  if (!keyword) {
    return <span className={props.className}>{props.text}</span>
  }
  return (
    <span className={props.className}>
      {splitHighlightedText(props.text, keyword).map((part) => (
        <Fragment key={part.key}>
          {part.match ? (
            <mark className='text-foreground rounded-sm bg-amber-200/90 px-0.5 dark:bg-amber-400/35'>
              {part.text}
            </mark>
          ) : (
            part.text
          )}
        </Fragment>
      ))}
    </span>
  )
}
