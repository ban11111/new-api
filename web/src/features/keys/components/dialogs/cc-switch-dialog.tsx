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
import { useState, useMemo } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { Combobox } from '@/components/ui/combobox'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group'
import { useApiInfo } from '@/features/dashboard/hooks/use-status-data'
import { getUserModels } from '@/lib/api'
import { getOpenAIBaseUrl } from '@/lib/api-endpoint'
import { requireServerSuccess } from '@/lib/server-error-message'

const APP_CONFIGS = {
  claude: {
    label: 'Claude',
    defaultName: 'My Claude',
    modelFields: [
      { key: 'model', labelKey: 'Primary Model', required: true },
      { key: 'haikuModel', labelKey: 'Haiku Model', required: false },
      { key: 'sonnetModel', labelKey: 'Sonnet Model', required: false },
      { key: 'opusModel', labelKey: 'Opus Model', required: false },
    ],
  },
  codex: {
    label: 'Codex',
    defaultName: 'My Codex',
    modelFields: [{ key: 'model', labelKey: 'Primary Model', required: true }],
  },
  gemini: {
    label: 'Gemini',
    defaultName: 'My Gemini',
    modelFields: [{ key: 'model', labelKey: 'Primary Model', required: true }],
  },
} as const

type AppType = keyof typeof APP_CONFIGS

function buildCCSwitchURL(
  app: string,
  name: string,
  models: Record<string, string>,
  apiKey: string,
  serverAddress: string
): string {
  const endpoint =
    app === 'codex' ? getOpenAIBaseUrl(serverAddress) : serverAddress
  const params = new URLSearchParams()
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
  const { defaultBaseUrl } = useApiInfo()
  const [app, setApp] = useState<AppType>('claude')
  const [name, setName] = useState<string>(APP_CONFIGS.claude.defaultName)
  const [models, setModels] = useState<Record<string, string>>({})

  const {
    data: modelsData,
    isError,
    isPending,
    refetch,
  } = useQuery({
    queryKey: ['user-models-ccswitch', props.tokenId],
    queryFn: async () =>
      requireServerSuccess(await getUserModels(props.tokenId)),
    enabled: props.open,
    // Reopen with fresh permissions and group settings after edits to this key.
    gcTime: 0,
    meta: { errorToast: false },
    staleTime: 5 * 60 * 1000,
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
    const url = buildCCSwitchURL(app, name, selectedModels, key, defaultBaseUrl)
    window.open(url, '_blank', 'noopener,noreferrer')
    props.onOpenChange(false)
  }

  const [primaryField, ...optionalFields] = currentConfig.modelFields.map(
    (field) => (
      <div key={field.key} className='space-y-2'>
        <Label htmlFor={`cc-switch-${field.key}`} required={field.required}>
          {t(field.labelKey)}
        </Label>
        <Combobox
          id={`cc-switch-${field.key}`}
          aria-label={t(field.labelKey)}
          options={modelOptions}
          value={
            field.key === 'model' ? selectedModel : models[field.key] || ''
          }
          onValueChange={(v) =>
            setModels((prev) => ({ ...prev, [field.key]: v ?? '' }))
          }
          placeholder={modelPlaceholder}
          emptyText={t('No models found')}
        />
      </div>
    )
  )

  return (
    <Dialog
      open={props.open}
      onOpenChange={props.onOpenChange}
      title={t('Import to CC Switch')}
      contentClassName='sm:max-w-md'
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
      <div className='space-y-4'>
        <div className='space-y-2'>
          <Label>{t('Application')}</Label>
          <RadioGroup
            value={app}
            onValueChange={handleAppChange}
            className='flex gap-4'
          >
            {(
              Object.entries(APP_CONFIGS) as [
                AppType,
                (typeof APP_CONFIGS)[AppType],
              ][]
            ).map(([key, cfg]) => (
              <div key={key} className='flex items-center gap-2'>
                <RadioGroupItem value={key} id={`app-${key}`} />
                <Label htmlFor={`app-${key}`} className='cursor-pointer'>
                  {cfg.label}
                </Label>
              </div>
            ))}
          </RadioGroup>
        </div>

        <div className='space-y-2'>
          <Label htmlFor='cc-switch-name'>{t('Name')}</Label>
          <Input
            id='cc-switch-name'
            value={name}
            onChange={(event) => setName(event.target.value)}
            placeholder={currentConfig.defaultName}
          />
        </div>

        {primaryField}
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
        {optionalFields.length > 0 && (
          <Collapsible>
            <CollapsibleTrigger className='group flex min-h-9 items-center gap-2 text-sm font-medium'>
              {t('Optional models')}
              <ChevronDown className='size-4 group-data-[panel-open]:rotate-180' />
            </CollapsibleTrigger>
            <CollapsibleContent className='space-y-3 pt-1'>
              {optionalFields}
            </CollapsibleContent>
          </Collapsible>
        )}
      </div>
    </Dialog>
  )
}
