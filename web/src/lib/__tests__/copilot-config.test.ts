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
import { describe, expect, it } from 'vitest'

import {
  buildCopilotModelEntry,
  type CopilotModel,
  copilotProtocols,
  getCopilotModelDefaults,
} from '../copilot-config'

describe('model capabilities for Copilot', () => {
  it('keeps inconclusive checks unknown even when old tags suggest support', () => {
    const model = {
      model_name: 'reviewed-model',
      capabilities_checked_at: '2026-12-11',
      tags: '工具,图片输入',
      capabilities: ['tools'],
      input_modalities: ['image'],
    } satisfies CopilotModel
    expect(getCopilotModelDefaults(model)).toMatchObject({
      toolCalling: false,
      vision: false,
      toolsSource: 'unknown',
      visionSource: 'unknown',
    })
    expect(
      getCopilotModelDefaults({ ...model, image_input: true })
    ).toMatchObject({
      toolCalling: false,
      vision: true,
      toolsSource: 'unknown',
      visionSource: 'catalog',
    })
  })
  it('uses explicit provider booleans even when tags disagree', () => {
    expect(
      getCopilotModelDefaults({
        model_name: 'provider-model',
        tool_calling: false,
        image_input: true,
        tags: '工具',
      })
    ).toMatchObject({
      toolCalling: false,
      toolsSource: 'catalog',
      vision: true,
      visionSource: 'catalog',
    })
  })
  it('uses the published tool list and input modalities before matching tags', () => {
    expect(
      getCopilotModelDefaults({
        model_name: 'catalog-entry',
        capabilities: ['streaming'],
        input_modalities: ['text'],
        tags: '工具,图片输入',
      })
    ).toMatchObject({
      toolCalling: false,
      toolsSource: 'catalog',
      vision: false,
      visionSource: 'catalog',
    })
  })

  it.each(['工具', '工具调用', 'Function Calling', 'tool_calling'])(
    'recognizes the complete tag %s when capability lists are empty',
    (tag) => {
      expect(
        getCopilotModelDefaults({
          model_name: 'tagged',
          tags: `推理,${tag}，Image Input`,
          capabilities: [],
          input_modalities: [],
        })
      ).toMatchObject({
        toolCalling: true,
        toolsSource: 'tag',
        vision: true,
        visionSource: 'tag',
      })
    }
  )

  it('keeps ambiguous or absent tags unknown and ignores names and output modalities', () => {
    const entry = {
      model_name: 'image-tools-model',
      output_modalities: ['image'],
      tags: '多模态,文件,图像生成,no tools,not image input,1.1M',
    }
    expect(getCopilotModelDefaults(entry)).toMatchObject({
      toolCalling: false,
      vision: false,
      toolsSource: 'unknown',
      visionSource: 'unknown',
      maxInputTokens: 32000,
      maxOutputTokens: 4096,
      inputFromCatalog: false,
      outputFromCatalog: false,
    })
  })
})

describe('Copilot model entry budgets', () => {
  const endpoint = copilotProtocols[1]
  const limits = {
    model_name: 'vendor/model',
    context_length: 16384,
    max_output_tokens: 4096,
  }

  it('exports a standalone entry using the known context and output cap', () => {
    expect(getCopilotModelDefaults(limits)).toMatchObject({
      maxInputTokens: 12288,
      maxOutputTokens: 4096,
      inputFromCatalog: true,
      outputFromCatalog: true,
    })
    expect(
      buildCopilotModelEntry(limits, endpoint, 'https://example.com/prefix', {
        vision: true,
        toolCalling: false,
      })
    ).toEqual({
      id: 'vendor/model',
      name: 'vendor/model',
      apiType: 'responses',
      url: 'https://example.com/prefix/v1/responses',
      statefulResponses: false,
      vision: true,
      toolCalling: false,
      maxInputTokens: 12288,
      maxOutputTokens: 4096,
    })
  })

  it('honors a larger input override by reserving the remaining context for output', () => {
    expect(
      buildCopilotModelEntry(limits, endpoint, '', { maxInputTokens: 16000 })
    ).toMatchObject({ maxInputTokens: 16000, maxOutputTokens: 384 })
  })

  it('uses separate input and output limits when the provider publishes both independently', () => {
    const model = {
      model_name: 'independent',
      max_input_tokens: 65536,
      max_output_tokens: 8192,
    }
    expect(getCopilotModelDefaults(model)).toMatchObject({
      maxInputTokens: 65536,
      maxOutputTokens: 8192,
      inputFromCatalog: true,
      outputFromCatalog: true,
    })
    expect(
      buildCopilotModelEntry(model, endpoint, '', { maxInputTokens: 90000 })
    ).toMatchObject({
      maxInputTokens: 65536,
      maxOutputTokens: 8192,
    })
  })

  it('keeps oversized overrides within both the context and model output limit', () => {
    expect(
      buildCopilotModelEntry(limits, endpoint, '', {
        maxInputTokens: 32768,
        maxOutputTokens: 16384,
      })
    ).toMatchObject({ maxInputTokens: 12288, maxOutputTokens: 4096 })
  })

  it('splits a short context with no output cap and retains editable budget sources', () => {
    expect(
      getCopilotModelDefaults({ model_name: 'small', context_length: 2048 })
    ).toMatchObject({
      maxInputTokens: 1024,
      maxOutputTokens: 1024,
      inputFromCatalog: false,
      outputFromCatalog: false,
    })
    expect(() =>
      buildCopilotModelEntry(
        { model_name: 'one', context_length: 1 },
        endpoint,
        ''
      )
    ).toThrow(RangeError)
  })
})
