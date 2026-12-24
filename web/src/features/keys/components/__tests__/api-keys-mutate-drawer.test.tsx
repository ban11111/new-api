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
import {
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterContextProvider,
} from '@tanstack/react-router'
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, test, vi } from 'vitest'

import type { ApiKey } from '../../types'

const router = createRouter({
  routeTree: createRootRoute(),
  history: createMemoryHistory({ initialEntries: ['/'] }),
})

const { createInstance } = await import('i18next')
const { I18nextProvider, initReactI18next } = await import('react-i18next')
const { QueryClient, QueryClientProvider } =
  await import('@tanstack/react-query')
const { api } = await import('@/lib/api')
const { ApiKeysProvider, useApiKeys } = await import('../api-keys-provider')
const { ApiKeysDialogs } = await import('../api-keys-dialogs')
const { ApiKeysMutateDrawer } = await import('../api-keys-mutate-drawer')

const i18n = createInstance()
await i18n.use(initReactI18next).init({
  lng: 'en',
  resources: { en: { translation: {} } },
})

type ApiMethod = (url: string, data?: unknown) => Promise<{ data: unknown }>
type MockableApi = {
  get: ApiMethod
  post: ApiMethod
}
type RenderedDrawer = {
  queryClient: InstanceType<typeof QueryClient>
}

const apiClient = api as unknown as MockableApi
const originalGet = apiClient.get
const originalPost = apiClient.post
let renderedDrawer: RenderedDrawer | null = null

function installApiFixtures(createdPayloads: Array<Record<string, unknown>>) {
  apiClient.get = async (url) => {
    if (url.startsWith('/api/token/search?')) {
      const items = createdPayloads.map(({ name }) => ({ name }))
      return { data: { success: true, data: { items, total: items.length } } }
    }
    switch (url) {
      case '/api/status':
        return { data: { data: { default_use_auto_group: true } } }
      case '/api/user/models':
        return { data: { success: true, data: [] } }
      case '/api/pricing':
        return { data: { success: true, data: [] } }
      case '/api/user/self/groups':
        return {
          data: {
            success: true,
            data: {
              auto: { desc: 'Automatic routing', ratio: 'auto' },
              default: { desc: 'Standard access', ratio: 1 },
              vip: {
                desc: 'Priority access',
                display_name: 'Studio',
                ratio: 2,
              },
            },
          },
        }
      case '/api/token/auto-groups':
        return {
          data: {
            success: true,
            data: { groups: ['vip', 'default'], max_count: 3 },
          },
        }
      default:
        throw new Error(`Unexpected GET ${url}`)
    }
  }
  apiClient.post = async (url, data) => {
    expect(url).toBe('/api/token/')
    expect(data && typeof data === 'object').toBeTruthy()
    createdPayloads.push(data as Record<string, unknown>)
    return { data: { success: true, data: {} } }
  }
}

function CreateKeyDialogs(props: { model?: string }) {
  const { setOpen } = useApiKeys()
  return (
    <>
      <button type='button' onClick={() => setOpen('create')}>
        Create a key
      </button>
      <ApiKeysDialogs preferredModel={props.model} />
    </>
  )
}

async function renderCreateDrawer(
  waitForSetup = true,
  model?: string
): Promise<void> {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  const freshAt = Date.now() + 60_000
  queryClient.setQueryData(
    ['status'],
    { default_use_auto_group: true },
    { updatedAt: freshAt }
  )
  queryClient.setQueryData(
    ['user-models'],
    { success: true, data: [] },
    { updatedAt: freshAt }
  )
  if (waitForSetup) {
    queryClient.setQueryData(
      ['user-groups'],
      {
        success: true,
        data: {
          auto: { desc: 'Automatic routing', ratio: 'auto' },
          default: { desc: 'Standard access', ratio: 1 },
          vip: { desc: 'Priority access', display_name: 'Studio', ratio: 2 },
        },
      },
      { updatedAt: freshAt }
    )
  }
  if (waitForSetup) {
    queryClient.setQueryData(
      ['token-auto-groups'],
      {
        success: true,
        data: { groups: ['vip', 'default'], max_count: 3 },
      },
      { updatedAt: freshAt }
    )
  }
  renderedDrawer = { queryClient }

  render(
    <QueryClientProvider client={queryClient}>
      <I18nextProvider i18n={i18n}>
        <ApiKeysProvider>
          <RouterContextProvider router={router}>
            <CreateKeyDialogs model={model} />
          </RouterContextProvider>
        </ApiKeysProvider>
      </I18nextProvider>
    </QueryClientProvider>
  )
  fireEvent.click(screen.getByText('Create a key'))
  if (!waitForSetup) return
  await waitFor(
    () => {
      expect(getControlByLabel('Group')).toBeEnabled()
    },
    { timeout: 1500 }
  )
}

