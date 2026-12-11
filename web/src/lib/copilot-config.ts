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
import type { PricingModel } from '@/features/pricing/types'

export type CopilotModel = Pick<
  PricingModel,
  | 'model_name'
  | 'context_length'
  | 'max_output_tokens'
  | 'capabilities'
  | 'input_modalities'
>

export const copilotProtocols = [
  {
    type: 'openai',
    apiType: 'chat-completions',
    label: 'Chat Completions',
    path: '/v1/chat/completions',
  },
  {
    type: 'openai-response',
    apiType: 'responses',
    label: 'Responses',
    path: '/v1/responses',
  },
  {
    type: 'anthropic',
    apiType: 'messages',
    label: 'Messages',
    path: '/v1/messages',
  },
] as const

export type CopilotEndpoint = {
  apiType: (typeof copilotProtocols)[number]['apiType']
  label: string
  path: string
}

export function getCopilotEndpoint(
  type: string,
  endpoint?: { method?: string; path?: string }
): CopilotEndpoint | undefined {
  const protocol = copilotProtocols.find((item) => item.type === type)
  const path = endpoint?.path
  if (
    !protocol ||
    (endpoint?.method ?? 'POST').toUpperCase() !== 'POST' ||
    !path?.startsWith('/') ||
    !path.endsWith(protocol.path.slice('/v1'.length))
  ) {
    return undefined
  }
  return { apiType: protocol.apiType, label: protocol.label, path }
}
