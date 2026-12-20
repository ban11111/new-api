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
import { ArrowRightLeft, Bot, Loader2 } from 'lucide-react'
import { useState, useCallback } from 'react'
import { useTranslation } from 'react-i18next'

import { CopyActionButton } from '@/components/copy-button'
import { BadgeCell } from '@/components/data-table'
import { MaskedValueTrigger } from '@/components/masked-value-display'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import {
  Popover,
  PopoverContent,
  PopoverTitle,
  PopoverTrigger,
} from '@/components/ui/popover'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { copyToClipboard } from '@/lib/copy-to-clipboard'
import { compareModelVersions } from '@/lib/model-version'

import type { ApiKey } from '../types'
import { useApiKeys } from './api-keys-provider'

export function ApiKeyClientButtons({ apiKey }: { apiKey: ApiKey }) {
  const { t } = useTranslation()
  const { openConnection } = useApiKeys()
  return (
    <div className='flex max-w-full flex-wrap items-center gap-1'>
      <Button
        size='sm'
        aria-haspopup='dialog'
        aria-label={t('Import to CC Switch')}
        title={t('Import to CC Switch')}
        className='h-9 max-w-full gap-1 border-blue-700 bg-blue-700 px-2 font-semibold text-white hover:bg-blue-800 sm:h-8 dark:border-blue-300 dark:bg-blue-300 dark:text-blue-950 dark:hover:bg-blue-200'
        onClick={() => openConnection([apiKey], 'cc-switch')}
      >
        <ArrowRightLeft aria-hidden='true' className='lg:hidden' />
        <span className='@min-[18rem]/key-cell:hidden'>{t('CC Switch')}</span>
        <span className='hidden @min-[18rem]/key-cell:inline'>
          {t('Import to CC Switch')}
        </span>
      </Button>
      <Button
        size='sm'
        variant='outline'
        aria-haspopup='dialog'
        aria-label={t('Copy GitHub Copilot config')}
        title={t('Copy GitHub Copilot config')}
        className='h-9 max-w-full gap-1 px-2 sm:h-8'
        onClick={() => openConnection([apiKey], 'copilot')}
      >
        <Bot aria-hidden='true' className='lg:hidden' />
        GitHub Copilot
      </Button>
    </div>
  )
}

export function ApiKeyCell({ apiKey }: { apiKey: ApiKey }) {
  const { t } = useTranslation()
  const {
    resolveRealKey,
    resolvedKeys,
    loadingKeys,
    copiedKeyId,
    markKeyCopied,
  } = useApiKeys()
  const [popoverOpen, setPopoverOpen] = useState(false)
  const [copyState, setCopyState] = useState<'idle' | 'copying' | 'failed'>(
    'idle'
  )

  const isLoading = !!loadingKeys[apiKey.id]
  const resolvedFullKey = resolvedKeys[apiKey.id]
  const isCopied = copiedKeyId === apiKey.id
  const maskedKey = `sk-${apiKey.key}`

  const handlePopoverOpen = useCallback(
    (open: boolean) => {
      setPopoverOpen(open)
      if (open && !resolvedFullKey) {
        resolveRealKey(apiKey.id)
      }
    },
    [resolvedFullKey, resolveRealKey, apiKey.id]
  )

  const handleCopy = useCallback(async () => {
    setCopyState('copying')
    const realKey = resolvedFullKey || (await resolveRealKey(apiKey.id))
    if (realKey && (await copyToClipboard(realKey))) {
      markKeyCopied(apiKey.id)
      setCopyState('idle')
    } else {
      setCopyState('failed')
    }
  }, [resolvedFullKey, resolveRealKey, apiKey.id, markKeyCopied])

  const copying = isLoading || copyState === 'copying'
  const copied = !copying && copyState === 'idle' && isCopied
  let label = t('Copy')
  let accessibleLabel = t('Copy API key')
  if (copying) {
    accessibleLabel = t('Loading...')
  } else if (copied) {
    label = t('Copied')
  } else if (copyState === 'failed') {
    label = t('Retry')
    accessibleLabel = label
  }

  return (
    <div className='flex max-w-full min-w-0 flex-wrap items-center gap-x-1.5 gap-y-1'>
      <Popover open={popoverOpen} onOpenChange={handlePopoverOpen}>
        <PopoverTrigger render={<MaskedValueTrigger aria-label={maskedKey} />}>
          <span className='truncate'>
            {maskedKey.replace(/[*•]{4,}/u, '•••')}
          </span>
        </PopoverTrigger>
        <PopoverContent
          className='w-auto max-w-[min(90vw,28rem)]'
          align='start'
        >
          <div className='space-y-2'>
            <p className='text-muted-foreground text-xs'>{t('Full API Key')}</p>
            {isLoading ? (
              <div className='flex items-center gap-2 py-2'>
                <Loader2 className='size-3.5 animate-spin' />
                <span className='text-muted-foreground text-xs'>
                  {t('Loading...')}
                </span>
              </div>
            ) : (
              <input
                readOnly
                value={resolvedFullKey || maskedKey}
                autoFocus
                onFocus={(e) => e.target.select()}
                className='bg-muted/50 w-full min-w-[280px] rounded-md border px-3 py-2 font-mono text-xs outline-none'
              />
            )}
          </div>
        </PopoverContent>
      </Popover>
      <CopyActionButton
        variant='outline'
        size='sm'
        className='h-9 gap-1.5 border-blue-600/65 bg-blue-50 px-2.5 font-semibold text-blue-800 shadow-none hover:border-blue-700 hover:bg-blue-100 hover:text-blue-900 sm:h-8 dark:border-blue-400/65 dark:bg-blue-950/75 dark:text-blue-200 dark:hover:bg-blue-900'
        iconClassName='size-3.5'
        aria-label={accessibleLabel}
        tooltip={
          copyState === 'failed'
            ? t('Failed to copy to clipboard')
            : accessibleLabel
        }
        isLoading={copying}
        isCopied={copied}
        onClick={handleCopy}
      >
        <span className='inline-grid place-items-center'>
          {[t('Copy'), t('Copied'), t('Retry')].map((stateLabel) => (
            <span
              key={stateLabel}
              aria-hidden='true'
              data-label={stateLabel}
              className='invisible col-start-1 row-start-1 before:content-[attr(data-label)]'
            />
          ))}
          <span aria-live='polite' className='col-start-1 row-start-1'>
            {label}
          </span>
        </span>
      </CopyActionButton>
    </div>
  )
}

