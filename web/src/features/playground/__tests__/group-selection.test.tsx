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
import { render, renderHook, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, test, vi } from 'vitest'

import { ModelGroupSelector } from '@/components/model-group-selector'
import { api } from '@/lib/api'

import { getUserGroups } from '../api'
import { usePlaygroundOptions } from '../hooks/use-playground-options'
import type { ModelOption } from '../types'

afterEach(() => vi.restoreAllMocks())

test('shows account group names in the picker and keeps the routing ID when selecting a group', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        default: { ratio: 1, desc: 'Legacy group' },
        grp_123: {
          display_name: 'Gemini 专线',
          ratio: 2,
          desc: 'Subscription',
        },
      },
    },
  })
  const groups = await getUserGroups()
  const onGroupChange = vi.fn()
  const user = userEvent.setup()

  const props = {
    selectedModel: 'gemini',
    models: [{ label: 'Gemini', value: 'gemini' }],
    onModelChange: vi.fn(),
    groups,
    onGroupChange,
  }

  const { rerender } = render(
    <ModelGroupSelector {...props} selectedGroup='default' />
  )
  const trigger = screen.getByRole('combobox', { name: 'Gemini · default' })
  await user.click(trigger)
  const option = await screen.findByRole('button', { name: 'Gemini 专线' })
  expect(screen.queryByText('grp_123')).not.toBeInTheDocument()
  await user.click(option)
  expect(onGroupChange).toHaveBeenCalledWith('grp_123')
  rerender(<ModelGroupSelector {...props} selectedGroup='grp_123' />)
  expect(option).toHaveAttribute('aria-pressed', 'true')
  expect(trigger).toHaveAccessibleName('Gemini · Gemini 专线')
  expect(trigger).toHaveTextContent('Gemini 专线')
})

test.each([
  ['gpt', ['gpt-6.3-astra', 'gpt-6.2-sol', 'gpt-6-astra', 'codex-auto-review']],
  [
    'claude',
    [
      'claude-opus-5-5',
      'claude-sonnet-5-5',
      'claude-fable-5-2',
      'claude-opus-4-8',
    ],
  ],
  ['gemini', ['gemini-4-carbon', 'gemini-4-neon', 'gemini-3.1-pro']],
  [
    'other',
    [
      'deepseek-v4.1-flash-1214',
      'deepseek-v4.1-flash-1017',
      'kimi-k3.1-pro',
      'kimi-k3',
    ],
  ],
] as const)(
  'uses the first sorted model only when the current selection is unavailable in %s',
  async (group, names) => {
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity } },
    })
    client.setQueryData(['playground-groups'], [{ label: group, value: group }])
    const models = [...names]
      .reverse()
      .map((value) => ({ label: value, value }))
    client.setQueryData(['playground-models', group], models)
    const setModels = vi.fn<(list: ModelOption[]) => void>()
    const updateConfig = vi.fn()
    const setGroups = vi.fn()
    const { rerender, unmount } = renderHook(
      (currentModel: string) =>
        usePlaygroundOptions({
          currentGroup: group,
          currentModel,
          setGroups,
          setModels,
          updateConfig,
        }),
      {
        initialProps: 'missing',
        wrapper: ({ children }) => (
          <QueryClientProvider client={client}>{children}</QueryClientProvider>
        ),
      }
    )
    await waitFor(() => expect(setModels).toHaveBeenCalled())
    expect(setModels.mock.calls[0][0].map((m) => m.value)).toEqual(names)
    expect(updateConfig).toHaveBeenCalledWith('model', names[0])
    updateConfig.mockClear()
    rerender(names[1])
    expect(updateConfig).not.toHaveBeenCalled()
    expect(models[0].value).toBe(names.at(-1))
    unmount()
    client.clear()
  }
)

test('keeps a requested model pending explicit replacement on an incompatible line', async () => {
  const client = new QueryClient({
    defaultOptions: { queries: { staleTime: Infinity } },
  })
  client.setQueryData(
    ['playground-groups'],
    [{ value: 'other', label: 'Other' }]
  )
  client.setQueryData(
    ['playground-models', 'other'],
    [{ value: 'second', label: 'Second' }]
  )
  const updateConfig = vi.fn()
  const { result, unmount } = renderHook(
    () =>
      usePlaygroundOptions({
        currentGroup: 'other',
        currentModel: 'first',
        requireMatch: true,
        updateConfig,
        setGroups: vi.fn(),
        setModels: vi.fn(),
      }),
    {
      wrapper: ({ children }) => (
        <QueryClientProvider client={client}>{children}</QueryClientProvider>
      ),
    }
  )
  expect(updateConfig).not.toHaveBeenCalled()
  expect(result.current.modelUnavailable).toBe(true)
  unmount()
  client.clear()
})
