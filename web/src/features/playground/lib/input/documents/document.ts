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
export const MAX_TEXT_CHARACTERS = 20_000
export const documentExtensions = ['.pdf', '.docx', '.pptx', '.xlsx']

type DocumentErrorCode = 'limit' | 'length' | 'empty' | 'invalid'

export type DocumentResult = { text: string } | { error: DocumentErrorCode }

export class DocumentError extends Error {
  constructor(readonly code: DocumentErrorCode) {
    super(code)
  }
}

export class DocumentText {
  private length = 0
  private content = ''
  private hasText = false
  private newLine = false

  // Separate paragraphs without charging for a synthetic final newline.
  endLine() {
    this.newLine = Boolean(this.content)
  }

  append(value: string, label = false) {
    if (!value) return
    if (this.newLine) {
      this.newLine = false
      this.content += '\n'
      this.length++
    }
    for (const _character of value) {
      if (++this.length > MAX_TEXT_CHARACTERS) throw new DocumentError('length')
    }
    if (!label && value.trim()) this.hasText = true
    this.content += value
  }

  finish() {
    if (!this.hasText) throw new DocumentError('empty')
    return this.content.trim()
  }
}

export function handleDocument(extract: (file: File) => Promise<string>) {
  self.addEventListener(
    'message',
    async ({ data }: MessageEvent<File>) => {
      let result: DocumentResult
      try {
        result = { text: await extract(data) }
      } catch (error) {
        result = {
          error: error instanceof DocumentError ? error.code : 'invalid',
        }
      }
      self.postMessage(result)
    },
    { once: true }
  )
}
