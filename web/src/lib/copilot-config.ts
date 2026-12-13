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
  | 'max_input_tokens'
  | 'max_output_tokens'
  | 'tool_calling'
  | 'image_input'
  | 'capabilities_checked_at'
  | 'capabilities'
  | 'input_modalities'
  | 'tags'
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

const toolTags = new Set([
  'tools',
  'tool calling',
  'function calling',
  '工具',
  '工具调用',
  '工具調用',
  '工具呼叫',
  '函数调用',
  '函式呼叫',
])
const imageInputTags = new Set([
  'image input',
  'image inputs',
  '图片输入',
  '图像输入',
  '圖片輸入',
  '圖像輸入',
  '影像輸入',
  '画像入力',
])

export type CopilotCapabilitySource = 'catalog' | 'tag' | 'unknown'

function tokenLimit(value: number | undefined): number | undefined {
  return value !== undefined && Number.isSafeInteger(value) && value > 0
    ? value
    : undefined
}

export function getCopilotModelDefaults(model: CopilotModel) {
  // A completed review can leave either capability unknown.
  const legacy = model.capabilities_checked_at ? undefined : model
  // Spaces can belong to one tag, for example "function calling".
  const tags = (legacy?.tags ?? '').split(/[,，;；|\n]+/).map((tag) =>
    tag
      .trim()
      .toLowerCase()
      .replaceAll(/[-_\s]+/g, ' ')
  )
  let toolCalling = false
  let toolsSource: CopilotCapabilitySource = 'unknown'
  if (model.tool_calling !== undefined) {
    toolCalling = model.tool_calling
    toolsSource = 'catalog'
  } else if (legacy?.capabilities?.length) {
    toolCalling =
      legacy.capabilities.includes('tools') ||
      legacy.capabilities.includes('function_calling')
    toolsSource = 'catalog'
  } else if (tags.some((tag) => toolTags.has(tag))) {
    toolCalling = true
    toolsSource = 'tag'
  }

  let vision = false
  let visionSource: CopilotCapabilitySource = 'unknown'
  if (model.image_input !== undefined) {
    vision = model.image_input
    visionSource = 'catalog'
  } else if (legacy?.input_modalities?.length) {
    vision = legacy.input_modalities.includes('image')
    visionSource = 'catalog'
  } else if (legacy?.capabilities?.includes('vision')) {
    vision = true
    visionSource = 'catalog'
  } else if (tags.some((tag) => imageInputTags.has(tag))) {
    vision = true
    visionSource = 'tag'
  }

  const context = tokenLimit(model.context_length)
  const catalogInput = tokenLimit(model.max_input_tokens)
  const catalogOutput = tokenLimit(model.max_output_tokens)
  let maxOutputTokens = catalogOutput ?? 4096
  if (context && maxOutputTokens >= context) {
    maxOutputTokens = Math.floor(context / 2)
  }
  const remainingContext = context ? context - maxOutputTokens : undefined
  const maxInputTokens = Math.min(
    catalogInput ?? remainingContext ?? 32000,
    remainingContext ?? Number.MAX_SAFE_INTEGER
  )
  return {
    toolCalling,
    vision,
    toolsSource,
    visionSource,
    maxInputTokens,
    maxOutputTokens,
    inputFromCatalog:
      catalogInput === maxInputTokens ||
      Boolean(context && catalogOutput === maxOutputTokens),
    outputFromCatalog: catalogOutput === maxOutputTokens,
  }
}

export function buildCopilotModelEntry(
  model: CopilotModel,
  endpoint: CopilotEndpoint,
  baseUrl: string,
  overrides: {
    toolCalling?: boolean
    vision?: boolean
    maxInputTokens?: number
    maxOutputTokens?: number
  } = {}
) {
  const defaults = getCopilotModelDefaults(model)
  const inputOverride = tokenLimit(overrides.maxInputTokens)
  const outputOverride = tokenLimit(overrides.maxOutputTokens)
  const context = tokenLimit(model.context_length)
  if (context === 1) {
    throw new RangeError('No room for both input and output tokens')
  }
  const catalogOutput = tokenLimit(model.max_output_tokens)
  let maxOutputTokens = Math.min(
    outputOverride ?? defaults.maxOutputTokens,
    catalogOutput ?? Number.MAX_SAFE_INTEGER
  )
  let maxInputTokens = Math.min(
    inputOverride ?? defaults.maxInputTokens,
    tokenLimit(model.max_input_tokens) ?? Number.MAX_SAFE_INTEGER
  )
  if (context) {
    maxInputTokens = Math.min(maxInputTokens, context - 1)
    const reservedInput = inputOverride && !outputOverride ? maxInputTokens : 1
    maxOutputTokens = Math.min(maxOutputTokens, context - reservedInput)
    maxInputTokens = Math.min(maxInputTokens, context - maxOutputTokens)
  }
  return {
    id: model.model_name,
    name: model.model_name,
    url: baseUrl + endpoint.path,
    apiType: endpoint.apiType,
    toolCalling: overrides.toolCalling ?? defaults.toolCalling,
    vision: overrides.vision ?? defaults.vision,
    maxInputTokens,
    maxOutputTokens,
    ...(endpoint.apiType === 'responses' && { statefulResponses: false }),
  }
}
