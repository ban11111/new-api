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
import { describe, expect, it } from 'vitest'

import {
  getImportApiOrigin,
  getOpenAIBaseUrl,
  getPublicApiBaseUrl,
  getPublicApiInfo,
} from '../api-endpoint'

describe('credential import origins', () => {
  it.each(['https://starlace-ai.com', 'https://www.starlace-ai.com'])(
    'keeps the exact production origin %s',
    (origin) => {
      expect(getImportApiOrigin(origin)).toBe(origin)
    }
  )

  it.each([
    'https://www.starlace-ai.com.example.org',
    'https://www.starlace-ai.com:8443',
    'http://www.starlace-ai.com',
    'https://edge.starlace-ai.com',
    'https://lab.chill-la.party',
    'null',
  ])('uses the canonical HTTPS endpoint for %s', (origin) => {
    expect(getImportApiOrigin(origin)).toBe('https://starlace-ai.com')
  })
})

describe('client API addresses', () => {
  it('preserves a local developer API port on a local frontend', () => {
    expect(getPublicApiBaseUrl('http://[::1]:3000/edge/v1/')).toBe(
      'http://[::1]:3000/edge'
    )
  })

  it.each([
    'https://api.example.com/gateway/',
    'https://api.example.com/gateway/v1/',
    'https://api.example.com/gateway/v1/chat/completions/',
    'https://api.example.com/gateway/v1/v1',
  ])('builds one OpenAI v1 path from %s', (address) => {
    expect(getOpenAIBaseUrl(address)).toBe('https://api.example.com/gateway/v1')
  })

  it('resolves site-relative gateway paths against the current origin', () => {
    expect(getPublicApiBaseUrl('/proxy/v1')).toBe(
      `${window.location.origin}/proxy`
    )
  })

  it('respects a disabled node list on a cached status response with nested data', () => {
    const status = {
      api_info_enabled: false,
      data: {
        api_info: [{ url: 'https://disabled.example.com' }],
        serverAddress: 'https://published.example.com',
      },
    }
    expect(getPublicApiInfo(status).defaultBaseUrl).toBe(
      'https://published.example.com'
    )
  })

  it.each([
    '//other.example.com',
    'not a URL',
    'https://user:pass@gateway.example',
    'file:///tmp/gateway',
    'https://gateway.example/proxy?key=private',
  ])(
    'falls back to the current site when an address is unsuitable as a base URL',
    (address) => {
      expect(getPublicApiBaseUrl(address)).toBe(window.location.origin)
    }
  )

  it('uses the first valid enabled node, otherwise the configured server', () => {
    const status = {
      server_address: 'https://console.example.com/',
      api_info: [
        { url: 'file:///bad' },
        { url: 'https://api.example.com/edge/v1/' },
      ],
    }
    expect(getPublicApiInfo(status).defaultBaseUrl).toBe(
      'https://api.example.com/edge'
    )
    expect(
      getPublicApiInfo({ ...status, api_info_enabled: false }).defaultBaseUrl
    ).toBe('https://console.example.com')
  })
})
