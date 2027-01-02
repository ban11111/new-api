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
import { render, screen, within, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, test, expect, vi } from 'vitest'

import { api } from '@/lib/api'

import { RuntimeConfig } from '../components/RuntimeConfig'

afterEach(() => vi.restoreAllMocks())
test('loading a previous revision requires confirmation and saves against the latest revision', async () => {
  const user = userEvent.setup()
  const data = [2, 1].map((Revision) => ({
    Revision,
    Actor: 10,
    CreatedAt: 1700000000,
    Body: JSON.stringify({
      Commerce: Revision === 2,
      Inventory: true,
      InventoryTopic: { chat_id: -1, message_thread_id: 1 },
      TextTopic: { chat_id: -1, message_thread_id: 2 },
      Sources: { 'https://example.org': { Channel: 1 } },
    }),
  }))
  vi.spyOn(api, 'get').mockResolvedValue({ data: { success: true, data } })
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  render(
    <QueryClientProvider client={new QueryClient()}>
      <RuntimeConfig />
    </QueryClientProvider>
  )
  await user.click(screen.getByRole('button', { name: 'System configuration' }))
  const save = await screen.findByRole('button', { name: 'Save changes' })
  expect(save).toBeDisabled()
  await user.click(screen.getByRole('tab', { name: 'History' }))
  await user.click(screen.getAllByRole('button', { name: 'Load revision' })[1])
  expect(screen.getByRole('switch', { name: 'Commerce' })).not.toBeChecked()
  await user.click(save)
  expect(put).not.toHaveBeenCalled()
  await user.click(
    within(await screen.findByRole('alertdialog')).getByRole('button', {
      name: 'Continue',
    })
  )
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith('/api/system-info/runtime', {
      Revision: 2,
      Config: JSON.parse(data[1].Body),
    })
  )
})

test('deployment secrets stay hidden until verification and clear on selection change', async () => {
  const { DeploymentConfig } = await import('../components/DeploymentConfig')
  const user = userEvent.setup()
  vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
  const cache = new QueryClient()
  const get = vi.spyOn(api, 'get').mockImplementation(async (path) => {
    if (path === '/api/verify/methods') {
      return {
        data: {
          success: true,
          data: {
            scope: 'deployment.change',
            oauth_providers: [],
            methods: [{ method: '2fa', available: true }],
          },
        },
      }
    }
    return {
      data: {
        success: true,
        data: {
          pin: 'a'.repeat(64),
          fields: { 'routes.json': '{"fixture":{}}' },
          protected: ['SQL_DSN', 'SESSION_SECRET'],
          events: [],
        },
      },
    }
  })
  const post = vi.spyOn(api, 'post').mockImplementation(async (path) => ({
    data: {
      success: true,
      data:
        path === '/api/verify'
          ? {
              scope: 'deployment.change',
              method: '2fa',
              expires_at: Math.floor(Date.now() / 1000) + 120,
              proof_token: 'test',
            }
          : { value: 'private-fixture' },
    },
  }))
  render(
    <QueryClientProvider client={cache}>
      <DeploymentConfig />
    </QueryClientProvider>
  )
  await user.click(
    screen.getByRole('button', { name: 'Deployment configuration' })
  )
  await user.click(await screen.findByRole('tab', { name: 'Secrets' }))
  expect(post).not.toHaveBeenCalled()
  const replacement = screen.getByLabelText('New secret')
  expect(replacement).toHaveAttribute('type', 'password')
  await user.click(screen.getByRole('button', { name: 'View secret' }))
  await user.type(
    await screen.findByLabelText(/Authenticator code/, { selector: 'input' }),
    '123456'
  )
  expect(screen.getByRole('button', { name: 'Verify' })).toBeEnabled()
  await user.click(screen.getByRole('button', { name: 'Verify' }))
  await waitFor(() => expect(post).toHaveBeenCalledTimes(2))
  expect(await screen.findByText('private-fixture')).toBeVisible()
  expect(get).toHaveBeenCalled()
  expect(JSON.stringify(cache.getQueriesData({}))).not.toContain(
    'private-fixture'
  )
  await user.selectOptions(screen.getByRole('combobox'), 'SESSION_SECRET')
  expect(screen.queryByText('private-fixture')).toBeNull()
})

test('a purchase configuration edit queues without a verification prompt', async () => {
  const { DeploymentConfig } = await import('../components/DeploymentConfig')
  const user = userEvent.setup()
  const data = {
    pin: 'b'.repeat(64),
    fields: { 'routes.json': '{}', 'purchase.json': '{"1/m":"p+c"}' },
    protected: ['SQL_DSN'],
    events: [],
  }
  vi.spyOn(api, 'get').mockResolvedValue({ data: { success: true, data } })
  const post = vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: true, data: 'queued-id' },
  })
  render(
    <QueryClientProvider client={new QueryClient()}>
      <DeploymentConfig />
    </QueryClientProvider>
  )
  await user.click(
    screen.getByRole('button', { name: 'Deployment configuration' })
  )
  await user.selectOptions(await screen.findByRole('combobox'), 'purchase.json')
  const editor = await screen.findByRole('textbox', {
    name: 'Configuration item',
  })
  await user.clear(editor)
  await user.click(editor)
  await user.paste('{"1/m":"p+c","2/m":"p+c"}')
  await user.click(screen.getByRole('button', { name: 'Apply to all nodes' }))
  expect(await screen.findByText('No changes yet')).toBeVisible()
  expect(post).toHaveBeenCalledTimes(1)
  expect(post.mock.calls[0][0]).toBe('/api/system-info/deployment')
  expect(post.mock.calls[0][2]?.headers).not.toHaveProperty('X-Security-Proof')
})
