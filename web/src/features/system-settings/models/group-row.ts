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
import type { GroupSettingsChange, GroupSettingsRow } from '../api'
import type { SystemOption } from '../types'
import { safeJsonParse } from '../utils/json-parser'

export const groupRowFields = {
  GroupRatio: 'ratio',
  TopupGroupRatio: 'topup_ratio',
  UserUsableGroups: 'description',
  GroupDisplayNames: 'display_name',
  GroupColors: 'color',
  GroupDefaultModels: 'default_model',
} as const

type RowField = keyof typeof groupRowFields
type RowSettings = Partial<Record<RowField, string>>

export function conflictingGroupLabels(
  ids: Iterable<string>,
  labels: ReadonlyMap<string, string>
): Set<string> {
  const reserved = new Set(['auto', 'default', ...ids, ...labels.keys()])
  const seen = new Set<string>()
  const conflicts = new Set<string>()
  for (const [id, label] of labels) {
    if (seen.has(label) || (id !== label && reserved.has(label))) {
      conflicts.add(label)
    }
    seen.add(label)
  }
  return conflicts
}

export function savedGroupRows(
  values: RowSettings
): Map<string, GroupSettingsRow> {
  const rows = new Map<string, GroupSettingsRow>()
  for (const key of Object.keys(groupRowFields) as RowField[]) {
    const entries = safeJsonParse<Record<string, string | number>>(
      values[key] ?? '{}',
      { fallback: {}, silent: true }
    )
    for (const [name, value] of Object.entries(entries ?? {})) {
      const row = rows.get(name) ?? {
        name,
        display_name: null,
        ratio: null,
        topup_ratio: null,
        description: null,
        color: null,
        default_model: null,
      }
      const field = groupRowFields[key]
      if (field === 'ratio' || field === 'topup_ratio') {
        if (typeof value === 'number') row[field] = value
      } else if (typeof value === 'string') {
        row[field] = value
      }
      rows.set(name, row)
    }
  }
  return rows
}

// Apply the committed row even if the next options refresh is unavailable.
export function applySavedGroup(
  options: SystemOption[],
  { before, after }: GroupSettingsChange
): SystemOption[] {
  const result = new Map(options.map((option) => [option.key, option]))
  for (const field of Object.keys(groupRowFields) as RowField[]) {
    let key: string = field
    if (field === 'GroupDisplayNames') key = 'group_ratio_setting.display_names'
    if (field === 'GroupColors') key = 'group_ratio_setting.group_colors'
    if (field === 'GroupDefaultModels') {
      key = 'group_ratio_setting.default_models'
    }
    const entry = result.get(key)
    const values = new Map(
      Object.entries(JSON.parse(entry?.value || '{}') ?? {})
    )
    if (before && before.name !== after.name) values.delete(before.name)
    const value = after[groupRowFields[field]]
    if (value === null) values.delete(after.name)
    else values.set(after.name, value)
    if (entry || values.size) {
      result.set(key, {
        key,
        value: JSON.stringify(Object.fromEntries(values)),
      })
    }
  }
  return [...result.values()]
}

// The settings endpoint returns complete maps. Reapply only unsaved entries
// when a row save refreshes their baseline, retaining independent group drafts.
export function mergeGroupMapDraft(
  previous: string,
  draft: string,
  incoming: string
): string {
  try {
    const old = JSON.parse(previous || '{}') ?? {}
    const local = JSON.parse(draft || '{}') ?? {}
    const updated = new Map(Object.entries(JSON.parse(incoming || '{}') ?? {}))
    for (const name of new Set([...Object.keys(old), ...Object.keys(local)])) {
      if (
        Object.hasOwn(old, name) === Object.hasOwn(local, name) &&
        old[name] === local[name]
      ) {
        continue
      }
      if (Object.hasOwn(local, name)) updated.set(name, local[name])
      else updated.delete(name)
    }
    return JSON.stringify(Object.fromEntries(updated), null, 2)
  } catch {
    return draft
  }
}
