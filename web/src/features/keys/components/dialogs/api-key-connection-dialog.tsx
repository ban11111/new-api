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
import { Link } from '@tanstack/react-router'
import { ArrowRightLeft, Bot, Code2, Copy } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { CodeBlockFrame } from '@/components/ai-elements/code-block'
import { CopyButton } from '@/components/copy-button'
import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { useApiInfo } from '@/features/dashboard/hooks/use-status-data'
import { pricingQueryOptions } from '@/features/pricing/api'
import { ENDPOINT_TYPES } from '@/features/pricing/constants'
import { useStatus } from '@/hooks/use-status'
import { getOpenAIBaseUrl } from '@/lib/api-endpoint'
import { copyToClipboard } from '@/lib/copy-to-clipboard'
import { getModuleAccessFromStatus } from '@/lib/nav-modules'
import { curlWithKey } from '@/lib/terminal-examples'

import { apiKeyModelsQuery } from '../../api'
import type { ConnectionKey } from '../../types'
import { useApiKeys } from '../api-keys-provider'

export function ApiKeyConnectionDialog({
  keys,
  preferredModel,
}: {
  keys: ConnectionKey[]
  preferredModel?: string
}) {
  const { t } = useTranslation()
  const { openConnection, setOpen, resolveRealKey, loadingKeys } = useApiKeys()
  const { defaultBaseUrl, loading } = useApiInfo()
  const [testing, setTesting] = useState(false)
  const [keyIndex, setKeyIndex] = useState(0)
  const selected = keys[keyIndex]
  const pendingCopy = useRef<AbortController | null>(null)
  useEffect(() => () => pendingCopy.current?.abort(), [])
  const baseUrl = getOpenAIBaseUrl(defaultBaseUrl)

  const copySelectedKey = async () => {
    const request = new AbortController()
    pendingCopy.current?.abort()
    pendingCopy.current = request
    const key = await resolveRealKey(selected.id)
    if (!key || request.signal.aborted) return
    if (await copyToClipboard(key)) toast.success(t('Copied'))
    else toast.error(t('Failed to copy to clipboard'))
  }

  return (
    <Dialog
      open
      onOpenChange={(nextOpen) => {
        if (!nextOpen) {
          pendingCopy.current?.abort()
          setOpen(null)
        }
      }}
      title={t('Connect this API key')}
      contentClassName='w-[calc(100%_-_2_*_max(1rem,env(safe-area-inset-left,0px),env(safe-area-inset-right,0px)))] sm:max-w-lg'
      titleClassName='pr-7'
      bodyClassName='space-y-3 [@media(max-height:480px)]:space-y-1'
    >
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <div className='min-w-0 flex-1'>
          <div className='text-muted-foreground text-xs'>{t('API Key')}</div>
          {keys.length > 1 ? (
            <NativeSelect
              aria-label={t('API Key')}
              className='mt-1 w-full [&>select]:min-h-10'
              value={keyIndex}
              onChange={(event) => {
                pendingCopy.current?.abort()
                setKeyIndex(Number(event.target.value))
              }}
            >
              {keys.map((key, index) => (
                <NativeSelectOption key={key.id} value={index}>
                  {key.name}
                </NativeSelectOption>
              ))}
            </NativeSelect>
          ) : (
            <p className='font-medium break-all'>{selected.name}</p>
          )}
        </div>
        <Button
          variant='outline'
          className='min-h-10'
          disabled={loadingKeys[selected.id]}
          onClick={copySelectedKey}
        >
          <Copy />
          {t('Copy API key')}
        </Button>
      </div>
      {!testing && (
        <div className='bg-muted/30 space-y-1 rounded-lg border p-3'>
          <div className='text-muted-foreground text-xs'>
            {t('OpenAI-compatible Base URL')}
          </div>
          {loading ? (
            <p role='status'>{t('Loading...')}</p>
          ) : (
            <code className='text-sm break-all'>{baseUrl}</code>
          )}
        </div>
      )}
      <Collapsible open={testing} onOpenChange={setTesting}>
        <div className='flex flex-wrap gap-2 [&_button]:h-auto [&_button]:min-h-10 [&_button]:max-w-full [&_button]:whitespace-normal'>
          <CollapsibleTrigger
            render={
              <Button
                variant={testing ? 'secondary' : 'outline'}
                disabled={loading}
              />
            }
          >
            <Code2 />
            {testing ? t('Back') : t('Test a model')}
          </CollapsibleTrigger>
          {!testing && (
            <>
              {!loading && (
                <CopyButton
                  value={baseUrl}
                  variant='default'
                  size='default'
                  tooltip={t('Copy base URL')}
                >
                  {t('Copy base URL')}
                </CopyButton>
              )}
              <Button
                variant='outline'
                disabled={loading}
                onClick={() => {
                  pendingCopy.current?.abort()
                  openConnection([selected], 'cc-switch')
                }}
              >
                <ArrowRightLeft />
                {t('Import to CC Switch')}
              </Button>
              <Button
                variant='outline'
                disabled={loading}
                aria-haspopup='dialog'
                aria-label={t('Copy GitHub Copilot config')}
                title={t('Copy GitHub Copilot config')}
                onClick={() => {
                  pendingCopy.current?.abort()
                  openConnection([selected], 'copilot')
                }}
              >
                <Bot aria-hidden='true' />
                GitHub Copilot
              </Button>
            </>
          )}
        </div>
        <CollapsibleContent className='mt-3 space-y-2 [@media(max-height:480px)]:mt-1 [@media(max-height:480px)]:grid [@media(max-height:480px)]:grid-cols-2 [@media(max-height:480px)]:items-center [@media(max-height:480px)]:gap-x-3'>
          <ModelTest
            key={selected.id}
            tokenId={selected.id}
            baseUrl={baseUrl}
            preferredModel={preferredModel}
          />
        </CollapsibleContent>
      </Collapsible>
    </Dialog>
  )
}

