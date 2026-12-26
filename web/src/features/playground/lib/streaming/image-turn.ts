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
import type { Message, PlaygroundAttachment } from '../../types'
import { getMessageContent } from '../message/message-utils'
import { MAX_STORED_MESSAGES } from '../storage/storage-schema'

// Only supply context. The model decides whether to use the tool and which
// action to take. Attachments override the last image for this turn only.
export function imageTurn(
  messages: Message[],
  attachment?: PlaygroundAttachment
) {
  const current = messages.at(-2)
  if (current?.from !== 'user') return
  const prompt = getMessageContent(current)
  const previous = messages
    .slice(-MAX_STORED_MESSAGES - 2, -2)
    .filter((m) => m.status !== 'error' && m.from !== 'system')
  const reference = attachment
    ? undefined
    : [...previous].reverse().find((m) => m.from === 'assistant' && m.imageId)
  const history = previous
    .map((m) => ({
      role: m.from,
      content: [getMessageContent(m), m.imageId ? '[Image created]' : '']
        .filter(Boolean)
        .join('\n'),
    }))
    .filter((m) => m.content)
  return {
    prompt: prompt.trim() || '[Attachment supplied without instructions]',
    history,
    reference,
  }
}
