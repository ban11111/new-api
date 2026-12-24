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
import { useQuery } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'

import { requireServerSuccess } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { searchApiKeys } from '../api'
import type { ApiKey } from '../types'

function nextKeyNumber(base: string, keys: ApiKey[]) {
  let highest = 0
  for (const { name } of keys) {
    if (name === base) highest = Math.max(highest, 1)
    if (!name.startsWith(`${base} `)) continue
    const suffix = name.slice(base.length + 1)
    if (/^[1-9]\d*$/.test(suffix) && Number.isSafeInteger(Number(suffix))) {
      highest = Math.max(highest, Number(suffix))
    }
  }
  return highest + 1
}

export function useApiKeyName(enabled: boolean, existingKeys?: ApiKey[]) {
  const { t } = useTranslation()
  const base = t('My API key')
  const userId = useAuthStore((s) => s.auth.user?.id)
  const suggestion = useQuery({
    queryKey: ['api-key-name', userId, base],
    enabled: enabled && !existingKeys,
    gcTime: 0,
    retry: false,
    refetchOnWindowFocus: false,
    meta: { errorToast: false },
    queryFn: async () => {
      const keys: ApiKey[] = []
      for (let p = 1; ; p++) {
        const { data } = requireServerSuccess(
          await searchApiKeys({ keyword: `${base}%`, p, size: 100 })
        )
        if (!Array.isArray(data?.items) || !Number.isSafeInteger(data.total)) {
          throw new Error()
        }
        keys.push(...data.items)
        if (!data.items.length || keys.length >= data.total) break
      }
      return nextKeyNumber(base, keys)
    },
  })

  const next = existingKeys
    ? nextKeyNumber(base, existingKeys)
    : suggestion.data
  const loading = enabled && !existingKeys && suggestion.isFetching
  function nameAt(offset: number) {
    if (!enabled || loading || next === undefined) return ''
    return next + offset === 1 ? base : `${base} ${next + offset}`
  }
  return {
    loading,
    name: nameAt(0),
    nameAt,
    base,
    failed: enabled && !existingKeys && suggestion.isError,
    retry: suggestion.refetch,
  }
}
