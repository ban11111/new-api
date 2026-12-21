import { expect, test } from 'vitest'

import { catalogItems, type Catalog } from '../candidate-catalog'

test('keeps pool evidence separate until confirmed and evaluates retest age per mode', () => {
  const now = Date.now()
  const groups = ['Promo', 'Cache'].map((Name, i) => ({
    ID: i + 1,
    Name,
    Aliases: '',
    Origin: 'https://example.org',
    Identity: 'name:' + Name,
    Remark: '',
    ParentID: 0,
    Archived: false,
    Separate: '',
  }))
  const targets = groups.map((g) => ({
    ID: g.ID,
    CandidateID: g.ID,
    Model: 'sol',
    Protocols: '',
    Revision: 0,
    StaleMapping: false,
    Binding: { ChannelID: 0, LocalModel: '' },
  }))
  const pass = {
    ID: 1,
    TargetID: 1,
    Protocol: 'chat',
    Stream: false,
    Verdict: 'pass',
    TestedAt: now,
    Revision: 0,
    LatencyMS: 80,
    Remark: '',
    Reason: '',
    Proof: 'exclusive',
    Source: 'direct',
    Verification: '',
    Summary: '',
    RequestID: 'first',
  }
  const data: Catalog = { groups, targets, days: 30, attempts: [pass] }
  const [first, second] = catalogItems(data)
  expect(first.due).toBe(false)
  expect(second.tests).toEqual([])
  expect(second.matches).toEqual([groups[0]])
  data.attempts.push({
    ...pass,
    ID: 2,
    Stream: true,
    TestedAt: now - 31 * 86400000,
    RequestID: 'stream',
  })
  expect(catalogItems(data)[0].due).toBe(true)
  data.days = 60
  expect(catalogItems(data)[0].due).toBe(false)
  groups[1].ParentID = 1
  targets[1].Revision = now + 1000
  const linked = catalogItems(data)[1]
  expect(linked.tests).toEqual(data.attempts)
  expect(linked.matches).toEqual([])
  expect(linked.due).toBe(true)
})
