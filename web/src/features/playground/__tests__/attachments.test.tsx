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
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, test, vi } from 'vitest'

import { PlaygroundInput } from '../components/input/playground-input'
import { DEFAULT_CONFIG, DEFAULT_PARAMETER_ENABLED } from '../constants'

function renderComposer() {
  const submit = vi.fn()
  render(
    <PlaygroundInput
      config={DEFAULT_CONFIG}
      onSubmit={submit}
      models={[{ label: 'Test', value: 'test' }]}
      modelValue='test'
      onModelChange={vi.fn()}
      groups={[{ label: 'Default', value: 'default' }]}
      groupValue='default'
      onGroupChange={vi.fn()}
      onConfigChange={vi.fn()}
      onParameterEnabledChange={vi.fn()}
      parameterEnabled={DEFAULT_PARAMETER_ENABLED}
    />
  )
  return { submit, area: screen.getByRole('textbox'), user: userEvent.setup() }
}

test('dropping text allows an attachment-only message and clears the draft after one send', async () => {
  const { submit, area, user } = renderComposer()
  fireEvent.drop(area, {
    dataTransfer: { types: ['Files'], files: [new File(['sample'], 'a.ts')] },
  })
  await screen.findByText('a.ts')
  expect(submit).not.toHaveBeenCalled()
  await user.click(screen.getAllByRole('button', { name: 'Send' })[0])
  await waitFor(() =>
    expect(submit).toHaveBeenCalledWith('', {
      kind: 'text',
      name: 'a.ts',
      value: 'sample',
    })
  )
  expect(screen.queryByText('a.ts')).not.toBeInTheDocument()
  await user.type(area, 'next{Enter}')
  await waitFor(() =>
    expect(submit).toHaveBeenLastCalledWith('next', undefined)
  )
  expect(submit).toHaveBeenCalledTimes(2)
})

test('pasting a file preserves the prompt and the remove button discards the attachment', async () => {
  const { submit, area, user } = renderComposer()
  await user.type(area, 'hello')
  fireEvent.paste(area, {
    clipboardData: {
      items: [{ kind: 'file', getAsFile: () => new File(['abc'], 'a.txt') }],
    },
  })
  await user.click(
    await screen.findByRole('button', { name: 'Remove attachment' })
  )
  expect(screen.queryByText('a.txt')).not.toBeInTheDocument()
  await user.click(area)
  await user.keyboard('{Enter}')
  await waitFor(() => expect(submit).toHaveBeenCalledWith('hello', undefined))
})

test('the attachment menu exposes only file and photo selection', async () => {
  const { user } = renderComposer()
  await user.click(screen.getByRole('button', { name: 'Attach' }))
  expect(await screen.findAllByRole('menuitem')).toHaveLength(2)
  expect(screen.getByRole('menuitem', { name: 'Upload photo' })).toBeVisible()
  expect(screen.getByRole('menuitem', { name: 'Upload file' })).toBeVisible()
})

test('web search opens guidance on click and keyboard activation without sending the draft', async () => {
  const { user, submit, area } = renderComposer()
  await user.type(area, 'draft')
  const search = screen.getByRole('button', { name: 'Web search' })
  expect(search).toBeEnabled()
  await user.click(search)
  const hint = await screen.findByRole('dialog', { name: 'Web search' })
  expect(hint).toHaveTextContent(
    'Web search is currently unavailable. Use a desktop agent with web search support.'
  )
  expect(search).toHaveAttribute('aria-expanded', 'true')
  await user.keyboard('{Escape}')
  await waitFor(() => expect(search).toHaveFocus())
  expect(search).toHaveAttribute('aria-expanded', 'false')
  await user.keyboard('{Enter}')
  expect(
    await screen.findByRole('dialog', { name: 'Web search' })
  ).toBeVisible()
  await user.click(search)
  await waitFor(() =>
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  )
  expect(area).toHaveValue('draft')
  expect(submit).not.toHaveBeenCalled()
})

test('a second file cannot silently replace the first attachment', async () => {
  const { area, user, submit } = renderComposer()
  for (const name of ['first.txt', 'second.txt']) {
    fireEvent.drop(area, {
      dataTransfer: { types: ['Files'], files: [new File([name], name)] },
    })
    await screen.findByText('first.txt')
  }
  await user.click(area)
  await user.keyboard('{Enter}')
  await waitFor(() =>
    expect(submit).toHaveBeenCalledWith(
      '',
      expect.objectContaining({ name: 'first.txt' })
    )
  )
  expect(submit).toHaveBeenCalledTimes(1)
})

test('an incompatible model blocks keyboard and button submission without losing a draft', async () => {
  const submit = vi.fn()
  const user = userEvent.setup()
  render(
    <PlaygroundInput
      config={DEFAULT_CONFIG}
      onSubmit={submit}
      models={[{ label: 'New', value: 'new' }]}
      modelValue=''
      onModelChange={vi.fn()}
      groups={[{ label: 'Pro', value: 'pro' }]}
      groupValue='pro'
      onGroupChange={vi.fn()}
      onConfigChange={vi.fn()}
      onParameterEnabledChange={vi.fn()}
      parameterEnabled={DEFAULT_PARAMETER_ENABLED}
    />
  )
  const area = screen.getByRole('textbox')
  await user.type(area, 'draft{Enter}')
  expect(screen.getAllByRole('button', { name: 'Send' })[0]).toBeDisabled()
  expect(submit).not.toHaveBeenCalled()
  expect(area).toHaveValue('draft')
})
