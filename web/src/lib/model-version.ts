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
const names = new Intl.Collator('en', { numeric: true, sensitivity: 'base' })

// The catalog and key allowlists share IDs, but have no common release timestamps.
// Compare generations within a family only. Skip parameter counts (e.g. 120b).
function versionKey(id: string) {
  const name = id.trim().toLowerCase().split('/').pop() ?? ''
  const family = name.split('-')[0].replace(/\d+(?:\.\d+)*$/, '')
  const snapshot = name.match(/-(\d{4}-\d{2}-\d{2}|\d{8}|\d{4})$/)
  const base = snapshot ? name.slice(0, -snapshot[0].length) : name
  // Claude uses hyphenated generations such as opus-5-5 and sonnet-4-6.
  const version =
    family === 'claude'
      ? base.match(/(?:^|-)(\d{1,3})(?:[.-](\d{1,3}))?(?=-|$)/)
      : base.match(/(?:^[a-z]+|-|^)[vk]?(\d{1,3})(?:\.(\d+))?(?=-|$|o(?:-|$))/)
  return {
    family,
    major: Number(version?.[1] ?? -1),
    minor: Number(version?.[2] ?? 0),
    base,
    snapshot: snapshot?.[1].replaceAll('-', '') ?? '',
  }
}

export function compareModelVersions(left: string, right: string): number {
  const a = versionKey(left)
  const b = versionKey(right)
  return (
    Number(a.major < 0) - Number(b.major < 0) ||
    names.compare(a.family, b.family) ||
    b.major - a.major ||
    b.minor - a.minor ||
    names.compare(a.base, b.base) ||
    Number(Boolean(a.snapshot)) - Number(Boolean(b.snapshot)) ||
    names.compare(b.snapshot, a.snapshot) ||
    names.compare(left, right)
  )
}
