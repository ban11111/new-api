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
import {
  createRootRoute,
  createRoute,
  createRouter,
  createMemoryHistory,
  RouterProvider,
  Outlet,
} from '@tanstack/react-router'
import { screen, render, cleanup, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { STATUS_QUERY_KEY } from '@/lib/status-query'
import { useAuthStore } from '@/stores/auth-store'

import type { HostedForm } from '../../api'
import { UserAuthForm } from '../../sign-in/components/user-auth-form'
import { SignUp } from '../../sign-up'
import type { SystemStatus } from '../../types'
import { EmailAccountForm } from '../email-account-form'

function renderEmailForm(
  intent: 'register' | 'reset' | 'login',
  hosted?: HostedForm,
  options: SystemStatus = {},
  signupLink?: string
) {
  vi.spyOn(window, 'scrollTo').mockImplementation(() => {})
  useAuthStore.getState().auth.reset('complete')
  const status = {
    register_enabled: true,
    email_auth_enabled: true,
    ...options,
  }
  const client = new QueryClient()
  client.setQueryData(STATUS_QUERY_KEY, status)
  const root = createRootRoute({ component: Outlet })
  const routes = [
    createRoute({
      getParentRoute: () => root,
      path: '/',
      component: () =>
        intent === 'login' ? (
          <UserAuthForm />
        ) : (
          <EmailAccountForm intent={intent} status={status} hosted={hosted} />
        ),
    }),
    createRoute({
      getParentRoute: () => root,
      path: '/sign-up',
      component: signupLink ? SignUp : () => <div>Registration page</div>,
    }),
    createRoute({
      getParentRoute: () => root,
      path: '/sign-in',
      component: () => <div>Sign-in page</div>,
    }),
  ]
  const router = createRouter({
    routeTree: root.addChildren(routes),
    history: createMemoryHistory({ initialEntries: [signupLink ?? '/'] }),
  })
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
  return userEvent.setup()
}

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  useAuthStore.getState().auth.reset('idle')
})

it.each(['login', 'register'] as const)(
  'keeps quick sign-in active on %s and waits for explicit consent before starting OAuth',
  async (intent) => {
    const post = vi
      .spyOn(api, 'post')
      .mockResolvedValue({ data: { success: false } })
    const user = renderEmailForm(intent, undefined, {
      privacy_policy_enabled: true,
      oidc_enabled: true,
      oidc_client_id: 'google-test',
      oidc_authorization_endpoint:
        'https://accounts.google.com/o/oauth2/v2/auth',
      oidc_display_name: 'Google',
      github_oauth: true,
      github_client_id: 'github-test',
      microsoft_oauth: true,
      telegram_login_oauth: true,
    })
    const google = await screen.findByRole('button', {
      name: 'Sign in with Google',
    })
    const microsoft = screen.getByRole('button', {
      name: 'Sign in with Microsoft',
    })
    const quick = screen.getByRole('group', { name: 'Quick sign-in' })
    expect(quick.textContent).toContain('Microsoft')
    if (intent === 'login') {
      expect(quick.previousElementSibling).toBe(
        screen.getByRole('button', { name: 'Sign in' })
      )
      expect(quick.nextElementSibling).toBe(
        screen.getByRole('button', { name: 'Create a new account' })
      )
    }
    const github = screen.getByRole('button', { name: 'Sign in with GitHub' })
    const checkbox = screen.getByRole('checkbox')
    expect(screen.queryByRole('alert')).toBeNull()
    const telegram = screen.getByRole('button', {
      name: 'Sign in with Telegram',
    })
    for (const button of [google, github, microsoft, telegram]) {
      expect(button.hasAttribute('disabled')).toBe(false)
      await user.click(button)
      expect(screen.getByRole('alert').textContent).toContain(
        'Check the box to accept the Privacy Policy'
      )
      expect(document.activeElement).toBe(checkbox)
      expect(checkbox.getAttribute('aria-checked')).toBe('false')
      expect(post).not.toHaveBeenCalled()
    }
    await user.keyboard(' ')
    expect(checkbox.getAttribute('aria-checked')).toBe('true')
    expect(screen.queryByRole('alert')).toBeNull()
    expect(post).not.toHaveBeenCalled()
    await user.click(intent === 'login' ? google : github)
    await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
    expect(post.mock.calls[0][0]).toBe('/api/user/auth/logout')
  }
)

