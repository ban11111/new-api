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
import { t } from 'i18next'

import type { PlaygroundAttachment } from '../../types'
import {
  documentExtensions,
  MAX_TEXT_CHARACTERS,
  type DocumentResult,
} from './documents/document'

export const IMAGE_ACCEPT = 'image/png,image/jpeg,image/webp'
const TEXT_ACCEPT = [
  '.txt,.md,.markdown,.csv,.json,.jsonl,.log,.xml,.yaml,.yml,.toml',
  '.js,.jsx,.ts,.tsx,.mjs,.cjs,.vue,.html,.css,.scss,.sql,.sh',
  '.go,.py,.rb,.rs,.java,.c,.h,.cpp,.hpp,.cs,.php,.swift,.kt',
].join(',')
export const FILE_ACCEPT = [TEXT_ACCEPT, ...documentExtensions].join(',')
const TEXT_EXTENSIONS = new Set(TEXT_ACCEPT.split(','))

export class AttachmentError extends Error {}

const MIB = 1024 * 1024

async function encodeImage(file: File): Promise<string> {
  const bitmap = await createImageBitmap(file)
  try {
    const canvas = document.createElement('canvas')
    const context = canvas.getContext('2d')
    if (!context) throw new AttachmentError(t('Could not read this file.'))
    let scale = Math.min(1, 2048 / Math.max(bitmap.width, bitmap.height))
    // Preserve sharp text in screenshots when a lossless version fits.
    for (let attempt = 0; attempt < 4; attempt++) {
      const format = attempt === 0 ? 'image/png' : 'image/jpeg'
      canvas.width = Math.max(1, Math.round(bitmap.width * scale))
      canvas.height = Math.max(1, Math.round(bitmap.height * scale))
      if (format === 'image/jpeg') {
        context.fillStyle = 'white'
        context.fillRect(0, 0, canvas.width, canvas.height)
      }
      context.drawImage(bitmap, 0, 0, canvas.width, canvas.height)
      const blob = await new Promise<Blob | null>((resolve) =>
        canvas.toBlob(resolve, format, 0.88)
      )
      if (blob && blob.size <= MIB) {
        return new Promise<string>((resolve, reject) => {
          const reader = new FileReader()
          reader.addEventListener('load', () => resolve(String(reader.result)))
          reader.addEventListener('error', () => reject(reader.error))
          reader.readAsDataURL(blob)
        })
      }
      if (format === 'image/jpeg') scale *= 0.7
    }
    throw new AttachmentError(t('Could not compress the image to 1 MiB.'))
  } finally {
    bitmap.close()
  }
}

export async function prepareAttachment(
  file: File,
  signal?: AbortSignal
): Promise<PlaygroundAttachment> {
  if (file.size > 10 * MIB) {
    throw new AttachmentError(t('Choose a file up to 10 MiB.'))
  }
  const name = file.name.replaceAll(/[\r\n]/g, ' ')
  const extension = name.slice(name.lastIndexOf('.')).toLowerCase()
  const header = new Uint8Array(await file.slice(0, 12).arrayBuffer())
  const magic = String.fromCharCode(...header)
  const image =
    magic.startsWith('\x89PNG\r\n\x1a\n') ||
    magic.startsWith('\xff\xd8\xff') ||
    (magic.startsWith('RIFF') && magic.slice(8) === 'WEBP')
  if (documentExtensions.includes(extension)) {
    const pdf = extension === '.pdf'
    if (!magic.startsWith(pdf ? '%PDF-' : 'PK\x03\x04')) {
      throw new AttachmentError(
        t('Cannot read this document. Check the format and remove encryption.')
      )
    }
    return { kind: 'text', name, value: await readDocument(file, pdf, signal) }
  }
  if (image) {
    return { kind: 'image', name, value: await encodeImage(file) }
  }
  if (!TEXT_EXTENSIONS.has(extension)) {
    throw new AttachmentError(
      t('Choose PNG, JPEG, WebP, PDF, DOCX, XLSX, PPTX, text or code.')
    )
  }
  const tooLong = t('Shorten the file to 20,000 characters or fewer.')
  // UTF-8 needs at most four bytes per character, plus a possible BOM.
  if (file.size > MAX_TEXT_CHARACTERS * 4 + 3) {
    throw new AttachmentError(tooLong)
  }
  const value = new TextDecoder('utf-8', { fatal: true }).decode(
    await file.arrayBuffer()
  )
  if (!value.trim() || value.includes('\0')) {
    throw new AttachmentError(t('Could not read this file.'))
  }
  if ([...value].length > MAX_TEXT_CHARACTERS) {
    throw new AttachmentError(tooLong)
  }
  return { kind: 'text', name, value }
}

function readDocument(
  file: File,
  pdf: boolean,
  signal?: AbortSignal
): Promise<string> {
  return new Promise((resolve, reject) => {
    signal?.throwIfAborted()
    const worker = pdf
      ? new Worker(new URL('./documents/pdf.worker.ts', import.meta.url), {
          type: 'module',
        })
      : new Worker(new URL('./documents/office.worker.ts', import.meta.url), {
          type: 'module',
        })
    const timeout = setTimeout(() => finish({ error: 'limit' }), 15_000)
    const cancel = () => finish({ error: 'invalid' })
    function finish(result: DocumentResult) {
      clearTimeout(timeout)
      worker.terminate()
      signal?.removeEventListener('abort', cancel)
      if ('text' in result) return resolve(result.text)
      const messages = {
        length: t('Shorten the file to 20,000 characters or fewer.'),
        limit: t(
          'Document too large or slow to process. Split it into smaller files.'
        ),
        empty: t('No readable text found. Scanned documents require OCR.'),
        invalid: t(
          'Cannot read this document. Check the format and remove encryption.'
        ),
      }
      reject(new AttachmentError(messages[result.error]))
    }
    signal?.addEventListener('abort', cancel, { once: true })
    worker.addEventListener(
      'message',
      ({ data }: MessageEvent<DocumentResult>) => {
        // PDF.js may also announce its internal message handler.
        if (data && ('text' in data || 'error' in data)) finish(data)
      }
    )
    worker.addEventListener('error', cancel)
    worker.addEventListener('messageerror', cancel)
    try {
      worker.postMessage(file)
    } catch {
      cancel()
    }
  })
}
