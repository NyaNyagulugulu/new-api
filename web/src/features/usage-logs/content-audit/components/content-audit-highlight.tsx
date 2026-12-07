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

const MAX_HIGHLIGHTS = 64

function splitHighlightedText(text: string, query: string) {
  const regex = new RegExp(`(${escapeRegExp(query)})`, 'gi')
  const parts: { key: string; text: string; match: boolean }[] = []
  let matchCount = 0
  let lastIndex = 0
  let match: RegExpExecArray | null
  while ((match = regex.exec(text)) !== null) {
    if (match.index > lastIndex) {
      parts.push({
        key: `${parts.length}:${lastIndex}`,
        text: text.slice(lastIndex, match.index),
        match: false,
      })
    }
    if (matchCount < MAX_HIGHLIGHTS) {
      parts.push({
        key: `${parts.length}:${match.index}`,
        text: match[0],
        match: true,
      })
    } else {
      const previous = parts.at(-1)
      if (previous && !previous.match) {
        previous.text += match[0]
      } else {
        parts.push({
          key: `${parts.length}:${match.index}`,
          text: match[0],
          match: false,
        })
      }
    }
    matchCount += 1
    lastIndex = match.index + match[0].length
    if (match[0].length === 0) regex.lastIndex += 1
  }
  if (lastIndex < text.length) {
    parts.push({
      key: `${parts.length}:${lastIndex}`,
      text: text.slice(lastIndex),
      match: false,
    })
  }
  return parts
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