it('opens registration after the login action without submitting credentials', async () => {
  const post = vi.spyOn(api, 'post')
  const user = renderEmailForm('login')
  const login = await screen.findByRole('button', { name: 'Sign in' })
  const signup = screen.getByRole('button', { name: 'Create a new account' })
  expect(
    login.compareDocumentPosition(signup) & Node.DOCUMENT_POSITION_FOLLOWING
  ).toBeTruthy()
  await user.click(signup)
  expect(await screen.findByText('Registration page')).toBeVisible()
  expect(post).not.toHaveBeenCalled()
})
it.each([{ register_enabled: false }, { self_use_mode_enabled: true }])(
  'hides signup on restricted login pages %j',
  async (options) => {
    renderEmailForm('login', undefined, options)
    await screen.findByRole('button', { name: 'Sign in' })
    expect(screen.queryByText('Create a new account')).not.toBeInTheDocument()
  }
)
it('prompts for consent before validating the password form', async () => {
  const post = vi.spyOn(api, 'post')
  const user = renderEmailForm('login', undefined, {
    privacy_policy_enabled: true,
  })
  await user.click(await screen.findByRole('button', { name: 'Sign in' }))
  expect(screen.getByRole('alert').textContent).toContain('Privacy Policy')
  expect(document.activeElement).toBe(screen.getByRole('checkbox'))
  expect(post).not.toHaveBeenCalled()
})

it('shows the verified offer before signup actions and clears it for the verification step', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: { valid: true, first_bonus_fen: 1000 } },
  })
  vi.spyOn(api, 'post').mockResolvedValue({ data: { success: true } })
  const user = renderEmailForm('register', undefined, {}, '/sign-up?aff=friend')
  try {
    const offer = await screen.findByText(/¥100.*¥10/)
    const email = screen.getByLabelText('Email address')
    expect(
      offer.compareDocumentPosition(email) & Node.DOCUMENT_POSITION_FOLLOWING
    ).toBeTruthy()
    await user.type(email, 'demo@example.org')
    await user.click(screen.getByRole('button', { name: 'Send code' }))
    await screen.findByLabelText('Verification code')
    expect(screen.queryByText(/¥100.*¥10/)).toBeNull()
  } finally {
    localStorage.removeItem('aff')
    localStorage.removeItem('aff_saved_at')
  }
})

it('requests one registration code and requires a password before creating an account', async () => {
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValueOnce({ data: { success: true } })
    .mockResolvedValueOnce({
      data: { success: false, message: 'Please try again later.' },
    })
  const user = renderEmailForm('register')
  await user.type(
    await screen.findByLabelText('Email address'),
    'person@example.org'
  )
  await user.dblClick(screen.getByRole('button', { name: 'Send code' }))
  const code = await screen.findByLabelText('Verification code')
  expect(post).toHaveBeenCalledTimes(1)
  expect(post).toHaveBeenCalledWith(
    '/api/user/email/register/code',
    { email: 'person@example.org', agreed: false },
    expect.anything()
  )
  expect(screen.queryByLabelText('Username')).toBeNull()
  expect(screen.queryByText('Skip')).toBeNull()
  await user.type(code, '12345678')
  const submit = screen.getByRole('button', { name: 'Create account' })
  await user.click(submit)
  const password = screen.getByLabelText('New password')
  await waitFor(() =>
    expect(password.getAttribute('aria-invalid')).toBe('true')
  )
  expect(post).toHaveBeenCalledTimes(1)
  await user.type(password, 'NineChars')
  await user.click(submit)
  expect(post).toHaveBeenCalledTimes(1)
  expect(screen.getByText('Use 10 to 128 characters.')).toBeVisible()
  await user.type(password, '7')
  await user.click(submit)
  await screen.findByRole('alert')
  expect(post).toHaveBeenCalledTimes(2)
  expect(post.mock.calls[1][0]).toBe('/api/user/email/register/confirm')
  expect(post.mock.calls[1][1]).not.toHaveProperty('username')
})

it.each(['register', 'reset'] as const)(
  'keeps the email step available when no code can be sent for %s',
  async (intent) => {
    const message =
      'We can’t send a verification code right now. Please try again later.'
    vi.spyOn(api, 'post')
      .mockResolvedValueOnce({ data: { success: false, message_key: message } })
      .mockResolvedValueOnce({ data: { success: true } })
    const user = renderEmailForm(intent)
    const email = await screen.findByLabelText('Email address')
    await user.type(email, 'person@example.org')
    const send = screen.getByRole('button', { name: 'Send code' })
    await user.click(send)
    expect(await screen.findByRole('alert')).toHaveTextContent(message)
    expect(email).toHaveValue('person@example.org')
    expect(screen.queryByLabelText('Verification code')).not.toBeInTheDocument()
    expect(send).toBeEnabled()
    await user.click(send)
    expect(await screen.findByLabelText('Verification code')).toBeVisible()
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  }
)

