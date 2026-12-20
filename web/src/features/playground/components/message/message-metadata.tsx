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
import type { TFunction } from 'i18next'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { USAGE_LOGS_DEFAULT_SECTION } from '@/features/usage-logs/section-registry'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { cn } from '@/lib/utils'

import type { MessageAlignment } from '../../lib'
import type { Message } from '../../types'

type MessageMetadataProps = {
  alignment: MessageAlignment
  message: Message
}

function formatMessageTime(timestamp?: number): string | undefined {
  if (typeof timestamp !== 'number' || !Number.isFinite(timestamp)) {
    return undefined
  }

  return new Intl.DateTimeFormat(undefined, {
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
  }).format(new Date(timestamp))
}

function formatDuration(
  durationMs: number | undefined,
  t: TFunction
): string | undefined {
  if (typeof durationMs !== 'number' || !Number.isFinite(durationMs)) {
    return undefined
  }

  if (durationMs < 1000) {
    return t('{{value}}ms', { value: Math.max(1, Math.round(durationMs)) })
  }

  return t('{{value}}s', { value: (durationMs / 1000).toFixed(2) })
}

export function MessageMetadata(props: MessageMetadataProps) {
  const { t, i18n } = useTranslation()
  const info = props.message.testInfo
  const first = formatDuration(info?.firstMs, t)
  const messageTime = formatMessageTime(props.message.createdAt)
  const duration = formatDuration(props.message.durationMs, t)

  if (!messageTime && !duration && !info) {
    return null
  }

  return (
    <div
      className={cn(
        'text-muted-foreground mt-1 flex min-h-4 flex-wrap items-center gap-x-1.5 text-xs leading-5 wrap-anywhere',
        props.alignment === 'right' && 'justify-end'
      )}
    >
      {info && (
        <span>
          {info.model} · {info.line}
        </span>
      )}
      {!info && messageTime && <time>{messageTime}</time>}
      {duration && (
        <>
          {messageTime && <span aria-hidden='true'>·</span>}
          <span>{t('Response time: {{duration}}', { duration })}</span>
        </>
      )}
      {info && (
        <Collapsible className='contents'>
          <CollapsibleTrigger
            render={
              <Button variant='link' size='sm' className='min-h-10 px-1' />
            }
          >
            {t('Details')}
          </CollapsibleTrigger>
          <CollapsibleContent className='bg-muted/40 grid basis-full gap-1 rounded-md px-3 py-2 sm:grid-cols-2'>
            {messageTime && <time>{messageTime}</time>}
            {first && (
              <span>
                {t('First token')}: {first}
              </span>
            )}
            {typeof info.tokens === 'number' &&
              Number.isSafeInteger(info.tokens) && (
                <span>
                  {t('Total Tokens')}:{' '}
                  {formatNumber(
                    info.tokens,
                    toIntlLocale(i18n.resolvedLanguage || i18n.language)
                  )}
                </span>
              )}
            {info.requestId && (
              <span>
                {t('Request ID')}: {info.requestId}
              </span>
            )}
            <Link
              className='text-primary inline-flex min-h-10 items-center'
              to='/usage-logs/$section'
              params={{ section: USAGE_LOGS_DEFAULT_SECTION }}
              search={{ requestId: info.requestId }}
            >
              {t('Usage Logs')}
            </Link>
          </CollapsibleContent>
        </Collapsible>
      )}
    </div>
  )
}
