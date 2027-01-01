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