type ApiKeyRestrictionProps = {
  apiKey: ApiKey
  detailsTrigger?: 'hover' | 'click'
}

export function ModelLimitsCell(props: ApiKeyRestrictionProps) {
  const { t } = useTranslation()
  const models = props.apiKey.model_limits_enabled
    ? (props.apiKey.model_limits || '').split(',').filter(Boolean)
    : []

  return (
    <ApiKeyRestrictionCell
      items={models.sort(compareModelVersions)}
      label={t('{{count}} models', { count: models.length })}
      title={t('Models')}
      emptyLabel={t('Unlimited')}
      detailsTrigger={props.detailsTrigger}
    />
  )
}

export function IpRestrictionsCell(props: ApiKeyRestrictionProps) {
  const { t } = useTranslation()
  const ips = (props.apiKey.allow_ips || '')
    .split('\n')
    .map((ip) => ip.trim())
    .filter(Boolean)

  return (
    <ApiKeyRestrictionCell
      items={ips}
      label={t('{{count}} IP(s)', { count: ips.length })}
      title={t('IP Restriction')}
      emptyLabel={t('No restriction')}
      detailsTrigger={props.detailsTrigger}
    />
  )
}

function ApiKeyRestrictionCell(props: {
  items: string[]
  label: string
  title: string
  emptyLabel: string
  detailsTrigger?: 'hover' | 'click'
}) {
  if (!props.items.length) {
    if (props.detailsTrigger === 'click') {
      return (
        <span className='inline-flex items-center gap-1.5 text-xs'>
          <span className='text-muted-foreground'>{props.title}</span>
          <span>{props.emptyLabel}</span>
        </span>
      )
    }
    return (
      <StatusBadge
        label={props.emptyLabel}
        variant='neutral'
        copyable={false}
        className='-ml-1.5'
      />
    )
  }

  const details = (
    <div className='max-h-[200px] space-y-1 overflow-y-auto text-xs'>
      {props.items.map((item) => (
        <div key={item} className='font-mono break-all'>
          {item}
        </div>
      ))}
    </div>
  )

  if (props.detailsTrigger === 'click') {
    return (
      <Popover>
        <PopoverTrigger
          render={
            <Button
              variant='ghost'
              size='sm'
              aria-label={`${props.title}: ${props.label}`}
              className='h-7 max-w-full justify-start px-0 text-xs font-normal underline decoration-dotted underline-offset-4'
            />
          }
        >
          {props.label}
        </PopoverTrigger>
        <PopoverContent align='start' className='max-w-[calc(100vw-2rem)]'>
          <PopoverTitle>{props.title}</PopoverTitle>
          {details}
        </PopoverContent>
      </Popover>
    )
  }

  return (
    <Tooltip>
      <TooltipTrigger render={<BadgeCell />}>
        <StatusBadge label={props.label} variant='neutral' copyable={false} />
      </TooltipTrigger>
      <TooltipContent side='top' className='max-w-xs'>
        {details}
      </TooltipContent>
    </Tooltip>
  )
}
