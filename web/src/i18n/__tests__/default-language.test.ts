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
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'

import i18next from 'i18next'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

const html = readFileSync(
  resolve(import.meta.dirname, '../../../index.html'),
  'utf8'
)
const defaultLang = new DOMParser().parseFromString(html, 'text/html')
  .documentElement.lang
const originalLang = document.documentElement.lang

beforeEach(() => {
  vi.resetModules()
  // The shared test setup explicitly selects English, bypassing detection.
  delete i18next.options.lng
  localStorage.removeItem('i18nextLng')
  document.documentElement.lang = defaultLang
  vi.spyOn(navigator, 'languages', 'get').mockReturnValue(['fr-FR'])
  vi.spyOn(navigator, 'language', 'get').mockReturnValue('fr-FR')
})

afterEach(() => {
  i18next.off('languageChanged')
  localStorage.removeItem('i18nextLng')
  document.documentElement.lang = originalLang
  vi.restoreAllMocks()
})

test.each([null, 'unknown'])(
  'starts in Simplified Chinese when the saved language is %s, regardless of browser language',
  async (saved) => {
    if (saved) localStorage.setItem('i18nextLng', saved)
    const { default: i18n } = await import('../config')
    expect(i18n.resolvedLanguage).toBe('zhCN')
    expect(document.documentElement.lang).toBe('zh-CN')
  }
)

test.each([
  ['zhCN', 'zh-CN'],
  ['zhTW', 'zh-TW'],
  ['en', 'en'],
  ['fr', 'fr'],
  ['ja', 'ja'],
  ['ru', 'ru'],
  ['vi', 'vi'],
])(
  'restores %s and updates the page language after switching',
  async (code, tag) => {
    localStorage.setItem('i18nextLng', code)
    const { default: i18n } = await import('../config')
    expect(i18n.resolvedLanguage).toBe(code)
    expect(document.documentElement.lang).toBe(tag)

    await i18n.changeLanguage('zhTW')
    expect(document.documentElement.lang).toBe('zh-TW')
    expect(localStorage.getItem('i18nextLng')).toBe('zhTW')
  }
)
