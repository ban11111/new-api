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
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { LoadingState } from '@/components/loading-state'
import { useApiInfo } from '@/features/dashboard/hooks/use-status-data'
import { getOpenAIBaseUrl } from '@/lib/api-endpoint'

export function ApiKeyAddresses() {
  const { t } = useTranslation()
  const { items, loading, serverAddress, defaultBaseUrl } = useApiInfo()
  if (loading) {
    return <LoadingState inline size='sm' message={t('Loading...')} />
  }

  const base = getOpenAIBaseUrl(defaultBaseUrl)
  const chat = `${base}/chat/completions`
  const urls = new Map<string, string>()
  for (const url of [
    ...items.map((item) => item.url),
    ...(!items.length && serverAddress ? [serverAddress] : []),
    defaultBaseUrl,
    base,
    chat,
  ]) {
    const normalized = url.replace(/\/+$/, '')
    if (normalized && !urls.has(normalized)) urls.set(normalized, url)
  }

  return (
    <ul
      aria-label={t('API Addresses')}
      className='bg-muted/40 grid min-w-0 gap-1 rounded-lg border p-2 lg:grid-cols-[repeat(auto-fit,minmax(min(100%,17rem),1fr))]'
    >
      {Array.from(urls, ([normalized, url]) => {
        const address = items.find((item) => item.url === url)
        let label = address?.route || t('API address')
        if (normalized === defaultBaseUrl) {
          label = t('Service root for tools that append the API path')
        }
        if (normalized === base) label = t('OpenAI-compatible Base URL')
        if (normalized === chat) label = t('Chat Completions request URL')
        return (
          <li
            key={url}
            className='flex max-w-full min-w-0 items-center justify-between gap-1 max-sm:w-full'
          >
            <div className='min-w-0 text-[13px] lg:text-sm'>
              <div className='font-medium wrap-anywhere'>{label}</div>
              {address?.route && address.route !== label && (
                <span className='text-muted-foreground mr-2 wrap-anywhere'>
                  {address.route}
                </span>
              )}
              <code className='[font-family:inherit] wrap-anywhere select-text'>
                {url}
              </code>
              {address?.description && (
                <p className='text-muted-foreground text-xs wrap-anywhere'>
                  {address.description}
                </p>
              )}
            </div>
            <CopyButton
              value={url}
              size='icon'
              className='size-10 lg:size-8'
              tooltip={t('Copy API URL')}
              aria-label={`${t('Copy API URL')}: ${url}`}
            />
          </li>
        )
      })}
    </ul>
  )
}
