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
import type { SystemStatus } from '@/features/auth/types'
import type { ApiInfoItem } from '@/features/dashboard/types'

function isLocalHost(hostname: string): boolean {
  const host = hostname.toLowerCase().replace(/\.$/, '')
  return (
    host === 'localhost' ||
    host.endsWith('.localhost') ||
    /^127(?:\.\d{1,3}){3}$/.test(host) ||
    host === '[::1]' ||
    host === '[::]' ||
    host === '0.0.0.0' ||
    /^\[::ffff:7f[0-9a-f]{2}:/.test(host)
  )
}

// Keep published node URLs in their original protocol format for the address menu.
function configuredApiUrl(value: unknown): string | undefined {
  if (typeof value !== 'string') return undefined
  const source = value.trim()
  const location = typeof window !== 'undefined' ? window.location : undefined
  const origin = location?.origin
  if (!source || /[\s\\?#]/.test(source)) return undefined
  const rootRelative = source.startsWith('/') && !source.startsWith('//')
  if (!rootRelative && !/^https?:\/\/[^/]/i.test(source)) return undefined

  let url: URL
  try {
    url = rootRelative ? new URL(source, origin) : new URL(source)
  } catch {
    return undefined
  }
  if (
    !['https:', 'http:'].includes(url.protocol) ||
    url.username ||
    url.password
  ) {
    return undefined
  }

  // A reverse proxy can expose a server that advertises its listening address.
  // Use the browser-facing origin while keeping any configured gateway prefix.
  let publicOrigin = url.origin
  if (
    location &&
    /^https?:$/.test(location.protocol) &&
    isLocalHost(url.hostname) &&
    !isLocalHost(location.hostname)
  ) {
    publicOrigin = location.origin
  }
  const path = url.pathname === '/' && !source.endsWith('/') ? '' : url.pathname
  return publicOrigin + path
}

export const STARLACE_WWW_ORIGIN = 'https://www.starlace-ai.com'

// Imports carry credentials. Never use a configured node or an arbitrary host.
export function getImportApiOrigin(origin = globalThis.location?.origin) {
  return origin === STARLACE_WWW_ORIGIN
    ? STARLACE_WWW_ORIGIN
    : 'https://starlace-ai.com'
}

/** API root for protocol paths such as /v1/messages or /v1beta/models. */
export function getPublicApiBaseUrl(configured?: string): string {
  const address =
    configuredApiUrl(configured) ??
    configuredApiUrl(
      typeof window !== 'undefined' ? window.location.origin : undefined
    )
  if (!address) return ''
  const url = new URL(address)
  const prefix = url.pathname
    .replace(/\/+$/, '')
    .replace(/(?:\/v1)+(?:\/chat\/completions)?$/, '')
  return url.origin + prefix
}

export function getOpenAIBaseUrl(configured?: string): string {
  const root = getPublicApiBaseUrl(configured)
  return root ? `${root}/v1` : ''
}

export function getPublicApiInfo(status: SystemStatus | null) {
  const config = status?.data ? { ...status.data, ...status } : status
  const serverAddress =
    configuredApiUrl(config?.server_address) ??
    configuredApiUrl(config?.serverAddress)
  const items: ApiInfoItem[] = []
  if (config?.api_info_enabled !== false && Array.isArray(config?.api_info)) {
    for (const item of config.api_info) {
      const url = configuredApiUrl(item?.url)
      if (url) items.push({ ...item, url })
    }
  }
  // The two Starlace routes share status data. Match credential imports on
  // those exact origins, but keep published nodes intact for latency checks.
  const route = getImportApiOrigin()
  const routed = globalThis.location?.origin === route
  return {
    items,
    clientItems: routed ? [] : items,
    serverAddress: routed ? route : serverAddress,
    defaultBaseUrl: routed
      ? route
      : getPublicApiBaseUrl(items[0]?.url ?? serverAddress),
  }
}
