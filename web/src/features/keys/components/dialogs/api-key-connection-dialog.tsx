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
import { ArrowRightLeft, Bot, Code2, Copy } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { CodeBlockFrame } from '@/components/ai-elements/code-block'
import { CopyButton } from '@/components/copy-button'
import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { useApiInfo } from '@/features/dashboard/hooks/use-status-data'
import { getOpenAIBaseUrl } from '@/lib/api-endpoint'
import { copyToClipboard } from '@/lib/copy-to-clipboard'
import { curlWithKey } from '@/lib/terminal-examples'

import type { ConnectionKey } from '../../types'
import { useApiKeys } from '../api-keys-provider'

export function ApiKeyConnectionDialog({ keys }: { keys: ConnectionKey[] }) {
  const { t } = useTranslation()
  const { openConnection, setOpen, resolveRealKey, loadingKeys } = useApiKeys()
  const { defaultBaseUrl, loading } = useApiInfo()
  const [keyIndex, setKeyIndex] = useState(0)
  const selected = keys[keyIndex]
  const pendingCopy = useRef<AbortController | null>(null)
  useEffect(() => () => pendingCopy.current?.abort(), [])
  const baseUrl = getOpenAIBaseUrl(defaultBaseUrl)
  const example = curlWithKey(`${baseUrl}/models`)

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
      bodyClassName='space-y-3'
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
      <Collapsible>
        <div className='flex flex-wrap gap-2 [&_button]:h-auto [&_button]:min-h-10 [&_button]:max-w-full [&_button]:whitespace-normal'>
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
          <CollapsibleTrigger
            render={<Button variant='outline' disabled={loading} />}
          >
            <Code2 />
            {t('Code samples')}
          </CollapsibleTrigger>
        </div>
        <CollapsibleContent className='mt-3 space-y-2'>
          <p className='text-muted-foreground text-sm'>
            {t(
              'Run the command in Bash or zsh. At the API Key prompt, click Copy API key above, paste it and press Enter. The key stays hidden and the command lists your models.'
            )}
          </p>
          <CodeBlockFrame
            showToolbar
            title='cURL'
            className='mb-0'
            endActions={
              <CopyButton value={example} size='sm' tooltip={t('Copy code')}>
                {t('Copy code')}
              </CopyButton>
            }
          >
            <pre className='p-3 font-mono text-xs leading-relaxed break-all whitespace-pre-wrap'>
              {example}
            </pre>
          </CodeBlockFrame>
        </CollapsibleContent>
      </Collapsible>
    </Dialog>
  )
}
