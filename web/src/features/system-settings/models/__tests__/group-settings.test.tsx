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
import { zodResolver } from '@hookform/resolvers/zod'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  fireEvent,
  render,
  screen,
  within,
  waitFor,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import { useForm } from 'react-hook-form'
import { assert, beforeEach, describe, expect, it, vi } from 'vitest'
import { z } from 'zod'

import { api } from '@/lib/api'

import type { GroupSettingsChange } from '../../api'
import { SettingsPageProvider } from '../../components/settings-page-context'
import { positiveIntegerSchema } from '../../utils/numeric-field'
import { GroupRatioForm } from '../group-ratio-form'

const defaults = {
  GroupRatio: '{"default":1,"vip":0.8}',
  GroupDisplayNames: '{}',
  GroupColors: '{}',
  GroupDefaultModels: '{}',
  TopupGroupRatio: '{"vip":1.2}',
  UserUsableGroups: '{"default":"Standard access","vip":"Premium access"}',
  GroupGroupRatio: '{}',
  AutoGroups: '["default","vip"]',
  MaxTokenAutoGroups: 5,
  DefaultUseAutoGroup: false,
  GroupSpecialUsableGroup: '{}',
}

const schema = z.object({
  GroupRatio: z.string(),
  GroupDisplayNames: z.string(),
  GroupColors: z.string(),
  GroupDefaultModels: z.string(),
  TopupGroupRatio: z.string(),
  UserUsableGroups: z.string(),
  GroupGroupRatio: z.string(),
  AutoGroups: z.string(),
  MaxTokenAutoGroups: positiveIntegerSchema('Enter a positive integer'),
  DefaultUseAutoGroup: z.boolean(),
  GroupSpecialUsableGroup: z.string(),
})

function Fixture(props: {
  onSave?: (values: typeof defaults) => Promise<void>
  initial?: Partial<typeof defaults>
  isSaving?: boolean
  client?: QueryClient
}) {
  const [actions, setActions] = useState<HTMLDivElement | null>(null)
  const [client] = useState(
    () =>
      props.client ??
      new QueryClient({ defaultOptions: { queries: { retry: false } } })
  )
  const form = useForm({
    defaultValues: { ...defaults, ...props.initial },
    resolver: zodResolver(schema),
  })
  return (
    <QueryClientProvider client={client}>
      <SettingsPageProvider actionsContainer={actions}>
        <div ref={setActions} />
        <GroupRatioForm
          form={form}
          onSave={props.onSave ?? (async () => {})}
          isSaving={props.isSaving ?? false}
        />
      </SettingsPageProvider>
    </QueryClientProvider>
  )
}