it('keeps a required recovery factor and ends at password login without a session', async () => {
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValueOnce({ data: { success: true } })
    .mockResolvedValueOnce({
      data: { success: false, code: 'RECOVERY_FACTOR_REQUIRED' },
    })
    .mockResolvedValueOnce({ data: { success: true } })
  const user = renderEmailForm('reset')
  await user.type(
    await screen.findByLabelText('Email address'),
    'person@example.org'
  )
  await user.click(screen.getByRole('button', { name: 'Send code' }))
  await user.type(await screen.findByLabelText('Verification code'), '12345678')
  await user.type(screen.getByLabelText('New password'), 'Maple9Hill')
  await user.click(screen.getByRole('button', { name: 'Reset password' }))
  await user.type(
    await screen.findByLabelText(
      'Enter your authenticator code or a backup code'
    ),
    '654321'
  )
  await user.click(screen.getByRole('button', { name: 'Reset password' }))
  await screen.findByText('Sign-in page')
  expect(post).toHaveBeenLastCalledWith(
    '/api/user/email/reset/confirm',
    expect.objectContaining({ second_factor: '654321', code: '12345678' }),
    expect.anything()
  )
  expect(useAuthStore.getState().auth.user).toBeNull()
})
const managed: HostedForm = {
  action: 'signup',
  provider: 'oidc',
  managed: true,
  email: 'user@gmail.com',
  registration: 'test-form',
}

it('offers password setup or explicit skip for a trusted Google email without sending a code', async () => {
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: false, message: 'OAuth failed' } })
  const user = renderEmailForm('register', managed)
  await user.click(await screen.findByRole('button', { name: 'Continue' }))
  expect(screen.queryByLabelText('Verification code')).toBeNull()
  expect(await screen.findByLabelText('New password')).toBeTruthy()
  expect(post).not.toHaveBeenCalled()
  await user.click(
    screen.getByRole('button', { name: 'Skip password for now' })
  )
  await screen.findByRole('alert')
  expect(post).toHaveBeenCalledWith(
    '/api/oauth/oidc/complete',
    expect.objectContaining({
      password: '',
      skip_password: true,
      email: managed.email,
      registration: managed.registration,
    }),
    expect.anything()
  )
})

it.each(['oidc', 'github', 'microsoft', 'telegram-login'] as const)(
  'requires a mailbox challenge for an edited %s address even when skipping password',
  async (provider) => {
    const post = vi
      .spyOn(api, 'post')
      .mockResolvedValueOnce({ data: { success: true } })
      .mockResolvedValue({ data: { success: false, message: 'OAuth failed' } })
    const user = renderEmailForm('register', {
      ...managed,
      provider,
      managed: provider === 'oidc',
    })
    const email = await screen.findByLabelText('Email address')
    await user.clear(email)
    await user.type(email, 'alternate@example.org')
    await user.click(screen.getByRole('button', { name: 'Send code' }))
    const code = await screen.findByLabelText('Verification code')
    const skip = screen.getByRole('button', { name: 'Skip password for now' })
    await user.click(skip)
    await waitFor(() => expect(code.getAttribute('aria-invalid')).toBe('true'))
    expect(post).toHaveBeenCalledTimes(1)
    await user.type(code, '12345678')
    await user.click(skip)
    await screen.findByRole('alert')
    expect(post).toHaveBeenLastCalledWith(
      `/api/oauth/${provider}/complete`,
      expect.objectContaining({
        email: 'alternate@example.org',
        code: '12345678',
        skip_password: true,
      }),
      expect.anything()
    )
  }
)

it('can start Microsoft alone and recovers when the hosted authorization URL is missing', async () => {
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValueOnce({ data: { success: true } })
    .mockResolvedValueOnce({
      data: { success: true, data: { flow_token: 'v4.test' } },
    })
  const open = vi.spyOn(window, 'open').mockReturnValue(null)
  const user = renderEmailForm('login', undefined, { microsoft_oauth: true })
  const button = await screen.findByRole('button', {
    name: 'Sign in with Microsoft',
  })
  expect(
    screen.queryByRole('button', { name: 'Sign in with Google' })
  ).toBeNull()
  button.focus()
  await user.keyboard('{Enter}')
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/oauth/state',
      expect.objectContaining({ provider: 'microsoft', intent: 'login' }),
      expect.anything()
    )
  )
  await waitFor(() => expect(button.hasAttribute('disabled')).toBe(false))
  expect(open).not.toHaveBeenCalled()
})

it('only starts the email-verified Telegram flow through the server URL', async () => {
  const url = 'https://oauth.telegram.org/auth?state=v4.test'
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValueOnce({ data: { success: true } })
    .mockResolvedValueOnce({
      data: {
        success: true,
        data: { flow_token: 'v4.test', authorization_url: url },
      },
    })
  const open = vi.spyOn(window, 'open').mockReturnValue(null)
  const user = renderEmailForm('login', undefined, {
    telegram_login_oauth: true,
  })
  await user.click(
    await screen.findByRole('button', { name: 'Sign in with Telegram' })
  )
  await waitFor(() => expect(open).toHaveBeenCalledWith(url, '_self'))
  expect(post).toHaveBeenCalledWith(
    '/api/oauth/state',
    expect.objectContaining({ provider: 'telegram-login', intent: 'login' }),
    expect.anything()
  )
})
