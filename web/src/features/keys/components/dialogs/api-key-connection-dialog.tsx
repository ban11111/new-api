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
import { ArrowRightLeft, Bot, Copy } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { CodeBlockFrame } from '@/components/ai-elements/code-block'
import { CopyButton } from '@/components/copy-button'
import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button, buttonVariants } from '@/components/ui/button'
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
import {
  isSidebarModuleEnabled,
  getModuleAccessFromStatus,
} from '@/lib/nav-modules'
import { curlWithKey } from '@/lib/terminal-examples'

import { apiKeyModelsQuery } from '../../api'
import type { ConnectionKey } from '../../types'
import { useApiKeys } from '../api-keys-provider'
import { MobileImport } from './mobile-import'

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

  const importButton = (
    <Button
      variant={selected.created ? 'default' : 'outline'}
      className='h-auto min-h-11 whitespace-normal'
      aria-haspopup='dialog'
      disabled={loading}
      onClick={() => {
        pendingCopy.current?.abort()
        openConnection([selected], 'cc-switch')
      }}
    >
      <ArrowRightLeft />
      {t('Import to CC Switch')}
    </Button>
  )
  return (
    <Dialog
      open
      onOpenChange={(nextOpen) => {
        if (!nextOpen) {
          pendingCopy.current?.abort()
          setOpen(null)
        }
      }}
      title={
        selected.created
          ? t('API Key created successfully')
          : t('Setup details')
      }
      contentClassName='w-[calc(100%_-_2_*_max(1rem,env(safe-area-inset-left,0px),env(safe-area-inset-right,0px)))] sm:max-w-lg sm:[@media(max-height:500px)]:max-w-4xl sm:[@media(max-height:500px)]:p-3 sm:[@media(max-height:500px)]:gap-1'
      titleClassName='pr-7'
      bodyClassName='space-y-2 sm:space-y-3 [@media(max-height:500px)]:space-y-1 sm:[@media(max-height:500px)]:grid sm:[@media(max-height:500px)]:grid-cols-2 sm:[@media(max-height:500px)]:gap-x-4 sm:[@media(max-height:500px)]:items-center'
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
            <p className='font-medium wrap-anywhere'>{selected.name}</p>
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
      {selected.created && <div className='grid'>{importButton}</div>}
      {!selected.created && !loading && (
        <div className='bg-muted/30 flex items-center gap-2 rounded-lg border p-2'>
          <div className='min-w-0 flex-1'>
            <div className='text-muted-foreground text-xs'>
              {t('OpenAI-compatible Base URL')}
            </div>
            <code className='text-sm break-all'>{baseUrl}</code>
          </div>
          <CopyButton
            value={baseUrl}
            size='default'
            className='size-10'
            tooltip={t('Copy base URL')}
          />
        </div>
      )}
      {loading ? (
        <LoadingState inline message={t('Loading...')} />
      ) : (
        <ModelTest
          key={selected.id}
          tokenId={selected.id}
          created={selected.created}
          line={selected.group ?? undefined}
          baseUrl={baseUrl}
          preferredModel={preferredModel}
        />
      )}
      {selected.created ? (
        <Link
          className='text-primary inline-flex min-h-10 items-center text-sm underline'
          to='/docs'
          search={{ guide: 'cc-switch' }}
        >
          {t('View quick start')}
        </Link>
      ) : (
        <Collapsible>
          <CollapsibleTrigger
            render={<Button variant='ghost' className='min-h-10' />}
          >
            {t('More clients')}
          </CollapsibleTrigger>
          <CollapsibleContent className='flex flex-wrap gap-2'>
            {importButton}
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
          </CollapsibleContent>
        </Collapsible>
      )}
    </Dialog>
  )
}

function ModelTest(props: {
  created?: boolean
  tokenId: number
  baseUrl: string
  preferredModel?: string
  line?: string
}) {
  const { t } = useTranslation()
  const { status, isPlaceholderData, error } = useStatus()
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
  const options = available.filter((id) => chat.has(id))
  const initial = models.data.default_model
  const preferred =
    initial && (options.length ? options : available).includes(initial)
      ? initial
      : (options[0] ?? available[0])
  const selected = choice ?? props.preferredModel ?? preferred
  const id = selected && available.includes(selected) ? selected : ''
  const model = options.includes(id) ? id : ''
  const example = model
    ? curlWithKey(`${props.baseUrl}/chat/completions`, undefined, {
        model,
        messages: [{ role: 'user', content: 'Reply OK' }],
      })
    : curlWithKey(`${props.baseUrl}/models`)
  const showTest = model && isSidebarModuleEnabled('chat', 'playground')
  return (
    <>
      {available.length > 0 &&
        props.preferredModel &&
        !options.includes(props.preferredModel) &&
        !choice && (
          <p role='status' className='text-sm wrap-anywhere'>
            {t('Chat is unavailable for {{model}} with this key.', {
              model: props.preferredModel,
            })}
          </p>
        )}
      {available.length > 0 ? (
        <div className='flex min-w-0 items-center gap-2'>
          <NativeSelect
            aria-label={t('Model name')}
            className='min-w-0 flex-1 [&>select]:min-h-11'
            value={id}
            onChange={(event) => setChoice(event.target.value)}
          >
            {available.map((id) => (
              <NativeSelectOption key={id} value={id}>
                {id}
              </NativeSelectOption>
            ))}
            <NativeSelectOption value=''>GET /v1/models</NativeSelectOption>
          </NativeSelect>
          {id && (
            <CopyButton
              size='default'
              value={id}
              className='size-10'
              tooltip={t('Copy model ID')}
            />
          )}
        </div>
      ) : (
        <p role='status' className='text-sm'>
          {t(
            'No chat models found. List model IDs or check the key’s line and restrictions.'
          )}
        </p>
      )}
      {model && status && !isPlaceholderData && !error && (
        <MobileImport
          key={JSON.stringify([props.baseUrl, props.tokenId, model])}
          tokenId={props.tokenId}
          baseUrl={props.baseUrl}
          preferred={model}
        />
      )}
      <div className='flex flex-wrap items-center gap-2'>
        {showTest && (
          <Link
            to='/playground'
            search={{ model, line: props.line }}
            className={buttonVariants({
              variant: 'outline',
              className: 'min-h-10',
            })}
          >
            {t('Model test')}
          </Link>
        )}
        <CopyButton
          value={example}
          size='default'
          className='h-auto min-h-10 max-w-full whitespace-normal'
          variant={props.created ? 'outline' : 'default'}
          tooltip={t('Copy cURL command')}
        >
          {t('Copy cURL command')}
        </CopyButton>
        {!props.created && (
          <Link
            className='text-primary inline-flex min-h-10 items-center text-sm underline'
            to='/usage-logs'
          >
            {t('Usage Logs')}
          </Link>
        )}
      </div>
      <div className='space-y-1'>
        {showTest && (
          <p className='text-muted-foreground text-sm'>
            {t('Model test uses your account. Use cURL to check this key.')}
          </p>
        )}
        <p className='text-muted-foreground text-sm'>
          {model
            ? t(
                'Run in Bash or zsh. Paste your key when prompted. Look for OK in the reply.'
              )
            : t(
                'Run in Bash or zsh and paste your key when prompted. This only lists models.'
              )}
        </p>
        {model && (
          <p className='text-sm font-medium'>
            {t('Running this request may incur charges.')}
          </p>
        )}
      </div>
      {!props.created && (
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
      )}
    </>
  )
}
