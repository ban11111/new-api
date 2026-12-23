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
