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
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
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
import { afterEach, expect, it, vi } from 'vitest'

import { saveAffiliateCode } from '@/features/auth/lib/storage'
import { alternateRoute } from '@/lib/site-route'

import { RouteSwitcher } from '../route-switcher'

const origin = 'https://www.starlace-ai.com'
afterEach(() => {
  vi.unstubAllGlobals()
  localStorage.clear()
})
it('preserves the original invitation on both routes without carrying credentials or other parameters', () => {
  const at = Date.now() - 10000
  saveAffiliateCode('Partner_12', at)
  const url = alternateRoute({
    origin,
    pathname: '/pricing',
    search: '?code=secret&state=secret',
  })
  expect(url).toBe(
    `https://starlace-ai.com/pricing?aff=Partner_12&aff_at=${at}`
  )
  localStorage.clear()
  expect(alternateRoute(new URL(url ?? ''))).toBe(
    `${origin}/pricing?aff=Partner_12&aff_at=${at}`
  )
})
it('restricts route changes to production and drops callback paths', () => {
  expect(alternateRoute(new URL(`${origin}.example.org`))).toBeUndefined()
  expect(alternateRoute(new URL(`${origin}/oauth/private?token=secret`))).toBe(
    'https://starlace-ai.com/'
  )
})
it('opens by keyboard, marks the current route and navigates to the alternative', async () => {
  const assign = vi.fn()
  vi.stubGlobal('location', {
    origin,
    pathname: '/sign-up',
    search: '',
    assign,
  })
  const user = userEvent.setup()
  render(<RouteSwitcher />)
  const trigger = screen.getByRole('button', {
    name: /Switch route.*China optimized/,
  })
  expect(trigger).toHaveTextContent('China optimized')
  trigger.focus()
  await user.keyboard('{Enter}')
  expect(trigger).toHaveAttribute('aria-expanded', 'true')
  expect(
    await screen.findByRole('menuitem', { name: /China optimized/ })
  ).toHaveAttribute('aria-disabled', 'true')
  expect(screen.getByText('www.starlace-ai.com')).toBeVisible()
  expect(
    screen.getByText('Switching routes may require signing in again.')
  ).toBeVisible()
  await user.click(
    screen.getByRole('menuitem', { name: /International route/ })
  )
  expect(assign).toHaveBeenCalledWith('https://starlace-ai.com/sign-up')
})

it('identifies the international route before opening the menu', () => {
  vi.stubGlobal('location', { origin: 'https://starlace-ai.com' })
  render(<RouteSwitcher />)
  expect(
    screen.getByRole('button', { name: /Switch route.*International route/ })
  ).toHaveTextContent('International route')
  expect(screen.queryByRole('menu')).toBeNull()
})
