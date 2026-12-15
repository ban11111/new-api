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
  BlobWriter,
  TextReader,
  ZipWriter,
} from '@zip.js/zip.js/index-native.js'
import { expect, test, vi } from 'vitest'

import { extractOffice } from '../documents/office'
import { prepareAttachment } from '../input-tool-utils'

async function archive(name: string, parts: Record<string, string>) {
  const writer = new ZipWriter(new BlobWriter(), {
    useWebWorkers: false,
    level: 0,
  })
  for (const [path, xml] of Object.entries(parts)) {
    await writer.add(path, new TextReader(xml))
  }
  return new File([await writer.close()], name)
}

test('Word reads paragraphs and table text, leaving markup inert', async () => {
  const file = await archive('word.docx', {
    'word/document.xml':
      '<w:document xmlns:w="word"><w:p><w:t>hello &amp; bye</w:t></w:p><w:tbl><w:p><w:t>&lt;b&gt;</w:t></w:p></w:tbl></w:document>',
    'word/media/image.png': 'unused',
  })
  await expect(extractOffice(file)).resolves.toBe('hello & bye\n<b>')
})

test('Excel resolves shared strings, inline strings and cell values without executing formulas', async () => {
  const file = await archive('book.xlsx', {
    'xl/workbook.xml':
      '<workbook xmlns:r="rel"><sheet name="Orders" r:id="abc"/></workbook>',
    'xl/_rels/workbook.xml.rels':
      '<Relationships><Relationship Id="abc" Target="/xl/worksheets/sheet4.xml"/></Relationships>',
    'xl/sharedStrings.xml': '<sst><si><t>Value</t></si></sst>',
    'xl/worksheets/sheet4.xml':
      '<worksheet><row><c r="A1" t="s"><v>0</v></c><c r="B1" t="inlineStr"><is><t>📦</t></is></c><c r="C1"><f>1+2</f><v>3</v></c><c r="D1"><f>SUM(A1:C1)</f></c></row></worksheet>',
  })
  await expect(extractOffice(file)).resolves.toBe(
    '[Orders]\nA1 Value\nB1 📦\nC1 3\nD1 =SUM(A1:C1)'
  )
})

test('PowerPoint uses presentation order and ignores unreferenced slides', async () => {
  const file = await archive('slides.pptx', {
    'ppt/presentation.xml':
      '<slides xmlns:r="rel"><sldId r:id="b"/><sldId r:id="a"/></slides>',
    'ppt/_rels/presentation.xml.rels':
      '<Relationships><Relationship Id="a" Target="slides/slide1.xml"/><Relationship Id="b" Target="slides/slide3.xml"/></Relationships>',
    'ppt/slides/slide1.xml': '<p><t>End</t></p>',
    'ppt/slides/slide2.xml': '<p><t>Unused</t></p>',
    'ppt/slides/slide3.xml': '<p><t>Start</t></p>',
  })
  await expect(extractOffice(file)).resolves.toBe(
    '[Slide 1]\nStart\n[Slide 2]\nEnd'
  )
})

test.each([
  '<p/>',
  '<p><t>incomplete',
  '<!DOCTYPE p><p><t>no entities</t></p>',
  `<p><t>${'x'.repeat(20001)}</t></p>`,
])(
  'does not return partial text from invalid, empty or oversized documents %#',
  async (xml) => {
    const file = await archive('bad.docx', { 'word/document.xml': xml })
    await expect(extractOffice(file)).rejects.toThrow()
  }
)

test('terminates a stalled document worker after 15 seconds', async () => {
  vi.useFakeTimers()
  const terminate = vi.fn()
  vi.stubGlobal(
    'Worker',
    class extends EventTarget {
      postMessage = vi.fn()
      terminate = terminate
    }
  )
  try {
    const result = prepareAttachment(new File(['%PDF-1.7'], 'slow.pdf'))
    const check = expect(result).rejects.toThrow(/Split/)
    await vi.advanceTimersByTimeAsync(15000)
    await check
    expect(terminate).toHaveBeenCalledOnce()
  } finally {
    vi.unstubAllGlobals()
    vi.useRealTimers()
  }
})

test('accepts a 20,000-character Word paragraph without counting a trailing separator', async () => {
  const text = '🌱'.repeat(20000)
  const file = await archive('limit.docx', {
    'word/document.xml': `<p><t>${text}</t></p>`,
  })
  await expect(extractOffice(file)).resolves.toBe(text)
})
