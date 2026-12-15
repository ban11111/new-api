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
import {
  BlobReader,
  ZipReader,
  type FileEntry,
} from '@zip.js/zip.js/index-native.js'
import { SaxesParser, type SaxesTagNS } from 'saxes'

import { DocumentError, DocumentText } from './document'

const MAX_INFLATED = 32 * 1024 * 1024

type XmlHandlers = {
  open?: (tag: SaxesTagNS) => void
  close?: (tag: SaxesTagNS) => void
  text?: (text: string) => void
}

type ReadPart = (path: string, handlers: XmlHandlers) => Promise<void>

export async function extractOffice(file: File) {
  const reader = new ZipReader(new BlobReader(file), { useWebWorkers: false })
  const parts = new Map<string, FileEntry>()
  let count = 0
  let declared = 0
  let inflated = 0
  try {
    for await (const entry of reader.getEntriesGenerator()) {
      declared += entry.uncompressedSize
      if (++count > 2000 || declared > MAX_INFLATED) {
        throw new DocumentError('limit')
      }
      if (entry.directory) continue
      if (
        entry.encrypted ||
        parts.has(entry.filename) ||
        /vbaProject\.bin$/i.test(entry.filename)
      ) {
        throw new DocumentError('invalid')
      }
      parts.set(entry.filename, entry)
    }

    const read: ReadPart = async (path, handlers) => {
      const entry = parts.get(path)
      if (!entry) throw new DocumentError('invalid')
      // Never resolve entities or fetch relationships outside this archive.
      const parser = new SaxesParser({ xmlns: true })
      parser.on('doctype', () => {
        throw new DocumentError('invalid')
      })
      if (handlers.open) parser.on('opentag', handlers.open)
      if (handlers.close) parser.on('closetag', handlers.close)
      if (handlers.text) {
        parser.on('text', handlers.text)
        parser.on('cdata', handlers.text)
      }
      const decoder = new TextDecoder('utf-8', { fatal: true })
      await entry.getData(
        new WritableStream<Uint8Array>({
          write(chunk) {
            inflated += chunk.byteLength
            if (inflated > MAX_INFLATED) throw new DocumentError('limit')
            parser.write(decoder.decode(chunk, { stream: true }))
          },
        }),
        { checkSignature: true }
      )
      parser.write(decoder.decode()).close()
    }

    const output = new DocumentText()
    const name = file.name.toLowerCase()
    if (name.endsWith('.docx')) {
      await readParagraphs(read, 'word/document.xml', output)
    } else if (name.endsWith('.pptx')) {
      const slides = await orderedParts(read, 'ppt', 'presentation.xml')
      for (const [index, slide] of slides.entries()) {
        output.append(`[Slide ${index + 1}]\n`, true)
        await readParagraphs(read, slide.path, output)
      }
    } else {
      await readWorkbook(read, parts.has('xl/sharedStrings.xml'), output)
    }
    return output.finish()
  } finally {
    await reader.close()
  }
}

async function readParagraphs(
  read: ReadPart,
  path: string,
  output: DocumentText
) {
  let inText = false
  await read(path, {
    open({ local }) {
      inText = local === 't'
      if (local === 'tab') output.append('\t')
      if (local === 'br') output.endLine()
    },
    text(value) {
      if (inText) output.append(value)
    },
    close({ local }) {
      inText = false
      if (local === 'p') output.endLine()
    },
  })
}

// Presentation and workbook order can differ from filenames and ZIP order.
async function orderedParts(
  read: ReadPart,
  folder: 'xl' | 'ppt',
  manifest: string
) {
  const paths = new Map<string, string>()
  const items: { name: string; path: string }[] = []
  await read(`${folder}/_rels/${manifest}.rels`, {
    open({ local, attributes }) {
      if (
        local !== 'Relationship' ||
        attributes.TargetMode?.value === 'External'
      ) {
        return
      }
      const target = attributes.Target.value
      paths.set(
        attributes.Id.value,
        target.startsWith('/') ? target.slice(1) : `${folder}/${target}`
      )
    },
  })
  await read(`${folder}/${manifest}`, {
    open({ local, attributes }) {
      if (local !== (folder === 'xl' ? 'sheet' : 'sldId')) return
      const id = Object.values(attributes).find(
        (attr) => attr.local === 'id' && attr.prefix
      )
      const path = id && paths.get(id.value)
      if (!path || !path.startsWith(`${folder}/`)) {
        throw new DocumentError('invalid')
      }
      if (items.length >= 2000) throw new DocumentError('limit')
      items.push({ name: attributes.name?.value ?? '', path })
    },
  })
  return items
}

async function readWorkbook(
  read: ReadPart,
  hasStrings: boolean,
  output: DocumentText
) {
  const sheets = await orderedParts(read, 'xl', 'workbook.xml')
  const strings: string[] = []
  let field = ''
  let value = ''
  if (hasStrings) {
    await read('xl/sharedStrings.xml', {
      open({ local }) {
        field = local
      },
      text(text) {
        if (field === 't') value += text
      },
      close({ local }) {
        field = ''
        if (local === 'si') {
          strings.push(value)
          value = ''
        }
      },
    })
  }
  for (const sheet of sheets) {
    output.append(`[${sheet.name}]\n`, true)
    let type = ''
    let address = ''
    let formula = ''
    await read(sheet.path, {
      open({ local, attributes }) {
        field = local
        if (local === 'c') {
          formula = ''
          type = attributes.t?.value ?? ''
          address = attributes.r?.value ?? ''
          value = ''
        }
      },
      text(text) {
        if (field === 'f') formula += text
        if (field === 'v' || (type === 'inlineStr' && field === 't')) {
          value += text
        }
      },
      close({ local }) {
        field = ''
        if (local !== 'c' || (!value && !formula)) return
        // Some writers omit the cached result. Treat formulas as plain text.
        let cell = value || `=${formula}`
        if (value && type === 's') cell = strings[Number(value)]
        if (cell === undefined) throw new DocumentError('invalid')
        if (address) output.append(`${address} `, true)
        output.append(cell)
        output.endLine()
      },
    })
  }
}
