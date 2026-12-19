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
import { expect, test } from 'vitest'

import type { Message } from '../../../types'
import {
  formatMessageForAPI,
  createUserMessage,
} from '../../message/message-utils'
import {
  createMessageAttachments,
  getDataUrlByteLength,
  getTotalAttachmentBytes,
} from '../input-attachments'
import {
  getInputControlState,
  getSubmittableInputContent,
} from '../input-control-utils'

const imageDataUrl = 'data:image/png;base64,aGVsbG8='
const fileDataUrl = 'data:application/pdf;base64,aGVsbG8='
const audioDataUrl = 'data:audio/mpeg;base64,YXVkaW8='

test('images and files are preserved as Chat Completions content parts', async () => {
  const attachments = await createMessageAttachments([
    {
      type: 'file',
      url: imageDataUrl,
      mediaType: 'image/png',
      filename: 'diagram.png',
    },
    {
      type: 'file',
      url: fileDataUrl,
      mediaType: 'application/pdf',
      filename: 'spec.pdf',
    },
  ])
  const message: Message = createUserMessage(
    'Review these files',
    Date.now(),
    attachments
  )

  expect(formatMessageForAPI(message)).toEqual({
    role: 'user',
    content: [
      { type: 'text', text: 'Review these files' },
      { type: 'image_url', image_url: { url: imageDataUrl } },
      {
        type: 'file',
        file: {
          filename: 'spec.pdf',
          file_data: fileDataUrl,
        },
      },
    ],
  })
})

test('attachment-only messages can be submitted and sent', () => {
  const file = {
    type: 'file' as const,
    url: imageDataUrl,
    mediaType: 'image/png',
    filename: 'diagram.png',
  }

  expect(getSubmittableInputContent({ text: '  ', files: [file] })).toEqual({
    text: '',
    files: [file],
  })
  expect(
    getInputControlState({
      groups: [{ label: 'Default', value: 'default', ratio: 1 }],
      hasAttachments: true,
      hasStopHandler: false,
      models: [{ label: 'GPT-4o', value: 'gpt-4o' }],
      text: '',
    }).canSubmit
  ).toBe(true)
})

test('MP3 attachments are sent as Chat Completions input_audio parts', async () => {
  const attachments = await createMessageAttachments([
    {
      type: 'file',
      url: audioDataUrl,
      mediaType: 'audio/mpeg',
      filename: 'clip.mp3',
    },
  ])
  const message = createUserMessage('Transcribe this', Date.now(), attachments)

  expect(formatMessageForAPI(message)).toEqual({
    role: 'user',
    content: [
      { type: 'text', text: 'Transcribe this' },
      {
        type: 'input_audio',
        input_audio: {
          data: 'YXVkaW8=',
          format: 'mp3',
        },
      },
    ],
  })
})

test('audio extensions repair generic or ambiguous MIME types', async () => {
  const cases = [
    {
      url: 'data:application/octet-stream;base64,YXVkaW8=',
      mediaType: 'application/octet-stream',
      filename: 'clip.m4a',
      wantMediaType: 'audio/mp4',
    },
    {
      url: 'data:application/ogg;base64,YXVkaW8=',
      mediaType: 'application/ogg',
      filename: 'clip.ogg',
      wantMediaType: 'audio/ogg',
    },
    {
      url: 'data:video/webm;base64,YXVkaW8=',
      mediaType: 'video/webm',
      filename: 'clip.weba',
      wantMediaType: 'audio/webm',
    },
  ]

  for (const item of cases) {
    const attachments = await createMessageAttachments([
      {
        type: 'file',
        url: item.url,
        mediaType: item.mediaType,
        filename: item.filename,
      },
    ])

    expect(attachments).toEqual([
      expect.objectContaining({
        mediaType: item.wantMediaType,
        dataUrl: `data:${item.wantMediaType};base64,YXVkaW8=`,
      }),
    ])
  }
})

test('video extensions repair generic MIME types', async () => {
  const attachments = await createMessageAttachments([
    {
      type: 'file',
      url: 'data:application/octet-stream;base64,YXZpZGVv',
      mediaType: 'application/octet-stream',
      filename: 'clip.mp4',
    },
  ])

  expect(attachments).toEqual([
    expect.objectContaining({
      mediaType: 'video/mp4',
      dataUrl: 'data:video/mp4;base64,YXZpZGVv',
    }),
  ])
})

test('attachment byte totals reflect decoded payload size', async () => {
  const attachments = await createMessageAttachments([
    {
      type: 'file',
      url: imageDataUrl,
      mediaType: 'image/png',
      filename: 'diagram.png',
    },
  ])

  expect(getDataUrlByteLength(imageDataUrl)).toBe(5)
  expect(getTotalAttachmentBytes(attachments)).toBe(5)
})