function findButton(text: string, required: true): HTMLButtonElement
function findButton(text: string, required: false): HTMLButtonElement | null
function findButton(text: string, required = true): HTMLButtonElement | null {
  const button = screen
    .queryAllByRole<HTMLButtonElement>('button')
    .find((candidate) => candidate.textContent?.includes(text))
  if (required && !button) {
    throw new Error(`Expected button containing "${text}"`)
  }
  return button ?? null
}

function getControlByLabel(
  labelText: 'Key name' | 'Keys to create'
): HTMLInputElement
function getControlByLabel(labelText: 'Group'): HTMLButtonElement
function getControlByLabel(labelText: 'Automatic line order'): HTMLElement
function getControlByLabel(labelText: string): HTMLElement {
  const label = [...document.querySelectorAll<HTMLLabelElement>('label')].find(
    (candidate) => candidate.textContent?.trim() === labelText
  )
  if (!label) {
    throw new Error(`Expected label "${labelText}"`)
  }

  const control =
    label.control ??
    label
      .closest('[data-slot="form-item"]')
      ?.querySelector<HTMLElement>(
        '[data-slot="form-control"], input, textarea, button[role="combobox"], [role="group"]'
      )
  if (!control) {
    throw new Error(`Expected control for label "${labelText}"`)
  }
  return control
}

function changeInput(input: HTMLInputElement, value: string): void {
  fireEvent.input(input, { target: { value } })
}

function selectComboboxOption(
  trigger: HTMLButtonElement,
  optionDescription: string
): void {
  fireEvent.click(trigger)
  const option = [
    ...document.querySelectorAll<HTMLElement>('[data-slot="command-item"]'),
  ].find((candidate) => candidate.textContent?.includes(optionDescription))
  if (!option) {
    throw new Error(`Expected option containing "${optionDescription}"`)
  }
  fireEvent.click(option)
}

afterEach(() => {
  apiClient.get = originalGet
  apiClient.post = originalPost
  localStorage.clear()
  if (renderedDrawer) {
    renderedDrawer.queryClient.clear()
    renderedDrawer = null
  }
})

