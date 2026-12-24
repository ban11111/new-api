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
import { expect, it } from 'vitest'

import { apiKeySchema } from '../../types'
import { mobileKeyIssue, keyGroupChoices } from '../mobile-setup'

const key = apiKeySchema.parse({
  id: 1,
  name: 'phone',
  key: 'masked',
  status: 1,
  remain_quota: 1,
  used_quota: 0,
  unlimited_quota: false,
  expired_time: -1,
  created_time: 1,
  accessed_time: 1,
  model_limits_enabled: false,
})
it.each([
  [{ status: 2 }, 'Disabled'],
  [{ expired_time: 100 }, 'Expired'],
  [{ status: 3 }, 'Expired'],
  [{ remain_quota: 0 }, 'Exhausted'],
  [{ status: 4 }, 'Exhausted'],
  [{ remain_quota: 0, unlimited_quota: true }, undefined],
  [{ expired_time: 101 }, undefined],
] as const)('checks usability at selection time %j', (overrides, reason) => {
  expect(mobileKeyIssue({ ...key, ...overrides }, 100)).toBe(reason)
})
it('keeps the server ids and defaults to GPT when offered', () => {
  expect(
    keyGroupChoices([
      { label: 'auto', value: 'auto' },
      { label: 'claude', value: 'c' },
      { label: 'gpt', value: 'default' },
    ]).map((g) => [g.label, g.value])
  ).toEqual([
    ['GPT', 'default'],
    ['Claude', 'c'],
  ])
})
