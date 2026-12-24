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

import { Link } from '@tanstack/react-router'
import { MessageCircle, QrCode, ArrowUpRight } from 'lucide-react'
import { QRCodeSVG } from 'qrcode.react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { cn } from '@/lib/utils'

import { type MobileClient, appDownloads } from '../lib/mobile-import'

const apps = [
  {
    id: 'chatbox',
    name: 'Chatbox',
    platform: 'iOS · Android',
    icon: MessageCircle,
  },
  {
    id: 'rikkahub',
    name: 'RikkaHub',
    platform: 'Android',
    icon: QrCode,
  },
] as const

export function MobileApps(props: {
  site: string
  onSelect: (app: MobileClient) => void
}) {
  const { t } = useTranslation()
  const [download, setDownload] = useState<MobileClient>()
  const chatbox = download === 'chatbox'
  return (
    <>
      <div className='grid gap-3 sm:grid-cols-2'>
        {apps.map(({ id, name, platform, icon: Icon }) => (
          <Card
            key={id}
            className='gap-2 p-3 sm:p-4 [@media(max-height:500px)]:p-2'
          >
            <div className='flex items-center gap-3'>
              <span className='grid size-10 shrink-0 place-items-center rounded-xl bg-blue-500/10 text-blue-600 dark:text-blue-300'>
                <Icon className='size-5' />
              </span>
              <div className='flex-1'>
                <h2 className='text-base font-semibold'>{name}</h2>
                <p className='text-muted-foreground text-xs'>{platform}</p>
              </div>
              <Button
                variant='ghost'
                className='min-h-10 px-2 sm:hidden'
                render={
                  <a
                    href={appDownloads[id]}
                    target='_blank'
                    rel='noopener noreferrer'
                  />
                }
              >
                {t('Download')}
                <ArrowUpRight />
              </Button>
              <Button
                className='hidden min-h-10 px-2 sm:inline-flex'
                variant='ghost'
                onClick={() => setDownload(id)}
              >
                {id === 'chatbox' ? t('Download / Scan') : t('Download')}
                <QrCode />
              </Button>
            </div>
            <div className='flex items-center gap-2'>
              <Button
                aria-haspopup='dialog'
                className={cn(
                  'h-auto min-h-11 flex-1 whitespace-normal',
                  id === 'chatbox' && 'bg-blue-700 hover:bg-blue-800 text-white'
                )}
                variant={id === 'chatbox' ? 'default' : 'outline'}
                onClick={() => props.onSelect(id)}
              >
                {id === 'chatbox' ? t('Import to Chatbox') : t('Show QR code')}
              </Button>
              <Button
                variant='link'
                className='min-h-11 px-2'
                render={
                  <Link
                    to='/docs'
                    target='_blank'
                    rel='noopener noreferrer'
                    search={{ guide: id }}
                  />
                }
              >
                {t('Guide')}
              </Button>
            </div>
          </Card>
        ))}
      </div>
      {download && (
        <Dialog
          open
          title={
            chatbox
              ? t('Set up Chatbox on your phone')
              : `${t('Download')} RikkaHub`
          }
          onOpenChange={(open) => {
            if (!open) setDownload(undefined)
          }}
          contentClassName={
            chatbox
              ? 'sm:max-w-xl [@media(max-height:500px)]:gap-1 [@media(max-height:500px)]:p-3'
              : 'sm:max-w-sm sm:landscape:[@media(max-height:500px)]:max-w-xl'
          }
          bodyClassName={
            chatbox
              ? 'grid gap-3 [@media(max-height:500px)]:gap-1'
              : 'grid justify-items-center gap-3 sm:landscape:[@media(max-height:500px)]:grid-cols-2 sm:landscape:[@media(max-height:500px)]:items-center'
          }
        >
          {chatbox ? (
            <>
              <div className='grid gap-4 sm:grid-cols-2'>
                <div className='grid content-start justify-items-center gap-1 text-center'>
                  <h3 className='font-semibold'>{t('1. Install Chatbox')}</h3>
                  <QRCodeSVG
                    value={appDownloads.chatbox}
                    size={192}
                    marginSize={4}
                    className='size-[min(192px,38dvh)] bg-white'
                    role='img'
                    aria-label={t('Download')}
                  />
                  <p className='text-muted-foreground text-sm'>
                    {t(
                      'Scan to install, then open Chatbox once. Already installed? Skip to step 2.'
                    )}
                  </p>
                </div>
                <div className='grid content-start justify-items-center gap-1 text-center wrap-anywhere'>
                  <h3 className='font-semibold'>
                    {t('2. Open {{site}}', { site: props.site })}
                  </h3>
                  <QRCodeSVG
                    value={
                      new URL('/keys?mobile=true', window.location.origin).href
                    }
                    size={192}
                    marginSize={4}
                    className='size-[min(192px,38dvh)] bg-white'
                    role='img'
                    aria-label={t('Scan to open the import page')}
                  />
                  <p className='text-sm'>
                    {t(
                      'Scan to open the import page. Sign in, choose a key and tap Import to Chatbox.'
                    )}
                  </p>
                </div>
              </div>
              <p className='text-muted-foreground text-center text-xs'>
                {t('Neither QR code contains an API key.')}
              </p>
            </>
          ) : (
            <>
              <QRCodeSVG
                value={appDownloads[download]}
                size={216}
                marginSize={4}
                className='row-span-2 bg-white'
                role='img'
                aria-label={t('Download')}
              />
              <p className='text-muted-foreground text-sm'>
                {t('Scan with your camera to install. No API key is included.')}
              </p>
            </>
          )}
          <div className='flex flex-wrap justify-center gap-2'>
            <Button
              render={
                <a
                  href={appDownloads[download]}
                  target='_blank'
                  rel='noopener noreferrer'
                />
              }
            >
              {t('Download')}
              <ArrowUpRight />
            </Button>
            <CopyButton
              value={appDownloads[download]}
              variant='outline'
              size='default'
            >
              {t('Copy Link')}
            </CopyButton>
          </div>
        </Dialog>
      )}
    </>
  )
}
