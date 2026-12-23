import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import * as storage from '../../../lib/storage/images'
import { PlaygroundImages } from '../playground-images'

beforeEach(() => {
  useAuthStore.getState().auth.setUser({ id: 1, username: 'A', role: 1 })
  vi.spyOn(storage, 'imageHistory').mockResolvedValue([])
  vi.stubGlobal('createImageBitmap', async () => ({ close: () => undefined }))
  vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:local')
  vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => undefined)
})
afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  useAuthStore.getState().auth.reset()
})
const props = { model: 'gpt-test', group: 'default', enabled: true }
test('an unavailable line still allows viewing local images but cannot start a paid request', async () => {
  const user = userEvent.setup()
  render(<PlaygroundImages {...props} enabled={false} />)
  await user.click(screen.getByRole('button', { name: 'Images' }))
  expect(await screen.findByText(/Select a GPT model/)).toBeVisible()
  await user.type(screen.getByLabelText('Describe the image'), 'fox')
  expect(screen.getByRole('button', { name: 'Generate image' })).toBeDisabled()
})
test('an image restored for this account is sent only when explicitly selected for editing and a failed response retains it', async () => {
  const user = userEvent.setup()
  const image = {
    id: 'test',
    created: 1,
    user: '1',
    blob: new Blob(['foo'], { type: 'image/png' }),
  }
  vi.mocked(storage.imageHistory).mockResolvedValue([image])
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: 'data: {"type":"response.failed"}\n\n' })
  render(<PlaygroundImages {...props} />)
  await user.click(screen.getByRole('button', { name: 'Images' }))
  await user.click(await screen.findByRole('button', { name: 'Edit image' }))
  await user.type(screen.getByLabelText('Describe the changes'), 'green')
  await user.click(screen.getByRole('button', { name: 'High' }))
  await user.click(screen.getByText('Edit image'))
  expect(await screen.findByRole('alert')).toHaveTextContent(
    /No image received/
  )
  expect(post).toHaveBeenCalledWith(
    '/pg/responses',
    {
      model: 'gpt-test',
      group: 'default',
      prompt: 'green',
      quality: 'high',
      image: 'data:image/png;base64,Zm9v',
    },
    expect.anything()
  )
  expect(screen.getByLabelText('Describe the changes')).toHaveValue('green')
  expect(screen.getByLabelText('Download')).toHaveAttribute(
    'download',
    'starlace-1.png'
  )
})
test('a completed image remains downloadable when local persistence fails', async () => {
  const user = userEvent.setup()
  const item = {
    type: 'image_generation_call',
    status: 'completed',
    result: 'Zm9v',
    output_format: 'png',
  }
  vi.spyOn(api, 'post').mockResolvedValue({
    data: `data: ${JSON.stringify({
      type: 'response.completed',
      response: { status: 'completed', output: [item] },
    })}\n\n`,
  })
  vi.mocked(storage.imageHistory).mockImplementation(async (_, change) => {
    if (change) throw new Error('quota exceeded')
    return []
  })
  render(<PlaygroundImages {...props} />)
  await user.click(screen.getByRole('button', { name: 'Images' }))
  const send = screen.getByRole('button', { name: 'Generate image' })
  expect(send).toBeDisabled()
  await user.type(screen.getByLabelText('Describe the image'), 'fox')
  await user.click(send)
  expect(await screen.findByRole('alert')).toHaveTextContent(
    /Local storage unavailable/
  )
  await waitFor(() =>
    expect(screen.getByLabelText('Download')).toHaveAttribute(
      'href',
      'blob:local'
    )
  )
  await user.click(screen.getByRole('button', { name: 'Preview image' }))
  expect(
    await screen.findByRole('dialog', { name: 'Preview image' })
  ).toBeVisible()
})
