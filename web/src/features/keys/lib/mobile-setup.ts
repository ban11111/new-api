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
import type { ApiKey } from '../types'

const labels = ['GPT', 'Claude', 'Gemini', '其他模型', 'Other models']
export function keyGroupChoices(groups: { label: string; value: string }[]) {
  return groups
    .filter((g) => g.value !== 'auto')
    .map(({ label, value }) => {
      const index = labels.findIndex(
        (name) => name.toLowerCase() === label.trim().toLowerCase()
      )
      return {
        value,
        group: value,
        label: labels[index] ?? label,
        order: index < 0 ? labels.length : index,
      }
    })
    .sort((a, b) => a.order - b.order)
}

export function mobileKeyIssue(key: ApiKey, now: number) {
  if (key.status === 2) return 'Disabled'
  if (
    key.status === 3 ||
    (key.expired_time !== -1 && key.expired_time <= now)
  ) {
    return 'Expired'
  }
  if (key.status === 4 || (!key.unlimited_quota && key.remain_quota <= 0)) {
    return 'Exhausted'
  }
  return key.status === 1 ? undefined : 'Disabled'
}
