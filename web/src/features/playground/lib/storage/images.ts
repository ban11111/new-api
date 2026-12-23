export interface LocalImage {
  id: string
  user: string
  blob: Blob
  created: number
}

export async function imageHistory(
  user: string,
  change?: LocalImage | string
): Promise<LocalImage[]> {
  if (!user || (typeof change === 'object' && change.user !== user)) {
    throw new Error('Invalid image owner')
  }
  const db = await new Promise<IDBDatabase>((resolve, reject) => {
    const request = indexedDB.open('playground-images', 1)
    request.onupgradeneeded = () => {
      request.result
        .createObjectStore('images', { keyPath: ['user', 'id'] })
        .createIndex('owner', 'user')
    }
    request.addEventListener('error', () => reject(request.error))
    request.onsuccess = () => resolve(request.result)
  })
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
      tx.oncomplete = () =>
        resolve(
          (records.result as LocalImage[]).sort((a, b) => b.created - a.created)
        )
    })
  } finally {
    db.close()
  }
}
