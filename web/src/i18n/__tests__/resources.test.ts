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
import { expect, test } from 'vitest'

import { resources } from '../config'

const englishKeys = Object.keys(resources.en.translation).sort()

for (const [locale, { translation }] of Object.entries(resources)) {
  test(`${locale} provides exactly the English translation keys`, () => {
    expect(Object.keys(translation).sort()).toEqual(englishKeys)
  })

  test(`${locale} translation values are flat strings`, () => {
    const invalid = Object.entries(translation).filter(
      ([, value]) => typeof value !== 'string'
    )
    expect(invalid).toEqual([])
  })
}

function placeholders(value: string) {
  return (value.match(/{{[^{}]+}}/g) ?? []).sort()
}

test('translations preserve the English interpolation variables', () => {
  for (const [key, source] of Object.entries(resources.en.translation)) {
    const expected = placeholders(source)
    for (const [locale, { translation }] of Object.entries(resources)) {
      const value = translation[key as keyof typeof translation]
      if (!expected.length && !value?.includes('{{')) continue
      expect
        .soft(placeholders(value ?? ''), `${locale}: ${key}`)
        .toEqual(expected)
    }
  }
})
