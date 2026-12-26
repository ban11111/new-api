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
export const candidatePath = '/api/upstream/candidates'
export type Group = {
  ID: number
  Name: string
  Aliases: string
  Origin: string
  Identity: string
  Remark: string
  ParentID: number
  Archived: boolean
  Separate: string
}
type Target = {
  ID: number
  CandidateID: number
  Model: string
  Protocols: string
  Revision: number
  StaleMapping: boolean
  Binding: { ChannelID: number; LocalModel: string }
}
export type Attempt = {
  ID: number
  TargetID: number
  Protocol: string
  Stream: boolean
  Verdict: string
  TestedAt: number
  Revision: number
  LatencyMS: number
  Remark: string
  Reason: string
  Proof: string
  Source: string
  Verification: string
  Summary: string
  RequestID: string
}
export type Catalog = {
  groups: Group[]
  targets: Target[]
  attempts: Attempt[]
  days: number
}
export type Item = Target & {
  group: Group
  tests: Attempt[]
  latest: Attempt[]
  due: boolean
  matches: Group[]
}

export function catalogItems(data: Catalog): Item[] {
  const groups = new Map(data.groups.map((g) => [g.ID, g]))
  const related = new Map<string, Attempt[]>()
  const names = new Map<string, Set<Group>>()
  const keys = new Map<number, string>()
  for (const target of data.targets) {
    const group = groups.get(target.CandidateID)
    if (!group) continue
    const key = [group.ParentID || group.ID, target.Model].join('/')
    keys.set(target.ID, key)
    const name = [group.Origin, target.Model].join(' ')
    if (!names.has(name)) names.set(name, new Set())
    names.get(name)?.add(group)
  }
  for (const a of data.attempts) {
    const key = keys.get(a.TargetID)
    if (!key) continue
    if (!related.has(key)) related.set(key, [])
    related.get(key)?.push(a)
  }
  return data.targets.flatMap((t) => {
    const group = groups.get(t.CandidateID)
    if (!group) return []
    const tests = related.get(keys.get(t.ID) ?? '') ?? []
    const latest = new Map<string, Attempt>()
    for (const a of tests) {
      const key = a.Protocol + String(a.Stream)
      if (!latest.has(key)) latest.set(key, a)
    }
    const due = [...latest.values()].some(
      (a) =>
        t.StaleMapping ||
        Date.now() - a.TestedAt > data.days * 86400000 ||
        (a.Revision || a.TestedAt) < t.Revision
    )
    const matches = [
      ...(names.get([group.Origin, t.Model].join(' ')) ?? []),
    ].filter(
      (g) =>
        g.ID !== group.ID &&
        !g.ParentID &&
        !group.ParentID &&
        !group.Separate?.split(',').includes(String(g.ID)) &&
        (!g.Identity.startsWith('id:') || !group.Identity.startsWith('id:'))
    )
    return { ...t, group, tests, latest: [...latest.values()], due, matches }
  })
}
