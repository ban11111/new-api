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
import type { TFunction } from 'i18next'
import { useState, useMemo } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Combobox } from '@/components/ui/combobox'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group'
import {
  getImportApiOrigin,
  getOpenAIBaseUrl,
  STARLACE_WWW_ORIGIN,
} from '@/lib/api-endpoint'
import { getCurrencyDisplay } from '@/lib/currency'

import { apiKeyModelsQuery } from '../../api'

const claudeModelFields = [
  { key: 'model', labelKey: 'Primary Model', required: true },
  { key: 'haikuModel', labelKey: 'Haiku Model', required: false },
  { key: 'sonnetModel', labelKey: 'Sonnet Model', required: false },
  { key: 'opusModel', labelKey: 'Opus Model', required: false },
] as const

const primaryModelFields = [
  { key: 'model', labelKey: 'Primary Model', required: true },
] as const

const APP_CONFIGS = {
  'claude-desktop': {
    label: 'Claude Desktop',
    defaultName: 'My Claude Desktop',
    modelFields: claudeModelFields,
  },
  codex: {
    label: 'Codex',
    defaultName: 'My Codex',
    modelFields: primaryModelFields,
  },
  gemini: {
    label: 'Gemini',
    defaultName: 'My Gemini',
    modelFields: primaryModelFields,
  },
  workbuddy: {
    label: 'WorkBuddy',
    defaultName: 'My WorkBuddy',
    modelFields: primaryModelFields,
  },
  agy: {
    label: 'Antigravity',
    defaultName: 'My Antigravity',
    modelFields: primaryModelFields,
  },
} as const

type AppType = keyof typeof APP_CONFIGS

// CC Switch substitutes credentials at query time. Keep the script independent
// of the imported key and strip only the protocol suffix from the live endpoint.
function encodeUsageScript(t: TFunction): string {
  const { quotaPerUnit } = getCurrencyDisplay().config
  const script = String.raw`({
  request: {
    url: "{{baseUrl}}".replace(/(?:\/v1(?:\/chat\/completions)?)?\/*$/, "") + "/api/usage/token/",
    method: "GET",
    headers: { Authorization: "Bearer {{apiKey}}" }
  },
  extractor: function (r) {
    const d = r && r.data
    if (!d || r.code !== true || !Number.isFinite(d.total_used) ||
        (!d.unlimited_quota && !Number.isFinite(d.total_available))) {
      return { isValid: false, invalidMessage: ${JSON.stringify(t('Failed to query balance'))} }
    }
    const rate = ${Number(quotaPerUnit)}
    const key = { planName: ${JSON.stringify(t('API Key'))}, used: d.total_used / rate, unit: "USD" }
    if (d.unlimited_quota) {
      key.extra = ${JSON.stringify(t('Unlimited'))}
    } else {
      key.remaining = d.total_available / rate
      key.total = (d.total_used + d.total_available) / rate
    }
    const a = d.user_quota
    if (!a) return [key]
    return [key, { planName: ${JSON.stringify(t('Balance'))}, remaining: a.total_available / rate, used: a.total_used / rate, unit: "USD" }]
  }
})`
  return btoa(String.fromCharCode(...new TextEncoder().encode(script)))
}

function buildCCSwitchURL(
  app: AppType,
  name: string,
  models: Record<string, string>,
  apiKey: string,
  serverAddress: string,
  t: TFunction
): string {
  const params = new URLSearchParams()
  let endpoint = serverAddress
  if (app === 'codex') endpoint = getOpenAIBaseUrl(serverAddress)
  if (app === 'workbuddy') {
    endpoint = `${getOpenAIBaseUrl(serverAddress)}/chat/completions`
    params.set('apiFormat', 'openai_chat')
  }
  if (app === 'agy') {
    params.set('apiFormat', 'gemini_native')
    // Flash 3.8 exposes effort levels as model IDs in the shared desktop/CLI gateway.
    if (models.model === 'gemini-3.8-flash') {
      const model = models.model
      const gateway = {
        defaultModel: model,
        models: [model, `${model}-low`, `${model}-high`],
      }
      params.set('config', btoa(JSON.stringify({ gateway })))
    }
  }
  params.set('resource', 'provider')
  params.set('app', app)
  params.set('name', name)
  params.set('endpoint', endpoint)
  params.set('apiKey', apiKey)
  for (const [k, v] of Object.entries(models)) {
    if (v) params.set(k, v)
  }
  params.set('homepage', serverAddress)
  params.set('enabled', 'true')
  if (serverAddress.startsWith('https://')) {
    params.set('usageScript', encodeUsageScript(t))
    params.set('usageEnabled', 'true')
  }
  return `ccswitch://v1/import?${params.toString()}`
}

