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
export interface LocalImage {
  id: string
  user: string
  blob: Blob
  created: number
}

async function openImages() {
  return new Promise<IDBDatabase>((resolve, reject) => {
    const request = indexedDB.open('playground-images', 1)
    request.onupgradeneeded = () => {
      request.result
        .createObjectStore('images', { keyPath: ['user', 'id'] })
        .createIndex('owner', 'user')
    }
    request.addEventListener('error', () => reject(request.error))
    request.onsuccess = () => resolve(request.result)
  })
}

export async function readImage(user: string, id: string) {
  const db = await openImages()
  try {
    return await new Promise<LocalImage | undefined>((resolve, reject) => {
      const request = db
        .transaction('images')
        .objectStore('images')
        .get([user, id])
      request.onsuccess = () => resolve(request.result)
      request.addEventListener('error', () => reject(request.error))
    })
  } finally {
    db.close()
  }
}

export const imageChanges = new EventTarget()

export async function imageHistory(
  user: string,
  change?: LocalImage | string
): Promise<LocalImage[]> {
  if (!user || (typeof change === 'object' && change.user !== user)) {
    throw new Error('Invalid image owner')
  }
  const db = await openImages()
  try {
    return await new Promise<LocalImage[]>((resolve, reject) => {
      const tx = db.transaction(
        'images',
        change === undefined ? 'readonly' : 'readwrite'
      )
      const store = tx.objectStore('images')
      if (typeof change === 'string') store.delete([user, change])
      else if (change) store.add(change)
      const records = store.index('owner').getAll(user)
      tx.addEventListener('abort', () => reject(tx.error))
      tx.oncomplete = () => {
        if (typeof change === 'string') {
          imageChanges.dispatchEvent(new Event(change))
        }
        resolve(
          (records.result as LocalImage[]).sort((a, b) => b.created - a.created)
        )
      }
    })
  } finally {
    db.close()
  }
}
