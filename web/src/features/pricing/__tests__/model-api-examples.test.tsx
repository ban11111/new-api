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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it } from 'vitest'

import { STATUS_QUERY_KEY } from '@/lib/status-query'

import { ModelDetailsApi } from '../components/model-details-api'

afterEach(cleanup)

it.each(['cURL', 'Python', 'TypeScript', 'JavaScript'])(
  'copies a Gemini %s example directed at the published gateway',
  async (language) => {
    const user = userEvent.setup()
    const client = new QueryClient({
      defaultOptions: { queries: { enabled: false } },
    })
    client.setQueryData(STATUS_QUERY_KEY, {
      server_address: 'http://localhost:3000',
      api_info: [{ url: 'https://api.example.com/gateway/v1/' }],
    })
    render(
      <QueryClientProvider client={client}>
        <ModelDetailsApi
          model={{
            id: 1,
            model_name: 'gemini-demo',
            model_ratio: 1,
            completion_ratio: 1,
            quota_type: 0,
            enable_groups: [],
            supported_endpoint_types: ['gemini'],
          }}
          endpointMap={{
            gemini: { path: '/v1beta/models/{model}:generateContent' },
          }}
        />
      </QueryClientProvider>
    )
    await user.click(screen.getByRole('tab', { name: language }))
    await user.click(screen.getByRole('button', { name: 'Copy code' }))
    const code = await navigator.clipboard.readText()
    expect(code).toContain(
      'https://api.example.com/gateway/v1beta/models/gemini-demo:generateContent'
    )
    expect(code).toContain('x-goog-api-key')
    expect(code).toContain('NEW_API_KEY')
    client.clear()
  }
)
