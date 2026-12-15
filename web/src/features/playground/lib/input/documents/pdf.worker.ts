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
// Load PDF.js's message handler here so it uses this disposable worker.
import 'pdfjs-dist/build/pdf.worker.mjs'
import { getDocument } from 'pdfjs-dist'

import { DocumentError, DocumentText, handleDocument } from './document'

handleDocument(async (file) => {
  const task = getDocument({
    data: new Uint8Array(await file.arrayBuffer()),
    disableFontFace: true,
    useWorkerFetch: false,
    useSystemFonts: false,
    useWasm: false,
    stopAtErrors: true,
    verbosity: 0,
  })
  const pdf = await task.promise
  if (pdf.numPages > 100) throw new DocumentError('limit')
  const { info } = await pdf.getMetadata()
  if ('EncryptFilterName' in info && info.EncryptFilterName) {
    throw new DocumentError('invalid')
  }
  const text = new DocumentText()
  for (let number = 1; number <= pdf.numPages; number++) {
    const page = await pdf.getPage(number)
    text.endLine()
    text.append(`[Page ${number}]`, true)
    text.endLine()
    const reader = page.streamTextContent().getReader()
    while (true) {
      const { value, done } = await reader.read()
      if (done) break
      for (const item of value.items) {
        if (!('str' in item)) continue
        text.append(item.str)
        if (item.hasEOL) text.endLine()
      }
    }
    page.cleanup()
  }
  return text.finish()
})
