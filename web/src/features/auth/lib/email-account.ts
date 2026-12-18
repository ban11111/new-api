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
import { z } from 'zod'

import { countPasswordCharacters } from '@/lib/password-policy'

export const emailAccountSchema = z.object({
  email: z
    .string()
    .trim()
    .email('Please enter a valid email address')
    .max(50, 'Please enter a valid email address'),
  code: z.string().regex(/^\d{8}$/, 'Enter the 8-digit code.'),
  password: z.string().refine((value) => {
    const length = countPasswordCharacters(value)
    return length >= 15 && length <= 128 && !!value.trim()
  }, 'Use 15 to 128 characters.'),
  second_factor: z.string(),
})
export const managedAccountSchema = emailAccountSchema.extend({
  code: z.string().length(0),
})
