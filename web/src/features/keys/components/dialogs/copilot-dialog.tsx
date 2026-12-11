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
import { useQuery } from '@tanstack/react-query'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { CopilotConfigCopyButton } from '@/components/copilot-config-copy-button'
import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Combobox } from '@/components/ui/combobox'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { useApiInfo } from '@/features/dashboard/hooks/use-status-data'
import { pricingQueryOptions } from '@/features/pricing/api'
import { copilotProtocols, getCopilotEndpoint } from '@/lib/copilot-config'

import { apiKeyModelsQuery } from '../../api'

export function CopilotDialog(props: {
  tokenId: number
  onOpenChange: (open: boolean) => void
}) {
  const { t } = useTranslation()
  const { defaultBaseUrl, loading } = useApiInfo()
  const allowed = useQuery(apiKeyModelsQuery(props.tokenId))
  const catalog = useQuery({
    ...pricingQueryOptions,
    retry: false,
    meta: { errorToast: false },
  })
  const [choice, setChoice] = useState({ model: '', format: '', tools: false })

  const options = useMemo(() => {
    const modelsByName = new Map(
      catalog.data?.data.map((m) => [m.model_name, m])
    )
    return (allowed.data?.data ?? []).flatMap((name) => {
      const model = modelsByName.get(name)
      const types = model?.supported_endpoint_types
      const endpoints = types?.flatMap((type) => {
        const endpoint = getCopilotEndpoint(
          type,
          catalog.data?.supported_endpoint?.[type]
        )
        return endpoint ? [endpoint] : []
      })
      if (types?.length && !endpoints?.length) return []
      return [{ value: name, label: name, model, endpoints }]
    })
  }, [allowed.data, catalog.data])

  const selected =
    options.find((item) => item.value === choice.model) ??
    options.find((item) => item.value === allowed.data?.default_model) ??
    options[0]
  const endpoints = selected?.endpoints?.length
    ? selected.endpoints
    : copilotProtocols
  const currentChoice = selected?.value === choice.model ? choice : undefined
  const endpoint =
    endpoints.find((item) => item.apiType === currentChoice?.format) ??
    selected?.endpoints?.[0]
  const pending = allowed.isPending || catalog.isPending
  const showFields = !pending && !allowed.isError && selected
  const canChooseTools = selected?.model?.capabilities == null
  const toolsEnabled = currentChoice?.tools ?? false

  return (
    <Dialog
      open
      onOpenChange={props.onOpenChange}
      title={t('Copy GitHub Copilot config')}
      titleClassName='pr-7'
      contentClassName='w-[calc(100%_-_2_*_max(1rem,env(safe-area-inset-left,0px),env(safe-area-inset-right,0px)))] sm:max-w-md'
      bodyClassName='space-y-3'
      footer={
        showFields &&
        endpoint && (
          <CopilotConfigCopyButton
            model={selected.model ?? { model_name: selected.value }}
            endpoint={endpoint}
            baseUrl={defaultBaseUrl}
            loading={loading}
            toolCalling={canChooseTools ? toolsEnabled : undefined}
          />
        )
      }
    >
      {pending && <p role='status'>{t('Loading...')}</p>}
      {allowed.isError && (
        <div
          role='alert'
          className='flex flex-wrap items-center justify-between gap-2'
        >
          {t('Failed to load models')}
          <Button variant='outline' onClick={() => void allowed.refetch()}>
            {t('Retry')}
          </Button>
        </div>
      )}
      {!pending && !allowed.isError && !selected && (
        <p role='status'>{t('No models available')}</p>
      )}
      {showFields && (
        <>
          <div className='space-y-1.5'>
            <Label htmlFor='copilot-model'>{t('Primary Model')}</Label>
            <Combobox
              id='copilot-model'
              aria-label={t('Primary Model')}
              options={options}
              value={selected.value}
              onValueChange={(value) =>
                setChoice({ model: value ?? '', format: '', tools: false })
              }
              placeholder={t('Select model')}
              emptyText={t('No models found')}
            />
          </div>
          {(endpoints.length > 1 || !endpoint) && (
            <div className='space-y-1.5'>
              <Label htmlFor='copilot-format'>{t('Endpoint Type')}</Label>
              <NativeSelect
                id='copilot-format'
                className='w-full [&>select]:min-h-10'
                value={endpoint?.apiType ?? ''}
                onChange={(event) =>
                  setChoice({
                    model: selected.value,
                    format: event.target.value,
                    tools: toolsEnabled,
                  })
                }
              >
                {!selected.endpoints?.length && (
                  <NativeSelectOption value='' disabled>
                    {t('Select an API format')}
                  </NativeSelectOption>
                )}
                {endpoints.map((item) => (
                  <NativeSelectOption key={item.apiType} value={item.apiType}>
                    {item.label}
                  </NativeSelectOption>
                ))}
              </NativeSelect>
            </div>
          )}
          {canChooseTools && (
            <Label className='flex min-h-10 items-center gap-2'>
              <Checkbox
                checked={toolsEnabled}
                onCheckedChange={(tools) =>
                  setChoice({
                    model: selected.value,
                    format: currentChoice?.format ?? '',
                    tools,
                  })
                }
              />
              {t('Enable tool calling for Copilot Agent')}
            </Label>
          )}
        </>
      )}
    </Dialog>
  )
}
