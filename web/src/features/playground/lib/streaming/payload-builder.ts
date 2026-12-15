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
import type {
  ChatCompletionRequest,
  Message,
  PlaygroundAttachment,
  PlaygroundConfig,
  ParameterEnabled,
} from '../../types'
import {
  buildMessageContent,
  formatMessageForAPI,
  isValidMessage,
} from '../message/message-utils'

/**
 * Build API request payload from messages and config
 */
export function buildChatCompletionPayload(
  messages: Message[],
  config: PlaygroundConfig,
  parameterEnabled: ParameterEnabled,
  attachment?: PlaygroundAttachment,
  webSearch = false
): ChatCompletionRequest {
  // An attachment belongs to this submission only. Never put its bytes in history.
  const processedMessages = messages
    .filter(isValidMessage)
    .map(formatMessageForAPI)
  const current = processedMessages.at(-1)
  if (
    attachment &&
    current?.role === 'user' &&
    typeof current.content === 'string'
  ) {
    if (attachment.kind === 'image') {
      current.content = buildMessageContent(current.content, [attachment.value])
    } else {
      current.content = [
        current.content,
        `[${attachment.name}]\n${attachment.value}`,
      ]
        .filter(Boolean)
        .join('\n\n')
    }
  }

  // An attachment-only turn has no user text to replay on later requests.
  const requestMessages = processedMessages.filter(
    (message) => message.role !== 'user' || message.content !== ''
  )

  const payload: ChatCompletionRequest = {
    model: config.model,
    group: config.group,
    messages: requestMessages,
    stream: config.stream,
  }

  if (webSearch) payload.web_search_options = { search_context_size: 'medium' }

  if (parameterEnabled.temperature) {
    payload.temperature = config.temperature
  }

  if (parameterEnabled.top_p) {
    payload.top_p = config.top_p
  }

  if (parameterEnabled.max_tokens) {
    payload.max_tokens = config.max_tokens
  }

  if (parameterEnabled.frequency_penalty) {
    payload.frequency_penalty = config.frequency_penalty
  }

  if (parameterEnabled.presence_penalty) {
    payload.presence_penalty = config.presence_penalty
  }

  if (parameterEnabled.seed && config.seed !== null) {
    payload.seed = config.seed
  }

  return payload
}
