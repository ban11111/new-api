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
import { ChevronDown } from 'lucide-react'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { CopilotConfigCopyButton } from '@/components/copilot-config-copy-button'
import { Dialog } from '@/components/dialog'
import { MultiSelect } from '@/components/multi-select'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { useApiInfo } from '@/features/dashboard/hooks/use-status-data'
import { pricingQueryOptions } from '@/features/pricing/api'
import { toIntlLocale } from '@/i18n/languages'
import {
  buildCopilotModelEntry,
  type CopilotModel,
  copilotProtocols,
  getCopilotEndpoint,
  getCopilotModelDefaults,
} from '@/lib/copilot-config'
import { formatNumber } from '@/lib/format'

import { apiKeyModelsQuery } from '../../api'

type ModelSettings = {
  format?: string
  toolCalling?: boolean
  vision?: boolean
  maxInputTokens?: string
  maxOutputTokens?: string
}

export function CopilotDialog(props: {
  tokenId: number
  onOpenChange: (open: boolean) => void
}) {
  const { t, i18n } = useTranslation()
  const { defaultBaseUrl, loading } = useApiInfo()
  const allowed = useQuery(apiKeyModelsQuery(props.tokenId))
  const catalog = useQuery({
    ...pricingQueryOptions,
    retry: false,
    meta: { errorToast: false },
  })
  // Until the user changes the selection, include all models allowed by this key.
  const [selectedIds, setSelectedIds] = useState<string[] | null>(null)
  const [settings, setSettings] = useState(new Map<string, ModelSettings>())
  const [editing, setEditing] = useState('')
  const [expanded, setExpanded] = useState(false)

  const options = useMemo(() => {
    const modelsByName = new Map(
      catalog.data?.data?.map((m) => [m.model_name, m])
    )
    return [...new Set(allowed.data?.data)].flatMap((name) => {
      const model = modelsByName.get(name)
      if (!name || model?.context_length === 1) return []
      const types = model?.supported_endpoint_types
      const preferred = model?.preferred_endpoint_type
      const available =
        preferred && types?.includes(preferred)
          ? [preferred, ...types.filter((type) => type !== preferred)]
          : (types ?? [])
      const endpoints = available.flatMap((type) => {
        const endpoint = getCopilotEndpoint(
          type,
          catalog.data?.supported_endpoint?.[type]
        )
        return endpoint ? [endpoint] : []
      })
      if (types?.length && !endpoints.length) return []
      const configModel: CopilotModel = model ?? { model_name: name }
      return [
        {
          value: name,
          label: name,
          model: configModel,
          endpoints,
        },
      ]
    })
  }, [allowed.data, catalog.data])

  const selectedSet = selectedIds && new Set(selectedIds)
  const selected = options
    .filter((item) => !selectedSet || selectedSet.has(item.value))
    .map((option) => {
      const choice = settings.get(option.value)
      const defaults = getCopilotModelDefaults(option.model)
      const endpoints = option.endpoints.length
        ? option.endpoints
        : copilotProtocols
      const endpoint =
        endpoints.find((item) => item.apiType === choice?.format) ??
        option.endpoints[0]
      const maxInputTokens = Number(
        choice?.maxInputTokens ?? defaults.maxInputTokens
      )
      const maxOutputTokens = Number(
        choice?.maxOutputTokens ?? defaults.maxOutputTokens
      )
      const context = option.model.context_length ?? 0
      const inputLimit = option.model.max_input_tokens ?? 0
      const outputLimit = option.model.max_output_tokens ?? 0
      const validBudget =
        Number.isSafeInteger(maxInputTokens) &&
        maxInputTokens > 0 &&
        Number.isSafeInteger(maxOutputTokens) &&
        maxOutputTokens > 0 &&
        (context <= 0 || maxInputTokens + maxOutputTokens <= context) &&
        (inputLimit <= 0 || maxInputTokens <= inputLimit) &&
        (outputLimit <= 0 || maxOutputTokens <= outputLimit)
      return {
        ...option,
        endpoints,
        endpoint,
        defaults,
        choice,
        maxInputTokens,
        maxOutputTokens,
        validBudget,
      }
    })
  const missing = selected.filter((item) => !item.endpoint)
  const invalidBudget = selected.find((item) => !item.validBudget)
  const incomplete = selected.filter(
    (item) => !item.endpoint || !item.validBudget
  )
  const editingOptions = incomplete.length ? incomplete : selected
  const active =
    editingOptions.find((item) => item.value === editing) ?? editingOptions[0]
  const pending = allowed.isPending || catalog.isPending
  const ready =
    !pending &&
    !allowed.isError &&
    !missing.length &&
    !invalidBudget &&
    Boolean(defaultBaseUrl)
  const entries = ready
    ? selected.flatMap((item) =>
        item.endpoint
          ? [
              buildCopilotModelEntry(
                item.model,
                item.endpoint,
                defaultBaseUrl,
                {
                  toolCalling: item.choice?.toolCalling,
                  vision: item.choice?.vision,
                  maxInputTokens: item.maxInputTokens,
                  maxOutputTokens: item.maxOutputTokens,
                }
              ),
            ]
          : []
      )
    : []
  const update = (change: ModelSettings) => {
    if (!active) return
    setEditing(active.value)
    setSettings((previous) =>
      new Map(previous).set(active.value, {
        ...previous.get(active.value),
        ...change,
      })
    )
    setExpanded(true)
  }
  const sourceLabels = {
    catalog: t('Catalog data'),
    tag: t('Model tag'),
    unknown: t('Unknown'),
  }
  const allSelected = options.length === selected.length
  const forceExpanded = Boolean(missing.length || invalidBudget)
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  return (
    <Dialog
      open
      onOpenChange={props.onOpenChange}
      title={t('Copy GitHub Copilot config')}
      description={t(
        'In chatLanguageModels.json, replace the models array of your Custom Endpoint, including [ and ], with the copied array.'
      )}
      titleClassName='pr-7'
      contentClassName='w-[calc(100%_-_2_*_max(1rem,env(safe-area-inset-left,0px),env(safe-area-inset-right,0px)))] sm:max-w-md'
      bodyClassName='space-y-3'
      footer={
        <CopilotConfigCopyButton
          label={t('Copy models')}
          models={entries}
          loading={pending || loading}
        />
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
      {!pending && !allowed.isError && !options.length && (
        <p role='status'>{t('No models available')}</p>
      )}
      {!pending && !allowed.isError && options.length > 0 && (
        <>
          <div className='space-y-1'>
            <div className='flex items-center justify-between gap-2'>
              <Label htmlFor='copilot-models'>{t('Models')}</Label>
              <Button
                variant='ghost'
                size='sm'
                onClick={() => setSelectedIds(allSelected ? [] : null)}
              >
                {allSelected ? t('Clear all') : t('Select all')}
              </Button>
            </div>
            <MultiSelect
              id='copilot-models'
              options={options}
              selected={selected.map((item) => item.value)}
              onChange={setSelectedIds}
              placeholder={t('Select models')}
              emptyText={t('No models found')}
              renderSelectedSummary={(values) =>
                t('{{n}} model(s) selected', {
                  n: formatNumber(values.length, locale),
                })
              }
            />
          </div>
          {active && (
            <Collapsible
              open={expanded || forceExpanded}
              onOpenChange={setExpanded}
            >
              {missing.length > 0 ? (
                <p role='status' className='text-sm'>
                  {t('Choose an API format for each remaining model.')}
                </p>
              ) : (
                <CollapsibleTrigger
                  render={<Button variant='ghost' size='sm' />}
                  className='group'
                >
                  {t('Model settings')}
                  <ChevronDown className='size-4 group-data-[panel-open]:rotate-180' />
                </CollapsibleTrigger>
              )}
              <CollapsibleContent className='space-y-2 pt-2 [@media(max-height:700px)]:space-y-1 [@media(max-height:700px)]:pt-1'>
                <div className='space-y-1'>
                  <Label htmlFor='copilot-edit-model'>{t('Model')}</Label>
                  <NativeSelect
                    id='copilot-edit-model'
                    value={active.value}
                    onChange={(event) => setEditing(event.target.value)}
                    className='w-full [&>select]:min-h-10'
                  >
                    {editingOptions.map((item) => (
                      <NativeSelectOption key={item.value} value={item.value}>
                        {item.label}
                      </NativeSelectOption>
                    ))}
                  </NativeSelect>
                </div>
                {(active.endpoints.length > 1 || !active.endpoint) && (
                  <div className='space-y-1'>
                    <Label htmlFor='copilot-format'>{t('Endpoint Type')}</Label>
                    <NativeSelect
                      id='copilot-format'
                      className='w-full [&>select]:min-h-10'
                      value={active.endpoint?.apiType ?? ''}
                      onChange={(event) =>
                        update({ format: event.target.value })
                      }
                    >
                      {!active.endpoint && (
                        <NativeSelectOption value='' disabled>
                          {t('Select an API format')}
                        </NativeSelectOption>
                      )}
                      {active.endpoints.map((item) => (
                        <NativeSelectOption
                          key={item.apiType}
                          value={item.apiType}
                        >
                          {item.label}
                        </NativeSelectOption>
                      ))}
                    </NativeSelect>
                  </div>
                )}
                {(
                  [
                    [
                      'toolCalling',
                      t('Enable tool calling for Copilot Agent'),
                      active.defaults.toolsSource,
                    ],
                    ['vision', t('Image input'), active.defaults.visionSource],
                  ] as const
                ).map(([field, label, source]) => (
                  <div
                    key={field}
                    className='flex min-h-9 items-center justify-between gap-2'
                  >
                    <Label className='min-h-9'>
                      <Checkbox
                        checked={
                          active.choice?.[field] ?? active.defaults[field]
                        }
                        onCheckedChange={(value) => update({ [field]: value })}
                      />
                      {label}
                    </Label>
                    <span className='text-muted-foreground shrink-0 text-xs'>
                      {active.choice?.[field] !== undefined
                        ? t('Custom')
                        : sourceLabels[source]}
                    </span>
                  </div>
                ))}
                {Boolean(
                  active.model.context_length || active.model.max_output_tokens
                ) && (
                  <p className='text-muted-foreground flex flex-wrap gap-x-3 text-xs'>
                    {active.model.context_length ? (
                      <span>
                        {t('Context')}{' '}
                        {formatNumber(active.model.context_length, locale)}
                      </span>
                    ) : null}
                    {active.model.max_output_tokens ? (
                      <span>
                        {t('Max output')}{' '}
                        {formatNumber(active.model.max_output_tokens, locale)}
                      </span>
                    ) : null}
                  </p>
                )}
                <div className='grid grid-cols-2 gap-3'>
                  {(
                    [
                      [
                        'maxInputTokens',
                        t('Input tokens'),
                        active.defaults.inputFromCatalog
                          ? t('Catalog data')
                          : t('Default'),
                      ],
                      [
                        'maxOutputTokens',
                        t('Output tokens'),
                        active.defaults.outputFromCatalog
                          ? t('Catalog data')
                          : t('Default'),
                      ],
                    ] as const
                  ).map(([field, label, source]) => (
                    <div className='min-w-0 space-y-1' key={field}>
                      <Label htmlFor={field}>{label}</Label>
                      <Input
                        id={field}
                        type='number'
                        min={1}
                        step={1}
                        aria-invalid={!active.validBudget}
                        value={active.choice?.[field] ?? active.defaults[field]}
                        onChange={(event) =>
                          update({ [field]: event.target.value })
                        }
                      />
                      <span className='text-muted-foreground text-xs'>
                        {active.choice?.[field] != null ? t('Custom') : source}
                      </span>
                    </div>
                  ))}
                </div>
                {!active.validBudget && (
                  <p role='alert' className='text-destructive text-sm'>
                    {t(
                      'Use positive whole numbers within the model’s published token limits.'
                    )}
                  </p>
                )}
              </CollapsibleContent>
            </Collapsible>
          )}
        </>
      )}
    </Dialog>
  )
}
