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
import { useQueryClient } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { MessageCircle, Package, QrCode } from 'lucide-react'
import { QRCodeSVG } from 'qrcode.react'
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { pricingQueryOptions } from '@/features/pricing/api'
import { useStatus } from '@/hooks/use-status'
import { useSystemConfig } from '@/hooks/use-system-config'
import { formatNumber } from '@/lib/format'
import { markServerErrorHandled } from '@/lib/handle-server-error'
import { getModuleAccessFromStatus } from '@/lib/nav-modules'
import {
  getServerErrorMessage,
  requireServerSuccess,
} from '@/lib/server-error-message'

import { fetchMobileConfig } from '../../api'
import {
  appDownloads,
  mobileConfig,
  mobileModels,
  type MobileClient,
} from '../../lib/mobile-import'
import { MobileApps } from '../mobile-apps'

type MobileImportProps = {
  baseUrl: string
  tokenId: number
  setup?: boolean
  preferred?: string
  onChangeKey?: () => void
}

export function MobileImport(props: MobileImportProps) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const { status } = useStatus()
  const { systemName } = useSystemConfig()
  const [client, setClient] = useState<MobileClient>()
  const [ready, setReady] = useState<{
    config: ReturnType<typeof mobileConfig>
    models: string[]
    total: number
  } | null>()
  const [failure, setFailure] = useState<string>()
  const [blocked, setBlocked] = useState(false)
  const [showCode, setShowCode] = useState(false)
  const pending = useRef<AbortController | null>(null)

  function close() {
    pending.current?.abort()
    setClient(undefined)
    setReady(undefined)
    setBlocked(false)
    setFailure(undefined)
    setShowCode(false)
  }

  useEffect(() => {
    if (!client) return
    const timeout = window.setTimeout(close, 120000)
    window.addEventListener('pagehide', close)
    return () => {
      pending.current?.abort()
      window.clearTimeout(timeout)
      window.removeEventListener('pagehide', close)
    }
  }, [client])

  function openChatbox(url: string) {
    try {
      window.location.assign(url)
    } catch {
      // Keep the clipboard fallback available. A navigation exception can include the key.
    }
  }

  async function prepare(app: MobileClient) {
    pending.current?.abort()
    const request = new AbortController()
    pending.current = request
    setClient(app)
    setShowCode(!!props.setup && app === 'rikkahub')
    setReady(undefined)
    setBlocked(false)
    setFailure(undefined)
    try {
      // The public catalog can be unavailable. Keep the key response out of the cache.
      const [result, catalog] = await Promise.all([
        fetchMobileConfig(props.tokenId),
        app === 'chatbox' &&
        getModuleAccessFromStatus(status, 'pricing').enabled
          ? queryClient
              .fetchQuery({
                ...pricingQueryOptions,
                retry: false,
                meta: { errorToast: false, redirectOnServerError: false },
              })
              .catch(() => undefined)
          : undefined,
      ])
      if (request.signal.aborted) return
      if (!result.success && result.message === 'No available models') {
        setBlocked(true)
        return
      }
      const data = requireServerSuccess(result).data
      if (!data?.key || !data.models?.length) {
        setBlocked(true)
        return
      }
      const models = mobileModels(
        props.preferred || data.default_model,
        data.models
      )
      const title = `${systemName} · ${props.tokenId}`
      let included = models
      let config = mobileConfig(
        app,
        props.baseUrl,
        title,
        `sk-${data.key}`,
        models,
        String(props.tokenId),
        new Set(
          catalog?.data
            ?.filter((m) => m.tool_calling === true)
            .map((m) => m.model_name)
        )
      )
      if (!config && app === 'rikkahub') {
        included = [...new Set(data.samples)].filter((id) =>
          models.includes(id)
        )
        config = mobileConfig(
          app,
          props.baseUrl,
          title,
          `sk-${data.key}`,
          included
        )
      }
      setReady({ config, models: included, total: models.length })
      // Some browsers require a fresh user gesture after network requests.
      if (
        props.setup &&
        app === 'chatbox' &&
        config?.value &&
        navigator.userActivation?.isActive &&
        document.visibilityState === 'visible'
      ) {
        openChatbox(config.value)
      }
    } catch (error) {
      if (request.signal.aborted) return
      setReady(null)
      markServerErrorHandled(error)
      setFailure(getServerErrorMessage(error, t('Could not load the API key.')))
    }
  }

  const chatbox = client === 'chatbox'
  const config = ready?.config
  const visibleCode = showCode && !!config
  if (!props.baseUrl.startsWith('https://')) {
    return (
      <p className='text-muted-foreground text-sm'>
        {t('Mobile import requires an HTTPS API address.')}
      </p>
    )
  }
  return (
    <>
      <div className='space-y-1 text-sm wrap-anywhere'>
        {props.setup && (
          <p className='hidden sm:block'>
            {t(
              'On a computer, choose Download / Scan. Open Chatbox once on your phone, then scan the second code with your phone’s camera.'
            )}
          </p>
        )}
        <p className={props.setup ? 'sm:hidden' : undefined}>
          {t(
            'Install and open Chatbox on your phone. Then open {{site}} in the same phone’s browser and tap Import to Chatbox.',
            { site: systemName }
          )}
        </p>
        <p className='text-muted-foreground hidden sm:block'>
          {t(
            'On your computer, install Chatbox and open it once before importing. Otherwise, clicking Import may do nothing.'
          )}
        </p>
      </div>
      {props.setup ? (
        <MobileApps onSelect={prepare} site={systemName} />
      ) : (
        <div className='grid grid-cols-2 gap-2'>
          <Button
            variant='outline'
            className='min-h-11'
            aria-haspopup='dialog'
            onClick={() => prepare('chatbox')}
          >
            <MessageCircle />
            Chatbox
          </Button>
          <Button
            variant='outline'
            className='min-h-11'
            aria-haspopup='dialog'
            onClick={() => prepare('rikkahub')}
          >
            <QrCode />
            RikkaHub
          </Button>
        </div>
      )}
      {client && (
        <Dialog
          open
          onOpenChange={(open) => {
            if (!open) close()
          }}
          title={chatbox ? 'Chatbox' : 'RikkaHub'}
          contentClassName='w-[calc(100%_-_2_*_max(1rem,env(safe-area-inset-left,0px),env(safe-area-inset-right,0px)))] sm:max-w-md gap-2 sm:p-4 sm:landscape:[@media(max-height:500px)]:max-w-2xl'
          bodyClassName={
            visibleCode
              ? 'grid gap-3 sm:landscape:[@media(max-height:500px)]:grid-cols-2 items-center'
              : 'space-y-3'
          }
        >
          {showCode && config && (
            <div className='mx-auto w-full max-w-88 sm:landscape:[@media(max-height:500px)]:max-w-[68dvh]'>
              <QRCodeSVG
                ref={(svg) => {
                  // Fractional module widths can make a screenshot unreadable in a QR scanner.
                  const modules = svg?.viewBox?.baseVal.width
                  if (svg && modules) {
                    svg.style.width = `round(down, 100%, ${modules}px)`
                  }
                }}
                value={config.value}
                level='M'
                marginSize={4}
                size={320}
                role='img'
                aria-label={t('RikkaHub import code')}
                className='mx-auto block h-auto w-full'
              />
            </div>
          )}
          <div className='space-y-3'>
            {!visibleCode && ready && (
              <p className='text-muted-foreground max-h-20 overflow-auto text-sm wrap-anywhere sm:landscape:[@media(max-height:500px)]:max-h-10'>
                {ready.models.join(' · ')}
              </p>
            )}
            {config && (
              <p className='text-sm'>
                {chatbox
                  ? t(
                      'Only open in the official Chatbox app. The configuration contains your API key. Do not share it.'
                    )
                  : t(
                      'Keep this code private. It hides after 2 minutes. The key stays valid.'
                    )}
              </p>
            )}
            {blocked && (
              <p role='alert'>
                {t(
                  'This key has no available chat models. Check its status and permissions.'
                )}
              </p>
            )}
            {blocked &&
              (props.onChangeKey ? (
                <Button
                  onClick={() => {
                    close()
                    props.onChangeKey?.()
                  }}
                >
                  {t('Change')}
                </Button>
              ) : (
                <Button render={<Link to='/keys' />}>{t('API Keys')}</Button>
              ))}
            {!blocked && ready === undefined && (
              <LoadingState inline message={t('Loading...')} />
            )}
            {ready === null && (
              <ErrorState
                className='min-h-0 p-2'
                title={failure || t('Could not load the API key.')}
                onRetry={() => prepare(client)}
              />
            )}
            {ready && !config && (
              <p role='alert'>
                {t(
                  'The QR configuration is too large. Open the guide for manual setup.'
                )}
              </p>
            )}
            {config && chatbox && (
              <>
                {config.value && (
                  <>
                    <p className='hidden text-sm sm:block'>
                      {t(
                        'If nothing happens, open Chatbox on your computer, wait for the main window, then try again.'
                      )}
                    </p>
                    <Button
                      className='min-h-11 w-full'
                      onClick={() => openChatbox(config.value)}
                    >
                      {t('Open Chatbox')}
                    </Button>
                  </>
                )}
                <p className='text-muted-foreground text-sm'>
                  {t(
                    'Confirm the import, then choose a model in a new chat. If the app does not open, copy the configuration and import from the clipboard.'
                  )}
                </p>
                <CopyButton
                  value={config.json}
                  aria-label={t('Copy configuration (includes key)')}
                  variant='outline'
                  size='default'
                  className='h-auto min-h-10 max-w-full whitespace-normal'
                >
                  {t('Copy configuration (includes key)')}
                </CopyButton>
              </>
            )}
            {config && !chatbox && !showCode && (
              <Button
                className='min-h-11 w-full'
                onClick={() => setShowCode(true)}
              >
                {t('Show QR code')}
              </Button>
            )}
            {config && !chatbox && (
              <p className='text-muted-foreground text-sm'>
                {t(
                  'In RikkaHub, open Settings → Providers → Import. Scan the code or select a screenshot from your gallery, then delete the screenshot.'
                )}
              </p>
            )}
            {visibleCode && ready && ready.total > ready.models.length && (
              <p className='text-primary text-sm font-medium'>
                <Package className='mr-1 inline size-4' aria-hidden />
                {t(
                  'Preloaded {{n}} of {{total}}. In Models, tap the package icon, clear search and select all.',
                  {
                    n: formatNumber(ready.models.length),
                    total: formatNumber(ready.total),
                  }
                )}
              </p>
            )}
            <div className='flex flex-wrap items-center justify-between gap-x-2'>
              <a
                target='_blank'
                rel='noopener noreferrer'
                href={appDownloads[client]}
                className='text-primary inline-flex min-h-10 items-center text-sm underline'
              >
                {t('Download')} {chatbox ? 'Chatbox' : 'RikkaHub'}
              </a>
              <Link
                to='/docs'
                target='_blank'
                rel='noopener noreferrer'
                search={{ guide: client }}
                className='text-primary flex min-h-10 items-center underline'
              >
                {t('View quick start')}
              </Link>
            </div>
          </div>
        </Dialog>
      )}
    </>
  )
}