interface Props {
  open: boolean
  onOpenChange: (open: boolean) => void
  tokenId: number
  tokenKey?: string
  loadingKey?: boolean
  onRetryKey?: () => void
}

export function CCSwitchDialog(props: Props) {
  const { t } = useTranslation()
  const [app, setApp] = useState<AppType>('claude-desktop')
  const [name, setName] = useState<string>(
    APP_CONFIGS['claude-desktop'].defaultName
  )
  const [models, setModels] = useState<Record<string, string>>({})

  const {
    data: modelsData,
    isError,
    isPending,
    refetch,
  } = useQuery({
    ...apiKeyModelsQuery(props.tokenId),
    enabled: props.open,
  })

  const modelOptions = useMemo(() => {
    const items = modelsData?.data ?? []
    return items.map((m) => ({ value: m, label: m }))
  }, [modelsData?.data])

  const currentConfig = APP_CONFIGS[app]
  const primaryModel = models.model ?? modelsData?.default_model ?? ''
  const availableModels = modelsData?.data ?? []
  const selectedModel = availableModels.includes(primaryModel)
    ? primaryModel
    : ''
  const emptyMappings = claudeModelFields.filter(
    (field) => !field.required && !availableModels.includes(models[field.key])
  )
  let modelPlaceholder = t('Select model')
  if (isPending) {
    modelPlaceholder = t('Loading...')
  } else if (!isError && !availableModels.length) {
    modelPlaceholder = t('No models available')
  }
  let submitLabel = t('Open CC Switch')
  if (props.loadingKey) submitLabel = t('Loading...')
  else if (!props.tokenKey) submitLabel = t('Retry')

  const handleAppChange = (val: string) => {
    const appVal = val as AppType
    setApp(appVal)
    setName(APP_CONFIGS[appVal].defaultName)
    setModels({})
  }

  const handleSubmit = () => {
    if (!props.tokenKey) {
      props.onRetryKey?.()
      return
    }
    if (!selectedModel) {
      toast.warning(t('Please select a primary model'))
      return
    }
    const key = props.tokenKey.startsWith('sk-')
      ? props.tokenKey
      : `sk-${props.tokenKey}`
    const selectedModels = Object.fromEntries(
      Object.entries({ ...models, model: selectedModel }).filter(([, model]) =>
        availableModels.includes(model)
      )
    )
    const url = buildCCSwitchURL(
      app,
      name.trim() || currentConfig.defaultName,
      selectedModels,
      key,
      app === 'agy' || app === 'workbuddy'
        ? STARLACE_WWW_ORIGIN
        : getImportApiOrigin(),
      t
    )
    window.open(url, '_blank', 'noopener,noreferrer')
    props.onOpenChange(false)
  }

  const modelFields = currentConfig.modelFields.map((field) => (
    <div key={field.key} className='min-w-0 space-y-1'>
      <Label htmlFor={`cc-switch-${field.key}`} required={field.required}>
        {t(field.labelKey)}
      </Label>
      <Combobox
        className='max-[380px]:[&_[data-align=inline-end]]:pr-0.5 max-[380px]:[&_input]:px-1'
        id={`cc-switch-${field.key}`}
        aria-label={t(field.labelKey)}
        options={modelOptions}
        value={field.key === 'model' ? selectedModel : models[field.key] || ''}
        onValueChange={(v) =>
          setModels((prev) => ({ ...prev, [field.key]: v ?? '' }))
        }
        placeholder={modelPlaceholder}
        emptyText={t('No models found')}
      />
    </div>
  ))

  return (
    <Dialog
      open={props.open}
      onOpenChange={props.onOpenChange}
      title={t('Import to CC Switch')}
      contentClassName='max-[380px]:gap-2 max-[380px]:px-3 sm:max-w-md sm:[@media(max-height:500px)]:max-w-3xl sm:[@media(max-height:500px)]:gap-2 sm:[@media(max-height:500px)]:py-3'
      footerClassName='flex-row justify-end max-[380px]:-mx-3 max-[380px]:px-3 sm:[@media(max-height:500px)]:-mb-3 sm:[@media(max-height:500px)]:py-3'
      contentHeight='auto'
      bodyClassName='space-y-4'
      footer={
        <>
          <Button variant='outline' onClick={() => props.onOpenChange(false)}>
            {t('Cancel')}
          </Button>
          <Button
            disabled={
              props.loadingKey || (Boolean(props.tokenKey) && !selectedModel)
            }
            onClick={handleSubmit}
          >
            {submitLabel}
          </Button>
        </>
      }
    >
      <div className='space-y-3 max-[380px]:space-y-1.5 sm:[@media(max-height:500px)]:space-y-1'>
        <div className='grid gap-2 sm:[@media(max-height:500px)]:grid-cols-2'>
          <div className='space-y-2'>
            <p id='cc-switch-target' className='text-sm font-medium'>
              {t('Which AI assistant should receive this configuration?')}
            </p>
            <RadioGroup
              value={app}
              onValueChange={handleAppChange}
              aria-labelledby='cc-switch-target'
              className='flex flex-wrap gap-x-4 gap-y-0 max-[380px]:gap-x-2'
            >
              {(
                Object.entries(APP_CONFIGS) as [
                  AppType,
                  (typeof APP_CONFIGS)[AppType],
                ][]
              ).map(([key, cfg]) => (
                <div key={key} className='flex items-center gap-2'>
                  <RadioGroupItem value={key} id={`app-${key}`} />
                  <Label
                    htmlFor={`app-${key}`}
                    className='min-h-8 cursor-pointer leading-tight'
                  >
                    {cfg.label}
                  </Label>
                </div>
              ))}
            </RadioGroup>
          </div>

          <div className='space-y-2'>
            <Label htmlFor='cc-switch-name'>
              {t('Configuration name in CC Switch')}
            </Label>
            <Input
              id='cc-switch-name'
              value={name}
              onChange={(event) => setName(event.target.value)}
              placeholder={currentConfig.defaultName}
            />
          </div>
        </div>
        {app === 'claude-desktop' && (
          <div className='flex flex-wrap items-center gap-2'>
            <p className='min-w-40 flex-1 text-sm'>
              {t(
                'Set all four if possible. Non-Claude models like GPT require routing in CC Switch.'
              )}
            </p>
            <Button
              variant='outline'
              size='sm'
              className='h-auto min-h-9 max-w-full whitespace-normal'
              disabled={!selectedModel || !emptyMappings.length}
              onClick={() => {
                const additions = Object.fromEntries(
                  emptyMappings.map(({ key }) => [key, selectedModel])
                )
                setModels((prev) => ({ ...prev, ...additions }))
              }}
            >
              {t('Fill blanks with primary model')}
            </Button>
          </div>
        )}
        <div className='grid grid-cols-2 gap-3 max-[380px]:gap-2 [&>:only-child]:col-span-full sm:[@media(max-height:500px)]:grid-cols-4'>
          {modelFields}
        </div>
        <p className='text-muted-foreground text-sm'>
          {t(
            'To keep your current setup, turn off immediate switching in CC Switch before importing.'
          )}
        </p>
        {isError && (
          <div
            role='alert'
            className='flex items-center justify-between gap-2 text-sm'
          >
            {t('Failed to load models')}
            <Button variant='outline' size='sm' onClick={() => void refetch()}>
              {t('Retry')}
            </Button>
          </div>
        )}
      </div>
    </Dialog>
  )
}
