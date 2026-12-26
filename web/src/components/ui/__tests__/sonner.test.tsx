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
import { toast } from 'sonner'
import { expect, test } from 'vitest'

import { Toaster } from '../sonner'

test('top toasts keep the close button below the safe area at both breakpoints', async () => {
  render(<Toaster position='top-center' closeButton />)
  const id = toast('Saved')
  try {
    const title = await screen.findByText('Saved')
    const stack = title.closest<HTMLElement>('[data-sonner-toaster]')
    expect(stack).not.toBeNull()
    for (const [property, gap] of [
      ['--mobile-offset-top', '16px'],
      ['--offset-top', '24px'],
    ] as const) {
      const value = stack?.style.getPropertyValue(property)
      expect(value).toContain('env(safe-area-inset-top')
      expect(value).toContain(`+ ${gap}`)
    }
  } finally {
    toast.dismiss(id)
  }
})