describe('group settings workspace', () => {
  beforeEach(() => {
    vi.spyOn(api, 'get').mockImplementation(async (path, config) => {
      if (path !== '/api/channel/models_enabled') {
        throw new Error('Unexpected API route')
      }
      const data =
        (config?.params as { group?: string } | undefined)?.group === 'vip'
          ? ['gpt-premium', 'claude-large']
          : ['gpt-standard']
      return { data: { success: true, data } }
    })
  })

  it('filters by description and clears search without discarding edits', async () => {
    const user = userEvent.setup()
    render(<Fixture />)
    const search = screen.getByRole('textbox', {
      name: 'Search groups by name or description',
    })
    await user.type(search, 'PREMIUM')
    expect(screen.getAllByRole('textbox', { name: 'Group name' })).toHaveLength(
      1
    )
    expect(screen.getByRole('textbox', { name: 'Group name' })).toHaveValue(
      'vip'
    )
    await user.clear(screen.getByRole('spinbutton', { name: 'Ratio' }))
    await user.type(screen.getByRole('spinbutton', { name: 'Ratio' }), '0.6')
    await user.click(screen.getByRole('button', { name: 'Clear search' }))
    expect(screen.getAllByRole('textbox', { name: 'Group name' })).toHaveLength(
      2
    )
    expect(screen.getAllByRole('spinbutton', { name: 'Ratio' })[1]).toHaveValue(
      0.6
    )
    await user.type(search, 'missing')
    expect(screen.getByText('No results found')).toBeVisible()
    await user.click(screen.getByRole('button', { name: 'Add group' }))
    expect(search).toHaveValue('')
    expect(
      screen
        .getAllByRole<HTMLInputElement>('textbox', { name: 'Group name' })
        .map((input) => input.value)
    ).toEqual(['group_1', 'default', 'vip'])
    expect(screen.getAllByRole('spinbutton', { name: 'Ratio' })[2]).toHaveValue(
      0.6
    )
  })

  it('prepends consecutive new groups and saves them without changing existing settings', async () => {
    const user = userEvent.setup()
    const onSave = vi.fn(async (_values: typeof defaults) => {})
    render(<Fixture onSave={onSave} />)

    await user.click(screen.getByRole('button', { name: 'Add group' }))
    await user.click(screen.getByRole('button', { name: 'Add group' }))
    expect(
      screen
        .getAllByRole<HTMLInputElement>('textbox', { name: 'Group name' })
        .map((input) => input.value)
    ).toEqual(['group_2', 'group_1', 'default', 'vip'])

    await user.click(
      screen.getByRole('button', { name: 'Save group settings' })
    )
    await waitFor(() => expect(onSave).toHaveBeenCalled())
    const saved = onSave.mock.calls[0][0]
    const names = Object.entries<string>(JSON.parse(saved.GroupDisplayNames))
    expect(names.map(([, label]) => label).sort()).toEqual([
      'group_1',
      'group_2',
    ])
    const [first, second] = names.map(([id]) => id)
    expect(first).toMatch(/^grp_[0-9a-f]{12}$/)
    expect(second).toMatch(/^grp_[0-9a-f]{12}$/)
    expect(second).not.toBe(first)
    expect(JSON.parse(saved.GroupRatio)).toEqual({
      [first]: 1,
      [second]: 1,
      default: 1,
      vip: 0.8,
    })
    expect(JSON.parse(saved.UserUsableGroups)).toEqual({
      [first]: '',
      [second]: '',
      default: 'Standard access',
      vip: 'Premium access',
    })
    expect(JSON.parse(saved.TopupGroupRatio)).toEqual({ vip: 1.2 })
    expect(saved.AutoGroups).toBe(defaults.AutoGroups)
  })

  it('prevents a bulk or row save when a new caption conflicts with a routing key', async () => {
    const user = userEvent.setup()
    const onSave = vi.fn(async (_values: typeof defaults) => {})
    render(
      <Fixture
        onSave={onSave}
        initial={{ GroupDisplayNames: '{"vip":"Premium"}' }}
      />
    )
    await user.click(screen.getByRole('button', { name: 'Add group' }))
    const input = screen.getByDisplayValue('group_1')
    fireEvent.change(input, { target: { value: 'vip' } })
    const row = input.closest('tr')
    assert(row)
    expect(input).toHaveAttribute('aria-invalid', 'true')
    expect(
      within(row).getByRole('button', { name: 'Save this group' })
    ).toBeDisabled()
    await user.click(
      screen.getByRole('button', { name: 'Save group settings' })
    )
    expect(onSave).not.toHaveBeenCalled()
    fireEvent.change(input, { target: { value: 'Premium' } })
    expect(input).toHaveAttribute('aria-invalid', 'true')
    fireEvent.change(input, { target: { value: 'New premium' } })
    await user.click(
      screen.getByRole('button', { name: 'Save group settings' })
    )
    await waitFor(() => expect(onSave).toHaveBeenCalledTimes(1))
  })

  it('shows a stored color and saves a new choice without changing any prices', async () => {
    const user = userEvent.setup()
    const onSave = vi.fn(async (_values: typeof defaults) => {})
    const initial = {
      GroupColors: '{"vip":"blue","default":"red"}',
      GroupRatio: '{"default":1,"vip":0.8}',
    }
    render(<Fixture initial={initial} onSave={onSave} />)

    const vipColorButton = screen.getByRole('button', {
      name: 'Group color and details for vip',
    })
    expect(vipColorButton).toHaveTextContent('Color')
    await user.click(vipColorButton)
    const color = screen.getByRole('combobox', { name: 'Group color' })
    expect(color).toHaveTextContent('Blue')
    await user.click(color)
    await user.click(await screen.findByRole('option', { name: 'Purple' }))
    expect(color).toHaveTextContent('Purple')
    await user.click(screen.getByRole('button', { name: 'Close' }))
    await user.click(
      screen.getByRole('button', { name: 'Save group settings' })
    )

    await waitFor(() => expect(onSave).toHaveBeenCalled())
    const saved = onSave.mock.calls[0][0]
    expect(JSON.parse(saved.GroupColors)).toEqual({
      vip: 'purple',
      default: 'red',
    })
    expect(saved.GroupRatio).toBe(initial.GroupRatio)
    expect(saved.TopupGroupRatio).toBe(defaults.TopupGroupRatio)
    expect(saved.UserUsableGroups).toBe(defaults.UserUsableGroups)
  })

  it('removes the override when restoring automatic color, including after reopening the details', async () => {
    const user = userEvent.setup()
    const onSave = vi.fn(async (_values: typeof defaults) => {})
    render(
      <Fixture initial={{ GroupColors: '{"vip":"pink"}' }} onSave={onSave} />
    )

    const open = screen.getByRole('button', {
      name: 'Group color and details for vip',
    })
    await user.click(open)
    await user.click(screen.getByRole('combobox', { name: 'Group color' }))
    await user.click(await screen.findByRole('option', { name: 'Auto' }))
    await user.click(screen.getByRole('button', { name: 'Close' }))
    await user.click(open)
    expect(
      screen.getByRole('combobox', { name: 'Group color' })
    ).toHaveTextContent('Auto')
    await user.click(screen.getByRole('button', { name: 'Close' }))
    await user.click(
      screen.getByRole('button', { name: 'Save group settings' })
    )
    await waitFor(() => expect(onSave).toHaveBeenCalled())
    expect(JSON.parse(onSave.mock.calls[0][0].GroupColors)).toEqual({})
  })

  it('keeps routing keys and preferences when renaming a group and removes only the deleted row', async () => {
    const user = userEvent.setup()
    const onSave = vi.fn(async (_values: typeof defaults) => {})
    render(
      <Fixture
        initial={{
          GroupColors: '{"vip":"teal","default":"blue","archived":"red"}',
          GroupDefaultModels:
            '{"vip":"claude-large","default":"gpt-standard","archived":"legacy-model"}',
        }}
        onSave={onSave}
      />
    )
    const vip = screen.getByDisplayValue('vip')
    await user.clear(vip)
    await user.type(vip, 'premium')
    const defaultRow = screen.getByDisplayValue('default').closest('tr')
    assert(defaultRow)
    await user.click(within(defaultRow).getByRole('button', { name: 'Delete' }))
    await user.click(
      screen.getByRole('button', { name: 'Save group settings' })
    )
    await waitFor(() => expect(onSave).toHaveBeenCalled())
    expect(JSON.parse(onSave.mock.calls[0][0].GroupDisplayNames)).toEqual({
      vip: 'premium',
    })
    expect(JSON.parse(onSave.mock.calls[0][0].GroupRatio)).toEqual({ vip: 0.8 })
    expect(JSON.parse(onSave.mock.calls[0][0].GroupColors)).toEqual({
      vip: 'teal',
      archived: 'red',
    })
    expect(JSON.parse(onSave.mock.calls[0][0].GroupDefaultModels)).toEqual({
      vip: 'claude-large',
      archived: 'legacy-model',
    })
  })

  it('retains a group while renaming the caption used to find it', async () => {
    const user = userEvent.setup()
    render(<Fixture initial={{ GroupDisplayNames: '{"vip":"Old caption"}' }} />)
    const search = screen.getByRole('textbox', {
      name: 'Search groups by name or description',
    })
    await user.type(search, 'Old caption')
    const name = screen.getByRole('textbox', { name: 'Group name' })
    await user.clear(name)
    await user.type(name, 'New caption')
    expect(name).toHaveValue('New caption')
    expect(
      screen.getByRole('button', { name: 'Save this group' })
    ).toBeEnabled()
    await user.clear(search)
    await user.type(search, 'Old caption')
    expect(screen.queryByDisplayValue('New caption')).not.toBeInTheDocument()
  })

  it('finds a saved alias by either name, loads models by ID and restores the original name', async () => {
    const user = userEvent.setup()
    const onSave = vi.fn(async (_values: typeof defaults) => {})
    render(
      <Fixture
        initial={{
          GroupDisplayNames: '{"vip":"GPT Express","default":"Standard"}',
        }}
        onSave={onSave}
      />
    )
    const search = screen.getByRole('textbox', {
      name: 'Search groups by name or description',
    })
    for (const term of ['VIP', 'express']) {
      fireEvent.change(search, { target: { value: term } })
      expect(screen.getByRole('textbox', { name: 'Group name' })).toHaveValue(
        'GPT Express'
      )
      expect(screen.getByText('ID · vip')).toBeVisible()
    }
    await user.click(
      screen.getByRole('button', {
        name: 'Group color and details for GPT Express',
      })
    )
    expect(screen.getByRole('dialog')).toHaveTextContent(
      'Group identifier · vip'
    )
    await waitFor(() =>
      expect(api.get).toHaveBeenCalledWith(
        '/api/channel/models_enabled',
        expect.objectContaining({ params: { group: 'vip' } })
      )
    )
    await user.click(screen.getByRole('button', { name: 'Close' }))
    await user.clear(search)
    const input = screen.getByDisplayValue('GPT Express')
    await user.clear(input)
    await user.tab()
    expect(input).toHaveValue('vip')
    await user.click(
      screen.getByRole('button', { name: 'Save group settings' })
    )
    await waitFor(() => expect(onSave).toHaveBeenCalled())
    expect(JSON.parse(onSave.mock.calls[0][0].GroupDisplayNames)).toEqual({
      default: 'Standard',
    })
    expect(onSave.mock.calls[0][0].GroupRatio).toBe(defaults.GroupRatio)
  })

  it('selects the default from models enabled for the opened group', async () => {
    const user = userEvent.setup()
    const onSave = vi.fn(async (_values: typeof defaults) => {})
    render(<Fixture onSave={onSave} />)

    await user.click(
      screen.getByRole('button', { name: 'Group color and details for vip' })
    )
    const field = screen.getByRole('combobox', { name: 'Default model' })
    await waitFor(() => expect(field).toBeEnabled())
    await user.click(field)
    await user.type(field, 'claude')
    expect(
      screen.queryByRole('option', { name: 'gpt-standard' })
    ).not.toBeInTheDocument()
    await user.click(
      await screen.findByRole('option', { name: 'claude-large' })
    )
    expect(onSave).not.toHaveBeenCalled()
    const details = screen.getByRole('dialog')
    expect(within(details).getByText('Unsaved changes')).toBeVisible()
    const save = within(details).getByRole('button', {
      name: 'Save this group',
    })
    const patch = vi
      .spyOn(api, 'patch')
      .mockRejectedValueOnce(new Error('offline'))
      .mockImplementationOnce(async (_path, body) => ({
        data: { success: true, data: (body as GroupSettingsChange).after },
      }))
    await user.click(save)
    expect(await within(details).findByRole('alert')).toBeVisible()
    expect(field).toHaveValue('claude-large')
    await user.click(save)
    await waitFor(() =>
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    )
    expect(onSave).not.toHaveBeenCalled()
    const before = {
      name: 'vip',
      ratio: 0.8,
      topup_ratio: 1.2,
      description: 'Premium access',
      display_name: null,
      color: null,
      default_model: null,
    }
    expect(patch.mock.calls).toEqual([
      [
        '/api/option/group',
        { before, after: { ...before, default_model: 'claude-large' } },
      ],
      [
        '/api/option/group',
        { before, after: { ...before, default_model: 'claude-large' } },
      ],
    ])
  })

  it('saves a renamed row or a newly added row without submitting another group’s edits', async () => {
    const user = userEvent.setup()
    const onSave = vi.fn(async (_values: typeof defaults) => {})
    const patch = vi
      .spyOn(api, 'patch')
      .mockImplementation(async (_path, body) => ({
        data: { success: true, data: (body as GroupSettingsChange).after },
      }))
    const client = new QueryClient()
    client.setQueryData(['token-auto-groups'], ['default'])
    render(<Fixture onSave={onSave} client={client} />)
    const names = screen.getAllByRole('textbox', { name: 'Group name' })
    fireEvent.change(screen.getAllByRole('spinbutton', { name: 'Ratio' })[0], {
      target: { value: '0.42' },
    })
    fireEvent.change(names[1], { target: { value: 'premium' } })
    const pricing = screen.getByRole('table', { name: 'Pricing groups' })
    const selectedRow = within(pricing)
      .getByDisplayValue('premium')
      .closest('tr')
    assert.ok(selectedRow)
    await user.click(
      within(selectedRow).getByRole('button', { name: 'Save this group' })
    )
    const before = {
      name: 'vip',
      ratio: 0.8,
      topup_ratio: 1.2,
      description: 'Premium access',
      display_name: null,
      color: null,
      default_model: null,
    }
    expect(patch).toHaveBeenCalledWith('/api/option/group', {
      before,
      after: { ...before, display_name: 'premium' },
    })
    expect(screen.getAllByRole('spinbutton', { name: 'Ratio' })[0]).toHaveValue(
      0.42
    )
    await user.click(screen.getByRole('button', { name: 'Add group' }))
    const newRow = within(pricing).getByDisplayValue('group_1').closest('tr')
    assert.ok(newRow)
    const newName = within(newRow).getByRole('textbox', { name: 'Group name' })
    const id = within(newRow).getByText(/^ID · grp_[0-9a-f]{12}$/).title
    await user.clear(newName)
    await user.type(newName, 'default-plus')
    await user.click(
      within(newRow).getByRole('button', { name: 'Save this group' })
    )
    expect(patch).toHaveBeenCalledWith('/api/option/group', {
      before: null,
      after: {
        name: id,
        ratio: 1,
        topup_ratio: null,
        description: '',
        display_name: 'default-plus',
        color: null,
        default_model: null,
      },
    })
    await waitFor(() =>
      expect(client.getQueryState(['token-auto-groups'])?.isInvalidated).toBe(
        true
      )
    )
    expect(onSave).not.toHaveBeenCalled()
  })

  it('shows model loading and an empty result while keeping the group settings editable', async () => {
    let finishRequest!: () => void
    const responseReady = new Promise<void>((resolve) => {
      finishRequest = resolve
    })
    vi.mocked(api.get).mockImplementationOnce(async () => {
      await responseReady
      return { data: { success: true, data: [] } }
    })
    const user = userEvent.setup()
    render(<Fixture />)
    await user.click(
      screen.getByRole('button', { name: 'Group color and details for vip' })
    )
    expect(screen.getByPlaceholderText('Loading...')).toBeDisabled()
    finishRequest()
    expect(
      await screen.findByPlaceholderText('No models available')
    ).toBeDisabled()
    expect(screen.getByRole('combobox', { name: 'Group color' })).toBeEnabled()
  })

  it('retains a stale model until the administrator clears it', async () => {
    const user = userEvent.setup()
    const onSave = vi.fn(async (_values: typeof defaults) => {})
    render(
      <Fixture
        initial={{ GroupDefaultModels: '{"vip":"retired-model"}' }}
        onSave={onSave}
      />
    )

    await user.click(
      screen.getByRole('button', { name: 'Group color and details for vip' })
    )
    expect(await screen.findByText('Unavailable')).toBeVisible()
    const field = screen.getByRole('combobox', { name: 'Default model' })
    expect(field).toHaveValue('retired-model')
    await user.click(screen.getByRole('button', { name: 'Clear selection' }))
    expect(field).toHaveValue('')
    await user.click(screen.getByRole('button', { name: 'Close' }))
    await user.click(
      screen.getByRole('button', { name: 'Save group settings' })
    )
    await waitFor(() => expect(onSave).toHaveBeenCalled())
    expect(JSON.parse(onSave.mock.calls[0][0].GroupDefaultModels)).toEqual({})
  })

  it('accepts a manual model when the model list fails to load', async () => {
    vi.mocked(api.get).mockRejectedValueOnce(
      new Error('Group model list unavailable')
    )
    const user = userEvent.setup()
    const onSave = vi.fn(async (_values: typeof defaults) => {})
    render(<Fixture onSave={onSave} />)
    await user.click(
      screen.getByRole('button', { name: 'Group color and details for vip' })
    )
    const manual = await screen.findByRole('textbox', { name: 'Default model' })
    await user.type(manual, 'known-model')
    await user.click(screen.getByRole('button', { name: 'Close' }))
    await user.click(
      screen.getByRole('button', { name: 'Save group settings' })
    )
    await waitFor(() => expect(onSave).toHaveBeenCalled())
    expect(JSON.parse(onSave.mock.calls[0][0].GroupDefaultModels)).toEqual({
      vip: 'known-model',
    })
  })

  it('keeps unfinished visibility rules while switching sections and supports keyboard tabs', async () => {
    const user = userEvent.setup()
    render(
      <Fixture
        initial={{
          GroupSpecialUsableGroup: '{"vip":{"+:default":"Standard"}}',
        }}
      />
    )
    const pricing = screen.getByRole('tab', { name: 'Pricing groups' })
    pricing.focus()
    await user.keyboard('{ArrowRight}{Enter}')
    expect(
      screen.getByRole('tab', { name: 'Special ratio rules' })
    ).toHaveAttribute('aria-selected', 'true')
    expect(
      screen.queryByRole('table', { name: 'Pricing groups' })
    ).not.toBeInTheDocument()
    await user.click(screen.getByRole('tab', { name: 'Group visibility' }))
    await user.click(screen.getByRole('button', { name: 'Add rule' }))
    expect(
      screen.getAllByRole('combobox', { name: 'Group name' })
    ).toHaveLength(2)
    await user.click(pricing)
    await user.click(screen.getByRole('tab', { name: 'Group visibility' }))
    expect(
      screen.getAllByRole('combobox', { name: 'Group name' })
    ).toHaveLength(2)
    const toggle = screen.getByRole('button', { name: 'Rules for vip' })
    await user.click(toggle)
    expect(toggle).toHaveAttribute('aria-expanded', 'false')
    await user.click(screen.getByRole('button', { name: 'Add rule' }))
    expect(toggle).toHaveAttribute('aria-expanded', 'true')
  })

  it('shows group display names for routing rules and saves their IDs', async () => {
    const user = userEvent.setup()
    const onSave = vi.fn(async (_values: typeof defaults) => {})
    render(
      <Fixture
        onSave={onSave}
        initial={{
          GroupDisplayNames: '{"vip":"Plus","default":"Standard"}',
          GroupGroupRatio: '{"vip":{"default":0.7}}',
          GroupSpecialUsableGroup: '{"vip":{"+:default":"Priority"}}',
        }}
      />
    )
    await user.click(screen.getByRole('button', { name: 'Add group' }))
    const draft = screen.getByDisplayValue('group_1')
    fireEvent.change(draft, { target: { value: 'Fast lane' } })
    const draftRow = draft.closest('tr')
    assert(draftRow)
    const id = within(draftRow).getByText(/^ID · grp_[0-9a-f]{12}$/).title
    await user.click(screen.getByRole('tab', { name: 'Special ratio rules' }))
    await user.click(screen.getByRole('button', { name: 'Rules for Plus' }))
    expect(screen.getByRole('cell', { name: 'Standard' })).toBeVisible()
    await user.click(screen.getByRole('tab', { name: 'Group visibility' }))
    expect(screen.getByRole('button', { name: 'Rules for Plus' })).toBeVisible()
    expect(screen.getByRole('combobox', { name: 'Group name' })).toHaveValue(
      'Standard'
    )
    await user.click(screen.getByRole('combobox', { name: 'Group name' }))
    await user.click(screen.getByRole('option', { name: 'Fast lane' }))
    await user.click(screen.getByRole('tab', { name: 'Pricing groups' }))
    fireEvent.change(draft, { target: { value: 'Renamed lane' } })
    await user.click(screen.getByRole('tab', { name: 'Group visibility' }))
    expect(screen.getByRole('combobox', { name: 'Group name' })).toHaveValue(
      'Renamed lane'
    )
    await user.click(screen.getByRole('tab', { name: 'Auto group order' }))
    await user.click(screen.getByRole('button', { name: 'Move Plus up' }))
    await user.click(
      screen.getByRole('button', { name: 'Save group settings' })
    )
    expect(JSON.parse(onSave.mock.calls[0][0].GroupSpecialUsableGroup)).toEqual(
      {
        vip: { [`+:${id}`]: 'Priority' },
      }
    )
    expect(JSON.parse(onSave.mock.calls[0][0].AutoGroups)).toEqual([
      'vip',
      'default',
    ])
  })

  it('reorders and removes auto groups with named controls and saves across sections', async () => {
    const user = userEvent.setup()
    const onSave = vi.fn(async (_values: typeof defaults) => {})
    render(<Fixture onSave={onSave} />)
    await user.click(screen.getByRole('tab', { name: 'Auto group order' }))
    const list = screen.getByRole('list', { name: 'Auto group order' })
    expect(
      screen.getByRole('button', { name: 'Move default up' })
    ).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Move vip down' })).toBeDisabled()
    await user.click(screen.getByRole('button', { name: 'Move vip up' }))
    expect(within(list).getAllByRole('listitem')[0]).toHaveTextContent('vip')
    await user.click(
      screen.getByRole('switch', { name: 'Default to auto groups' })
    )
    await user.click(screen.getByRole('button', { name: 'Remove default' }))
    expect(screen.getByRole('button', { name: 'Move vip up' })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Move vip down' })).toBeDisabled()
    await user.click(screen.getByRole('tab', { name: 'Pricing groups' }))
    await user.click(
      screen.getByRole('button', { name: 'Save group settings' })
    )
    await waitFor(() => expect(onSave).toHaveBeenCalled())
    expect(onSave.mock.calls[0]?.[0]).toEqual(
      expect.objectContaining({
        AutoGroups: '[\n  "vip"\n]',
        DefaultUseAutoGroup: true,
      })
    )
  })

  it('reorders from the drag handle with arrow keys, preserves unknown groups and saves the new order', async () => {
    const user = userEvent.setup()
    const onSave = vi.fn(async (_values: typeof defaults) => {})
    render(
      <Fixture
        onSave={onSave}
        initial={{
          AutoGroups: '["default","vip","retired"]',
          MaxTokenAutoGroups: 1,
        }}
      />
    )
    await user.click(screen.getByRole('tab', { name: 'Auto group order' }))
    const list = screen.getByRole('list', { name: 'Auto group order' })
    const handle = screen.getByRole('button', {
      name: 'Drag default to reorder',
    })
    handle.focus()
    await user.keyboard('{ArrowUp}')
    expect(within(list).getAllByRole('listitem')[0]).toHaveTextContent(
      'default'
    )
    await user.keyboard('{ArrowDown}{ArrowDown}{ArrowDown}')
    expect(within(list).getAllByRole('listitem')[2]).toHaveTextContent(
      'default'
    )
    expect(handle).toHaveFocus()
    await user.keyboard('{ArrowUp}')
    expect(within(list).getAllByRole('listitem')[1]).toHaveTextContent(
      'default'
    )
    expect(screen.getByText('Not in pricing table')).toBeVisible()
    await user.click(screen.getByRole('tab', { name: 'Pricing groups' }))
    await user.click(
      screen.getByRole('button', { name: 'Save group settings' })
    )
    await waitFor(() => expect(onSave).toHaveBeenCalled())
    expect(JSON.parse(onSave.mock.calls[0][0].AutoGroups)).toEqual([
      'vip',
      'default',
      'retired',
    ])
  })

  it('keeps a single auto group unchanged when using its drag handle keyboard controls', async () => {
    const user = userEvent.setup()
    render(<Fixture initial={{ AutoGroups: '["default"]' }} />)
    await user.click(screen.getByRole('tab', { name: 'Auto group order' }))
    const handle = screen.getByRole('button', {
      name: 'Drag default to reorder',
    })
    handle.focus()
    await user.keyboard('{ArrowUp}{ArrowDown}')
    const list = screen.getByRole('list', { name: 'Auto group order' })
    expect(within(list).getAllByRole('listitem')).toHaveLength(1)
    expect(within(list).getByRole('listitem')).toHaveTextContent('default')
    expect(handle).toHaveFocus()
    expect(
      screen.getByRole('button', { name: 'Move default up' })
    ).toBeDisabled()
    expect(
      screen.getByRole('button', { name: 'Move default down' })
    ).toBeDisabled()
  })

  it('opens the auto section and focuses its invalid limit when saving from another section', async () => {
    const user = userEvent.setup()
    const onSave = vi.fn(async (_values: typeof defaults) => {})
    render(<Fixture onSave={onSave} />)
    await user.click(screen.getByRole('tab', { name: 'Auto group order' }))
    fireEvent.change(
      screen.getByRole('spinbutton', {
        name: 'Maximum custom groups per token',
      }),
      { target: { value: '0' } }
    )
    await user.click(screen.getByRole('tab', { name: 'Pricing groups' }))
    await user.click(
      screen.getByRole('button', { name: 'Save group settings' })
    )
    await waitFor(() =>
      expect(
        screen.getByRole('tab', { name: 'Auto group order' })
      ).toHaveAttribute('aria-selected', 'true')
    )
    const input = screen.getByRole('spinbutton', {
      name: 'Maximum custom groups per token',
    })
    expect(input).toHaveAttribute('aria-invalid', 'true')
    await waitFor(() => expect(input).toHaveFocus())
    expect(screen.getByText('Enter a positive integer')).toBeVisible()
    expect(onSave).not.toHaveBeenCalled()
  })

  it('shows empty state guidance and disables save during a pending request', async () => {
    const user = userEvent.setup()
    render(
      <Fixture
        isSaving
        initial={{
          GroupRatio: '{}',
          TopupGroupRatio: '{}',
          UserUsableGroups: '{}',
          AutoGroups: '[]',
        }}
      />
    )
    expect(
      screen.getByText('No groups yet. Add a group to get started.')
    ).toBeVisible()
    expect(screen.getByRole('button', { name: 'Saving...' })).toBeDisabled()
    await user.click(screen.getByRole('tab', { name: 'Special ratio rules' }))
    expect(
      screen.getByText('Base group ratios apply until you add an override.')
    ).toBeVisible()
    await user.click(screen.getByRole('tab', { name: 'Auto group order' }))
    expect(screen.getByText('No auto groups configured')).toBeVisible()
  })

  it('preserves pricing edits when switching between visual and JSON editors', async () => {
    const user = userEvent.setup()
    render(<Fixture />)
    await user.clear(
      screen.getAllByRole('textbox', { name: 'Group description' })[1]
    )
    await user.type(
      screen.getAllByRole('textbox', { name: 'Group description' })[1],
      'Updated description'
    )
    await user.click(screen.getByRole('button', { name: 'Switch to JSON' }))
    await user.click(screen.getByRole('button', { name: 'Switch to Visual' }))
    expect(
      screen.getAllByRole('textbox', { name: 'Group description' })[1]
    ).toHaveValue('Updated description')
  })
})
