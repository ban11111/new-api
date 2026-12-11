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
import { useTranslation } from 'react-i18next'

import { CopyActionButton } from '@/components/copy-button'
import { useCopyToClipboard } from '@/hooks/use-copy-to-clipboard'
import { useSystemConfigStore } from '@/stores/system-config-store'

import type { PricingModel } from '../types'

const protocols = new Map([
  ['openai', { apiType: 'chat-completions', suffix: '/chat/completions' }],
  ['openai-response', { apiType: 'responses', suffix: '/responses' }],
  ['anthropic', { apiType: 'messages', suffix: '/messages' }],
])

export function CopilotConfigCopyButton(props: {
  model: PricingModel
  endpoint: { type: string; path: string; method: string }
  baseUrl: string
  loading: boolean
}) {
  const { t } = useTranslation()
  const siteName = useSystemConfigStore((state) => state.config.systemName)
  const { copiedText, copyToClipboard } = useCopyToClipboard({
    successMessage: t(
      'Copied. Paste into chatLanguageModels.json in VS Code and keep the apiKey reference created by Custom Endpoint.'
    ),
  })
  const protocol = protocols.get(props.endpoint.type)
  if (
    !protocol ||
    props.endpoint.method.toUpperCase() !== 'POST' ||
    !props.endpoint.path.startsWith('/') ||
    !props.endpoint.path.endsWith(protocol.suffix) ||
    !props.baseUrl ||
    props.model.context_length === 1 ||
    !props.model.model_name
  ) {
    return null
  }

  const model = props.model
  // VS Code requires both token budgets. Use editable client defaults when the
  // catalog omits them, reserving room for the prompt within a known window.
  const context = model.context_length ?? 0
  const catalogOutput = model.max_output_tokens ?? 0
  const output = catalogOutput > 0 ? catalogOutput : 4096
  const maxOutputTokens =
    context > 1 && output >= context ? Math.floor(context / 2) : output
  const config = JSON.stringify(
    [
      {
        name: siteName,
        vendor: 'customendpoint',
        apiKey: '${input:gatewayApiKey}',
        apiType: protocol.apiType,
        models: [
          {
            id: model.model_name,
            name: model.model_name,
            url: props.baseUrl + props.endpoint.path,
            toolCalling: Boolean(
              model.capabilities?.includes('tools') ||
              model.capabilities?.includes('function_calling')
            ),
            vision: Boolean(
              model.input_modalities?.includes('image') ||
              model.capabilities?.includes('vision')
            ),
            maxInputTokens: context > 1 ? context - maxOutputTokens : 32000,
            maxOutputTokens,
            ...(protocol.apiType === 'responses' && {
              statefulResponses: false,
            }),
          },
        ],
      },
    ],
    null,
    2
  )

  return (
    <CopyActionButton
      onClick={() => void copyToClipboard(config)}
      isCopied={copiedText === config}
      isLoading={props.loading}
      aria-label={t('Copy GitHub Copilot config')}
      variant='outline'
      size='sm'
      className='h-auto min-h-10 max-w-full whitespace-normal'
    >
      {t('Copy GitHub Copilot config')}
    </CopyActionButton>
  )
}
