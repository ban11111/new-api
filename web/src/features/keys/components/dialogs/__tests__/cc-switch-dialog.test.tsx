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
/** @vitest-environment-options {"url":"https://www.starlace-ai.com/console/token"} */
import { runInNewContext } from 'node:vm'

import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { STATUS_QUERY_KEY } from '@/lib/status-query'

import { CCSwitchDialog } from '../cc-switch-dialog'

let queryClient: QueryClient

beforeEach(() => {
  queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: Infinity } },
  })
})

afterEach(() => {
  queryClient.clear()
})

function renderDialog(
  models = ['gpt-5.4', 'claude-sonnet-4-6'],
  defaultModel?: string
) {
  queryClient.setQueryData(['api-key-models', 17], {
    success: true,
    data: models,
    default_model: defaultModel,
  })
  render(
    <QueryClientProvider client={queryClient}>
      <CCSwitchDialog
        open
        tokenId={17}
        onOpenChange={vi.fn()}
        tokenKey='test-only'
      />
    </QueryClientProvider>
  )
}

describe('CC Switch model selection', () => {
  it.each([
    ['WorkBuddy', 'https://www.starlace-ai.com/v1/chat/completions'],
    ['Antigravity', 'https://www.starlace-ai.com'],
    ['Gemini', 'https://www.starlace-ai.com'],
    ['Codex', 'https://www.starlace-ai.com/v1'],
    ['Claude Desktop', 'https://www.starlace-ai.com'],
  ])(
    'imports %s with its protocol-specific www endpoint despite a different published node',
    async (app, endpoint) => {
      const launch = vi.spyOn(window, 'open').mockReturnValue(null)
      queryClient.setQueryData(STATUS_QUERY_KEY, {
        api_info: [{ url: 'https://api.example.com/proxy/v1/' }],
        server_address: 'https://starlace-ai.com',
      })
      renderDialog()
      const user = userEvent.setup()
      await user.click(screen.getByRole('radio', { name: app }))
      await user.click(screen.getByRole('combobox', { name: 'Primary Model' }))
      await user.click(await screen.findByRole('option', { name: 'gpt-5.4' }))
      await user.click(screen.getByRole('button', { name: 'Open CC Switch' }))
      const imported = new URL(String(launch.mock.calls[0]?.[0]))
      expect(imported.searchParams.get('endpoint')).toBe(endpoint)
      const params = imported.searchParams
      if (app === 'WorkBuddy' || app === 'Antigravity') {
        expect(params.get('app')).toBe(
          app === 'WorkBuddy' ? 'workbuddy' : 'agy'
        )
        expect(params.get('apiFormat')).toBe(
          app === 'WorkBuddy' ? 'openai_chat' : 'gemini_native'
        )
        expect(params.get('model')).toBe('gpt-5.4')
        expect(params.has('config')).toBe(false)
      }
      expect(params.get('usageEnabled')).toBe('true')
      expect(params.has('usageAccessToken')).toBe(false)
      expect(params.has('usageApiKey')).toBe(false)
      const script = Buffer.from(
        params.get('usageScript') ?? '',
        'base64'
      ).toString()
      expect(script).not.toContain('test-only')
      const { request, extractor } = runInNewContext(
        script
          .replace('{{baseUrl}}', endpoint)
          .replace('{{apiKey}}', 'sk-test-only')
      )
      expect(request.url).toBe('https://www.starlace-ai.com/api/usage/token/')
      expect(request.headers.Authorization).toBe('Bearer sk-test-only')
      const data = {
        total_used: 250000,
        total_available: 750000,
        unlimited_quota: false,
      }
      expect(extractor({ code: true, data })).toEqual([
        {
          planName: 'API Key',
          used: 0.5,
          remaining: 1.5,
          total: 2,
          unit: 'USD',
        },
      ])
      const results = extractor({
        code: true,
        data: {
          ...data,
          unlimited_quota: true,
          user_quota: { total_used: 1000000, total_available: 0 },
        },
      })
      expect(results).toHaveLength(2)
      expect(results[0]).toMatchObject({ used: 0.5 })
      expect(results[0]).not.toHaveProperty('remaining')
      expect(results[1]).toMatchObject({
        planName: 'Balance',
        used: 2,
        remaining: 0,
      })
      expect(extractor({ success: false })).toMatchObject({ isValid: false })
      expect(imported.searchParams.get('homepage')).toBe(
        'https://www.starlace-ai.com'
      )
    }
  )

  it.each(['Claude Desktop', 'Codex', 'Gemini', 'WorkBuddy', 'Antigravity'])(
    'opens %s models outside the clipping dialog and keeps the dialog open after selection',
    async (app) => {
      renderDialog()
      const user = userEvent.setup()
      await user.click(screen.getByRole('radio', { name: app }))
      const input = screen.getByRole('combobox', { name: 'Primary Model' })

      await user.click(input)

      expect(input).toHaveAttribute('aria-expanded', 'true')
      const list = await screen.findByRole('listbox')
      const dialog = screen.getByRole('dialog', { name: 'Import to CC Switch' })
      // The dialog is translated and clips overflow. Its popup must escape
      // that containing block to remain aligned and fully visible.
      expect(dialog).not.toContainElement(list)
      await user.click(screen.getByRole('option', { name: 'gpt-5.4' }))
      await waitFor(() => expect(input).toHaveValue('gpt-5.4'))
      expect(input).toHaveAttribute('aria-expanded', 'false')
      expect(dialog).toBeVisible()
    }
  )

  it('imports Flash effort IDs only in the Antigravity gateway', async () => {
    const launch = vi.spyOn(window, 'open').mockReturnValue(null)
    renderDialog(['gemini-3.8-flash'], 'gemini-3.8-flash')
    const user = userEvent.setup()
    await user.click(screen.getByRole('radio', { name: 'Antigravity' }))
    await user.click(screen.getByRole('button', { name: 'Open CC Switch' }))
    const params = new URL(String(launch.mock.calls[0]?.[0])).searchParams
    expect(params.get('model')).toBe('gemini-3.8-flash')
    expect(JSON.parse(atob(params.get('config') ?? ''))).toEqual({
      gateway: {
        defaultModel: 'gemini-3.8-flash',
        models: [
          'gemini-3.8-flash',
          'gemini-3.8-flash-low',
          'gemini-3.8-flash-high',
        ],
      },
    })
  })

  it('targets Claude Desktop with the group default and optional model mapping', async () => {
    const launch = vi.spyOn(window, 'open').mockReturnValue(null)
    renderDialog(['gpt-6.2-sol', 'other'], 'gpt-6.2-sol')
    const user = userEvent.setup()
    expect(
      screen.queryByRole('radio', { name: 'Claude Code' })
    ).not.toBeInTheDocument()
    await user.click(screen.getByRole('radio', { name: 'Codex' }))
    expect(screen.getAllByRole('combobox')).toHaveLength(1)
    expect(
      screen.getByRole('radiogroup', {
        name: 'Which AI assistant should receive this configuration?',
      })
    ).toBeVisible()
    const desktop = screen.getByRole('radio', { name: 'Claude Desktop' })
    await user.click(desktop)
    expect(desktop).toBeChecked()
    expect(
      screen.getByRole('textbox', { name: 'Configuration name in CC Switch' })
    ).toHaveValue('My Claude Desktop')
    expect(screen.getAllByRole('combobox')).toHaveLength(4)
    expect(screen.getByText(/Non-Claude models/)).toBeVisible()
    await user.click(screen.getByRole('combobox', { name: 'Sonnet Model' }))
    await user.click(await screen.findByRole('option', { name: 'other' }))
    const fill = screen.getByRole('button', {
      name: 'Fill blanks with primary model',
    })
    await user.click(fill)
    expect(fill).toBeDisabled()
    expect(screen.getByRole('combobox', { name: 'Haiku Model' })).toHaveValue(
      'gpt-6.2-sol'
    )
    expect(screen.getByRole('combobox', { name: 'Opus Model' })).toHaveValue(
      'gpt-6.2-sol'
    )
    await user.click(screen.getByRole('button', { name: 'Open CC Switch' }))
    const params = new URL(String(launch.mock.calls[0]?.[0])).searchParams
    expect(params.get('app')).toBe('claude-desktop')
    expect(params.get('model')).toBe('gpt-6.2-sol')
    expect(params.get('haikuModel')).toBe('gpt-6.2-sol')
    expect(params.get('opusModel')).toBe('gpt-6.2-sol')
    expect(params.get('sonnetModel')).toBe('other')
  })

  it('preselects the group default and preserves the user choice when data refreshes', async () => {
    const user = userEvent.setup()
    renderDialog(['gpt-5.4', 'claude-sonnet-4-6'], 'claude-sonnet-4-6')
    const input = screen.getByRole('combobox', { name: 'Primary Model' })
    expect(input).toHaveValue('claude-sonnet-4-6')
    await user.click(input)
    await user.click(await screen.findByRole('option', { name: 'gpt-5.4' }))
    await act(async () => {
      queryClient.setQueryData(['api-key-models', 17], {
        success: true,
        data: ['gpt-5.4', 'claude-sonnet-4-6'],
        default_model: 'claude-sonnet-4-6',
      })
    })
    expect(input).toHaveValue('gpt-5.4')
    await user.click(screen.getByRole('radio', { name: 'Codex' }))
    expect(input).toHaveValue('claude-sonnet-4-6')
  })

  it('requires a manual choice if the configured default is unavailable to the key', () => {
    renderDialog(['gpt-5.4'], 'removed')
    expect(
      screen.getByRole('button', { name: 'Fill blanks with primary model' })
    ).toBeDisabled()
    expect(screen.getByRole('combobox', { name: 'Primary Model' })).toHaveValue(
      ''
    )
    expect(
      screen.getByRole('button', { name: 'Open CC Switch' })
    ).toBeDisabled()
  })

  it('filters model names and supports keyboard selection and Escape without closing the dialog', async () => {
    renderDialog()
    const user = userEvent.setup()
    await user.click(screen.getByRole('radio', { name: 'Codex' }))
    const input = screen.getByRole('combobox', { name: 'Primary Model' })
    await user.click(input)
    await user.type(input, 'sonnet')

    expect(
      screen.queryByRole('option', { name: 'gpt-5.4' })
    ).not.toBeInTheDocument()
    expect(
      screen.getByRole('option', { name: 'claude-sonnet-4-6' })
    ).toBeVisible()
    await user.keyboard('{ArrowDown}{Enter}')
    await waitFor(() => expect(input).toHaveValue('claude-sonnet-4-6'))
    await user.click(input)
    await user.keyboard('{Escape}')

    expect(input).toHaveValue('claude-sonnet-4-6')
    expect(input).toHaveAttribute('aria-expanded', 'false')
    expect(screen.getByRole('dialog')).toBeVisible()
  })

  it('shows an empty result when no models are available and updates an open dropdown when models arrive', async () => {
    renderDialog([])
    const user = userEvent.setup()
    await user.click(screen.getByRole('radio', { name: 'Codex' }))
    const input = screen.getByRole('combobox', { name: 'Primary Model' })
    await user.click(screen.getByRole('button', { name: 'Primary Model' }))

    expect(await screen.findByText('No models found')).toBeVisible()
    await act(async () => {
      queryClient.setQueryData(['api-key-models', 17], {
        success: true,
        data: ['gpt-5.4'],
      })
    })
    await user.click(await screen.findByRole('option', { name: 'gpt-5.4' }))
    await waitFor(() => expect(input).toHaveValue('gpt-5.4'))
  })

  it('lets users edit the provider name without opening a model dropdown', async () => {
    renderDialog()
    const user = userEvent.setup()
    const input = screen.getByRole('textbox', {
      name: 'Configuration name in CC Switch',
    })

    await user.clear(input)
    await user.type(input, 'Development')

    expect(input).toHaveValue('Development')
    expect(screen.queryByRole('listbox')).not.toBeInTheDocument()
  })
})