describe('API key connection after creation', () => {
  test('preselects GPT and saves exactly the extra groups picked without enabling retries', async () => {
    const payloads: Array<Record<string, unknown>> = []
    installApiFixtures(payloads)
    const original = apiClient.get
    apiClient.get = async (url, ...args) => {
      if (url === '/api/user/self/groups') {
        return {
          data: {
            success: true,
            data: {
              auto: { ratio: 'auto' },
              default: { display_name: 'gpt' },
              vip: { display_name: 'claude' },
              g: { display_name: 'gemini' },
              other: { display_name: 'Other models' },
            },
          },
        }
      }
      return original(url, ...args)
    }
    await renderCreateDrawer(false)
    const gpt = await screen.findByRole('button', { name: 'GPT' })
    expect(gpt).toHaveAttribute('aria-pressed', 'true')
    changeInput(getControlByLabel('Key name'), 'personal')
    fireEvent.click(screen.getByRole('button', { name: 'Other models' }))
    fireEvent.click(screen.getByRole('button', { name: 'Claude' }))
    expect(screen.getByRole('button', { name: 'Gemini' })).toBeDisabled()
    fireEvent.click(gpt)
    fireEvent.click(findButton('Create API Key', true))
    await waitFor(() =>
      expect(payloads[0]).toMatchObject({
        group: 'auto',
        auto_groups: ['other', 'vip'],
        cross_group_retry: false,
      })
    )
  })
  test('requires a manual line even if Auto is configured and there is a real default group', async () => {
    const payloads: Array<Record<string, unknown>> = []
    installApiFixtures(payloads)
    await renderCreateDrawer()
    changeInput(getControlByLabel('Key name'), 'explicit')
    const trigger = getControlByLabel('Group')
    expect(trigger).toHaveTextContent('Select a line that supports your model')
    expect(trigger).toHaveAttribute('aria-required', 'true')
    expect(screen.queryByText('Billed by the line used')).toBeNull()
    expect(findButton('Create API Key', true)).toBeDisabled()
    const form = trigger.closest('form')
    if (!form) throw new Error('Missing key form')
    fireEvent.submit(form)
    await waitFor(() => expect(trigger).toHaveAttribute('aria-invalid', 'true'))
    expect(payloads).toHaveLength(0)
    fireEvent.click(trigger)
    expect(screen.queryByText('Default line')).toBeNull()
    fireEvent.click(
      await screen.findByRole('option', { name: /Standard access/ })
    )
    fireEvent.click(findButton('Create API Key', true))
    await waitFor(() => expect(payloads[0]?.group).toBe('default'))
  })
  test('keeps a long group name constrained and its precise multiplier available in the labelled selector', async () => {
    const payloads: Array<Record<string, unknown>> = []
    installApiFixtures(payloads)
    await renderCreateDrawer()
    const group = 'production-with-a-very-long-group-name'
    const displayName = 'Studio with an extended display name'
    await act(async () => {
      renderedDrawer?.queryClient.setQueryData(['user-groups'], {
        success: true,
        data: {
          [group]: {
            display_name: displayName,
            desc: 'An extended description '.repeat(20),
            ratio: 0.00008,
            color: 'pink',
          },
        },
      })
    })
    const trigger = await screen.findByRole<HTMLButtonElement>('combobox', {
      name: 'Group',
    })
    await waitFor(() => expect(trigger).toBeEnabled())
    fireEvent.click(trigger)
    fireEvent.click(
      await screen.findByRole('option', { name: new RegExp(displayName) })
    )
    expect(trigger.closest('[data-slot="form-item"]')).toHaveClass(
      'grid-cols-1'
    )
    expect(trigger).toHaveClass('min-w-0')
    expect(within(trigger).getByText('0.00008x')).toBeVisible()
    expect(screen.getByText('0.008% of base price')).toBeVisible()
    expect(trigger.querySelector('.bg-pink-500')).toBeVisible()
    expect(trigger).toHaveTextContent(displayName)
    changeInput(getControlByLabel('Key name'), 'studio token')
    fireEvent.click(findButton('Create API Key', true))
    await waitFor(() => expect(payloads).toHaveLength(1))
    expect(payloads[0].group).toBe(group)
  })

  test('retains the name and quantity typed before routing defaults arrive, and clears the next form', async () => {
    installApiFixtures([])
    const original = apiClient.get
    let finishSetup!: () => void
    const delayed = new Promise<void>((resolve) => {
      finishSetup = resolve
    })
    apiClient.get = async (url) => {
      if (
        url === '/api/token/auto-groups' ||
        url.startsWith('/api/token/search?')
      ) {
        await delayed
      }
      return original(url)
    }
    await renderCreateDrawer(false)
    expect(findButton('Create API Key', true)).toBeDisabled()
    changeInput(getControlByLabel('Key name'), 'typed-early')
    fireEvent.click(findButton('Advanced Settings', true))
    changeInput(getControlByLabel('Keys to create'), '2')
    await act(async () => finishSetup())
    await waitFor(() => expect(getControlByLabel('Group')).toBeEnabled())
    expect(findButton('Create API Key', true)).toBeDisabled()
    selectComboboxOption(getControlByLabel('Group'), 'Standard access')
    expect(getControlByLabel('Key name')).toHaveValue('typed-early')
    expect(getControlByLabel('Keys to create')).toHaveValue(2)
    fireEvent.click(screen.getAllByRole('button', { name: 'Close' })[0])
    fireEvent.click(await screen.findByText('Create a key'))
    await waitFor(() => expect(getControlByLabel('Group')).toBeEnabled())
    expect(findButton('Create API Key', true)).toBeDisabled()
    await waitFor(() =>
      expect(getControlByLabel('Key name')).toHaveValue('My API key')
    )
    fireEvent.click(findButton('Advanced Settings', true))
    expect(getControlByLabel('Keys to create')).toHaveValue(1)
  })

  test('offers only confirmed keys after partial batch failure and fetches the selected credential on demand', async () => {
    const user = userEvent.setup()
    installApiFixtures([])
    const post = vi
      .spyOn(apiClient, 'post')
      .mockResolvedValueOnce({ data: { success: true, data: { id: 41 } } })
      .mockResolvedValueOnce({ data: { success: true, data: { id: 76 } } })
      .mockRejectedValueOnce(new Error('offline'))
      .mockResolvedValue({
        data: { success: true, data: { key: 'fixture-only' } },
      })
    await renderCreateDrawer()
    selectComboboxOption(getControlByLabel('Group'), 'Standard access')
    changeInput(getControlByLabel('Key name'), 'integration')
    fireEvent.click(findButton('Advanced Settings', true))
    changeInput(getControlByLabel('Keys to create'), '4')
    fireEvent.click(findButton('Create API Key', true))
    const dialog = await screen.findByRole('dialog', {
      name: 'API Key created successfully',
    })
    renderedDrawer?.queryClient.setQueryData(['api-key-models', 76], {
      success: true,
      data: ['chat-demo', 'voice'],
    })
    renderedDrawer?.queryClient.setQueryData(['pricing'], {
      success: true,
      data: [
        { model_name: 'chat-demo', supported_endpoint_types: ['openai'] },
        { model_name: 'voice', supported_endpoint_types: ['audio'] },
      ],
    })
    const selector = within(dialog).getByRole('combobox', { name: 'API Key' })
    expect(within(selector).getAllByRole('option')).toHaveLength(2)
    await user.selectOptions(selector, '1')
    await user.click(
      within(dialog).getByRole('button', { name: 'Copy cURL command' })
    )
    const code = await navigator.clipboard.readText()
    expect(code).toContain('/v1/chat/completions')
    expect(code).toContain('chat-demo')
    expect(code).toContain('Reply OK')
    expect(
      within(dialog).getByRole('option', { name: 'voice' })
    ).toBeInTheDocument()
    expect(
      within(dialog).getByRole('link', { name: 'View quick start' })
    ).toHaveAttribute('href', expect.stringContaining('/docs'))
    await user.selectOptions(
      within(dialog).getByRole('combobox', { name: 'Model name' }),
      'GET /v1/models'
    )
    await user.click(
      within(dialog).getByRole('button', { name: 'Copy cURL command' })
    )
    expect(await navigator.clipboard.readText()).toContain('/v1/models')
    expect(code).toContain('$OPENAI_API_KEY')
    expect(code).toContain('read -rs OPENAI_API_KEY')
    expect(code).not.toContain('fixture-only')
    expect(post.mock.calls.map(([url]) => url)).toEqual(
      Array(3).fill('/api/token/')
    )
    await user.click(
      within(dialog).getByRole('button', { name: 'Copy API key' })
    )
    await waitFor(() =>
      expect(post).toHaveBeenLastCalledWith('/api/token/76/key')
    )
    expect(await navigator.clipboard.readText()).toBe('sk-fixture-only')
    expect(dialog).not.toHaveTextContent('sk-fixture-only')
  })

  test('shows usable lines for a chosen model and does not substitute another model when the key lacks access', async () => {
    const user = userEvent.setup()
    installApiFixtures([])
    vi.spyOn(apiClient, 'post').mockResolvedValue({
      data: { success: true, data: { id: 12 } },
    })
    await renderCreateDrawer(true, 'target')
    renderedDrawer?.queryClient.setQueryData(['pricing'], {
      success: true,
      data: [
        {
          model_name: 'target',
          enable_groups: ['default', 'unavailable'],
          supported_endpoint_types: ['openai'],
        },
        {
          model_name: 'other',
          enable_groups: ['vip'],
          supported_endpoint_types: ['openai'],
        },
      ],
    })
    expect(await screen.findByText('Lines for target: default')).toBeVisible()
    selectComboboxOption(getControlByLabel('Group'), 'Standard access')
    changeInput(getControlByLabel('Key name'), 'integration')
    fireEvent.click(findButton('Create API Key', true))
    const dialog = within(
      await screen.findByRole('dialog', {
        name: 'API Key created successfully',
      })
    )
    renderedDrawer?.queryClient.setQueryData(['api-key-models', 12], {
      success: true,
      data: ['other'],
    })

    expect(
      await dialog.findByText(/Chat is unavailable for target/)
    ).toBeVisible()
    expect(
      dialog.getByRole('combobox', { name: 'Model name' })
    ).toHaveDisplayValue('GET /v1/models')
    await user.selectOptions(
      dialog.getByRole('combobox', { name: 'Model name' }),
      'other'
    )
    expect(
      dialog.getByText('Running this request may incur charges.')
    ).toBeVisible()
    expect(
      dialog.getByRole('button', { name: 'Import to CC Switch' })
    ).toBeVisible()
  })

  test('closing a pending batch stops further submissions and leaves its connection guide closed', async () => {
    installApiFixtures([])
    let complete!: (value: { data: unknown }) => void
    const created = new Promise<{ data: unknown }>((resolve) => {
      complete = resolve
    })
    const post = vi.spyOn(apiClient, 'post').mockReturnValue(created)
    await renderCreateDrawer()
    selectComboboxOption(getControlByLabel('Group'), 'Standard access')
    changeInput(getControlByLabel('Key name'), 'cancelled')
    fireEvent.click(findButton('Advanced Settings', true))
    changeInput(getControlByLabel('Keys to create'), '3')
    fireEvent.click(findButton('Create API Key', true))
    await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
    fireEvent.click(screen.getAllByRole('button', { name: 'Close' })[0])
    await waitFor(() =>
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    )
    await act(async () =>
      complete({ data: { success: true, data: { id: 41 } } })
    )
    expect(post).toHaveBeenCalledTimes(1)
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  })
})