function ModelTest(props: {
  tokenId: number
  baseUrl: string
  preferredModel?: string
}) {
  const { t } = useTranslation()
  const { status } = useStatus()
  const pricingEnabled = getModuleAccessFromStatus(status, 'pricing').enabled
  const models = useQuery({ ...apiKeyModelsQuery(props.tokenId), retry: false })
  const catalog = useQuery({
    ...pricingQueryOptions,
    enabled: pricingEnabled,
    retry: false,
    meta: { errorToast: false },
  })
  const [choice, setChoice] = useState<string>()
  if (models.isPending || (pricingEnabled && catalog.isPending)) {
    return <LoadingState inline message={t('Loading...')} />
  }
  if (models.isError || (pricingEnabled && catalog.isError)) {
    return (
      <ErrorState
        className='col-span-full min-h-0 gap-2 p-2'
        title={t('Failed to load models')}
        onRetry={() => {
          if (models.isError) void models.refetch()
          if (catalog.isError) void catalog.refetch()
        }}
      />
    )
  }
  const available = models.data.data
  const chat = new Set(
    catalog.data?.data
      ?.filter((m) =>
        m.supported_endpoint_types?.includes(ENDPOINT_TYPES.OPENAI)
      )
      .map((m) => m.model_name)
  )
  const options = pricingEnabled ? available.filter((id) => chat.has(id)) : []
  const initial = models.data.default_model
  const preferred = initial && options.includes(initial) ? initial : options[0]
  const selected = choice ?? props.preferredModel ?? preferred
  const model = selected && options.includes(selected) ? selected : ''
  const example = model
    ? curlWithKey(`${props.baseUrl}/chat/completions`, undefined, {
        model,
        messages: [{ role: 'user', content: 'Reply OK' }],
      })
    : curlWithKey(`${props.baseUrl}/models`)
  return (
    <>
      {options.length > 0 &&
        props.preferredModel &&
        !options.includes(props.preferredModel) &&
        !choice && (
          <p role='status' className='text-sm wrap-anywhere'>
            {t('Chat is unavailable for {{model}} with this key.', {
              model: props.preferredModel,
            })}
          </p>
        )}
      {options.length > 0 ? (
        <NativeSelect
          aria-label={t('Model name')}
          className='w-full [&>select]:min-h-11'
          value={model}
          onChange={(event) => setChoice(event.target.value)}
        >
          {options.map((id) => (
            <NativeSelectOption key={id} value={id}>
              {id}
            </NativeSelectOption>
          ))}
          <NativeSelectOption value=''>GET /v1/models</NativeSelectOption>
        </NativeSelect>
      ) : (
        <p role='status' className='text-sm'>
          {t(
            'No chat models found. List model IDs or check the key’s line and restrictions.'
          )}
        </p>
      )}
      <p className='text-muted-foreground text-sm'>
        {model
          ? t(
              'Run in Bash or zsh. Paste your key when prompted. Look for OK in the reply.'
            )
          : t(
              'Run the command in Bash or zsh. At the API Key prompt, click Copy API key above, paste it and press Enter. The key stays hidden and the command lists your models.'
            )}
      </p>
      {model && (
        <p className='text-sm font-medium'>
          {t('Running this request may incur charges.')}
        </p>
      )}
      <div className='flex flex-wrap items-center gap-x-4 gap-y-1'>
        <CopyButton
          value={example}
          size='default'
          className='min-h-10'
          variant='default'
          tooltip={t('Copy code')}
        >
          {t('Copy code')}
        </CopyButton>
        <Link
          className='text-primary inline-flex min-h-10 items-center text-sm underline'
          to='/usage-logs'
        >
          {t('Usage Logs')}
        </Link>
      </div>
      <Collapsible className='col-span-full'>
        <CollapsibleTrigger
          render={<Button variant='ghost' className='min-h-10' />}
        >
          {t('Code samples')}
        </CollapsibleTrigger>
        <CollapsibleContent>
          <CodeBlockFrame showToolbar title='cURL'>
            <pre className='p-3 font-mono text-xs leading-relaxed wrap-anywhere whitespace-pre-wrap'>
              {example}
            </pre>
          </CodeBlockFrame>
        </CollapsibleContent>
      </Collapsible>
    </>
  )
}