describe('API keys mutate drawer Auto group integration', () => {
  test('continues the shared name sequence across a batch and the next drawer', async () => {
    const keys: Array<Record<string, unknown>> = [
      { name: 'My API key' },
      { name: 'personal' },
    ]
    installApiFixtures(keys)
    await renderCreateDrawer()
    await waitFor(() =>
      expect(getControlByLabel('Key name')).toHaveValue('My API key 2')
    )
    selectComboboxOption(getControlByLabel('Group'), 'Standard access')
    fireEvent.click(findButton('Advanced Settings', true))
    changeInput(getControlByLabel('Keys to create'), '2')
    fireEvent.click(findButton('Create API Key', true))
    await waitFor(() =>
      expect(keys.slice(2).map((k) => k.name)).toEqual([
        'My API key 2',
        'My API key 3',
      ])
    )
    fireEvent.click(await screen.findByText('Create a key'))
    await waitFor(() =>
      expect(getControlByLabel('Key name')).toHaveValue('My API key 4')
    )
  })

  test('inherits the root Auto order and sends an empty override for every batch-created key', async () => {
    const createdPayloads: Array<Record<string, unknown>> = []
    installApiFixtures(createdPayloads)
    await renderCreateDrawer()

    const groupTrigger = getControlByLabel('Group')
    selectComboboxOption(groupTrigger, 'Automatic routing')
    expect(groupTrigger.textContent?.includes('auto')).toBe(true)
    expect(
      document.body.textContent?.includes('Using the global order (2 lines)')
    ).toBe(true)
    expect(
      [
        ...document.querySelectorAll('[data-slot="global-auto-order-name"]'),
      ].map((item) => item.textContent)
    ).toEqual(['Studio', 'default'])
    expect(findButton('Restore global Auto', true).disabled).toBe(true)

    changeInput(getControlByLabel('Key name'), 'batch')
    fireEvent.click(findButton('Advanced Settings', true))
    changeInput(getControlByLabel('Keys to create'), '2')
    fireEvent.click(findButton('Create API Key', true))
    await waitFor(() => expect(createdPayloads).toHaveLength(2))

    expect(createdPayloads.length).toBe(2)
    expect(createdPayloads[0]?.name).toBe('batch')
    for (const payload of createdPayloads) {
      expect(payload.group).toBe('auto')
      expect(payload.auto_groups).toEqual([])
      expect(payload.cross_group_retry).toBe(true)
    }
  })

  test('preserves an unsaved custom order and mode after Auto to ordinary to Auto changes', async () => {
    const createdPayloads: Array<Record<string, unknown>> = []
    installApiFixtures(createdPayloads)
    await renderCreateDrawer()

    selectComboboxOption(getControlByLabel('Group'), 'Automatic routing')
    const autoOrderControl = getControlByLabel('Automatic line order')
    const addGroupTrigger = autoOrderControl.querySelector<HTMLButtonElement>(
      'button[role="combobox"]'
    )
    if (!addGroupTrigger) {
      throw new Error('Expected Auto group order combobox')
    }
    selectComboboxOption(addGroupTrigger, 'Priority access')

    expect(
      document.querySelector('button[aria-label="Remove Studio"]')
    ).toBeTruthy()
    expect(document.body.textContent?.includes('1 / 3 lines selected')).toBe(
      true
    )
    expect(findButton('Restore global Auto', true).disabled).toBe(false)

    const groupTrigger = getControlByLabel('Group')
    selectComboboxOption(groupTrigger, 'Standard access')
    expect(document.querySelector('button[aria-label="Remove Studio"]')).toBe(
      null
    )
    selectComboboxOption(groupTrigger, 'Automatic routing')

    expect(
      document.querySelector('button[aria-label="Remove Studio"]')
    ).toBeTruthy()
    expect(document.body.textContent?.includes('1 / 3 lines selected')).toBe(
      true
    )
    expect(findButton('Restore global Auto', true).disabled).toBe(false)

    changeInput(getControlByLabel('Key name'), 'custom')
    fireEvent.click(findButton('Create API Key', true))
    await waitFor(() => expect(createdPayloads).toHaveLength(1))
    expect(createdPayloads[0]?.auto_groups).toEqual(['vip'])
  })
})

describe('API key expiry across editing sessions', () => {
  test.each(['close', 'save'] as const)(
    'keeps an uncached key non-expiring after %s of a key with an expiry',
    async (finish) => {
      installApiFixtures([])
      const first: ApiKey = {
        id: 1,
        name: 'expiring',
        key: '',
        status: 1,
        remain_quota: 0,
        used_quota: 0,
        unlimited_quota: true,
        expired_time: 2000000000,
        created_time: 1,
        accessed_time: 0,
        group: 'default',
        auto_groups: [],
        cross_group_retry: false,
        model_limits_enabled: false,
        model_limits: '',
        allow_ips: '',
        allow_user_quota_query: true,
      }
      const second = {
        ...first,
        id: 2,
        name: 'non-expiring',
        expired_time: -1,
        group: '',
      }
      let resolveDetail!: (value: { data: unknown }) => void
      const detail = new Promise<{ data: unknown }>((resolve) => {
        resolveDetail = resolve
      })
      const getFixture = apiClient.get
      const get = vi.spyOn(apiClient, 'get').mockImplementation((url) => {
        if (url === '/api/token/1') {
          return Promise.resolve({ data: { success: true, data: first } })
        }
        if (url === '/api/token/2') return detail
        return getFixture(url)
      })
      const put = vi
        .spyOn(api, 'put')
        .mockResolvedValue({ data: { success: true } })
      const queryClient = new QueryClient({
        defaultOptions: { queries: { retry: false } },
      })
      renderedDrawer = { queryClient }
      const close = vi.fn()
      const tree = (currentRow: ApiKey, open: boolean) => (
        <QueryClientProvider client={queryClient}>
          <I18nextProvider i18n={i18n}>
            <ApiKeysProvider>
              <ApiKeysMutateDrawer
                open={open}
                currentRow={currentRow}
                onOpenChange={close}
              />
            </ApiKeysProvider>
          </I18nextProvider>
        </QueryClientProvider>
      )
      const view = render(tree(first, true))
      await waitFor(() =>
        expect(findButton('Save changes', true)).toBeEnabled()
      )
      await waitFor(() => expect(screen.getByLabelText('Time')).toBeEnabled())

      if (finish === 'save') {
        fireEvent.click(findButton('Save changes', true))
        await waitFor(() => expect(put).toHaveBeenCalled())
        expect(put.mock.calls[0][1]).toMatchObject({
          id: 1,
          expired_time: 2000000000,
        })
      } else {
        fireEvent.click(screen.getAllByRole('button', { name: 'Close' })[0])
      }
      await waitFor(() => expect(close.mock.calls[0]?.[0]).toBe(false))
      view.rerender(tree(first, false))
      await waitFor(() =>
        expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
      )
      view.rerender(tree(second, true))
      await waitFor(() => expect(get).toHaveBeenCalledWith('/api/token/2'))
      expect(findButton('Save changes', true)).toBeDisabled()
      await act(async () =>
        resolveDetail({ data: { success: true, data: second } })
      )
      await waitFor(() =>
        expect(findButton('Save changes', true)).toBeEnabled()
      )
      expect(
        screen.getByRole('button', { name: 'Never expires' })
      ).toBeVisible()
      expect(screen.getByLabelText('Time')).toBeDisabled()
      const groupControl = getControlByLabel('Group')
      expect(groupControl).toHaveTextContent('Default line')
      if (finish === 'save') {
        selectComboboxOption(groupControl, 'Standard access')
        fireEvent.click(groupControl)
        expect(screen.queryByText('Default line')).toBeNull()
        fireEvent.keyDown(groupControl, { key: 'Escape' })
      }
      fireEvent.click(findButton('Save changes', true))
      await waitFor(() =>
        expect(put).toHaveBeenLastCalledWith(
          '/api/token/',
          expect.objectContaining({
            id: 2,
            expired_time: -1,
            group: finish === 'save' ? 'default' : '',
          })
        )
      )
    }
  )

  test.each(['Never', 'Clear'])(
    'submits a non-expiring key when its date is cleared with %s',
    async (action) => {
      const payloads: Array<Record<string, unknown>> = []
      installApiFixtures(payloads)
      await renderCreateDrawer()
      selectComboboxOption(getControlByLabel('Group'), 'Standard access')
      changeInput(getControlByLabel('Key name'), 'no-expiry')
      fireEvent.click(screen.getByRole('button', { name: '1 Month' }))
      expect(screen.getByLabelText('Time')).toBeEnabled()
      fireEvent.click(screen.getByRole('button', { name: action }))
      expect(
        screen.getByRole('button', { name: 'Never expires' })
      ).toBeVisible()
      expect(screen.getByLabelText('Time')).toBeDisabled()
      fireEvent.click(findButton('Create API Key', true))
      await waitFor(() => expect(payloads).toHaveLength(1))
      expect(payloads[0]?.expired_time).toBe(-1)
    }
  )
})

describe('API keys mutate drawer user quota query switch', () => {
  test('sends false for a new key after the switch, which starts on, is turned off', async () => {
    const createdPayloads: Array<Record<string, unknown>> = []
    installApiFixtures(createdPayloads)
    await renderCreateDrawer()

    fireEvent.click(findButton('Advanced Settings', true))
    const quotaQuerySwitch = await screen.findByRole('switch', {
      name: 'Allow querying user quota',
    })
    expect(quotaQuerySwitch).toBeChecked()
    fireEvent.click(quotaQuerySwitch)
    expect(quotaQuerySwitch).not.toBeChecked()

    selectComboboxOption(getControlByLabel('Group'), 'Standard access')
    changeInput(getControlByLabel('Key name'), 'no-user-quota')
    fireEvent.click(findButton('Create API Key', true))
    await waitFor(() => expect(createdPayloads).toHaveLength(1))
    expect(createdPayloads[0]?.allow_user_quota_query).toBe(false)
  })
})
