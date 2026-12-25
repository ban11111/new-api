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
import { queryOptions } from '@tanstack/react-query'

import { pricingQueryOptions } from '@/features/pricing/api'
import { hasOfficialBasePrice } from '@/features/pricing/lib/price-share'
import { api, getUserModels } from '@/lib/api'
import { compareModelVersions } from '@/lib/model-version'
import { requireServerSuccess } from '@/lib/server-error-message'

import type {
  ApiKey,
  ApiResponse,
  GetApiKeysParams,
  GetApiKeysResponse,
  SearchApiKeysParams,
  ApiKeyFormData,
  TokenAutoGroupsConfig,
} from './types'

// ============================================================================
// API Key Management
// ============================================================================

export type ApiKeyLinePricing = {
  models: Set<string>
  officialModels: Set<string>
  multipliers: Map<string, number>
  custom: boolean
  ratio?: number
}

export function hasOfficialLinePrice(
  pricing?: ApiKeyLinePricing,
  models?: string[]
): boolean {
  const official = pricing?.officialModels
  if (!official?.size) return false
  return !models?.length || models.some((name) => official.has(name.trim()))
}

// Index once per catalog update, not once per row. Pricing is optional on
// the keys page, so a failed lookup must not block key management.
export const apiKeyPricingQuery = queryOptions({
  ...pricingQueryOptions,
  retry: false,
  meta: { errorToast: false, redirectOnServerError: false },
  select: (pricing) => {
    const lines = new Map<string, ApiKeyLinePricing>()
    for (const model of pricing.data ?? []) {
      const official = hasOfficialBasePrice(model)
      for (const group of model.enable_groups ?? []) {
        let line = lines.get(group)
        if (!line) {
          line = {
            models: new Set(),
            officialModels: new Set(),
            multipliers: new Map(),
            custom: Boolean(pricing.custom_lines?.[group]),
            ratio: pricing.group_ratio?.[group],
          }
          lines.set(group, line)
        }
        if (Object.hasOwn(model.line_prices ?? {}, group)) line.custom = true
        line.models.add(model.model_name)
        const multiplier = model.line_ratios?.[group]
        if (
          multiplier != null &&
          Number.isFinite(multiplier) &&
          multiplier > 0 &&
          multiplier !== 1
        ) {
          line.multipliers.set(model.model_name, multiplier)
        }
        if (official) line.officialModels.add(model.model_name)
      }
    }
    return { lines, autoGroups: pricing.auto_groups ?? [] }
  },
})

export function apiKeyModelsQuery(tokenId: number) {
  return queryOptions({
    queryKey: ['api-key-models', tokenId],
    queryFn: async () => requireServerSuccess(await getUserModels(tokenId)),
    select: (result) => ({
      ...result,
      data: [...(result.data ?? [])].sort(compareModelVersions),
    }),
    gcTime: 0,
    staleTime: 5 * 60 * 1000,
    meta: { errorToast: false },
  })
}

// Get paginated API keys list
export async function getApiKeys(
  params: GetApiKeysParams = {}
): Promise<GetApiKeysResponse> {
  const { p = 1, size = 10 } = params
  const res = await api.get(`/api/token/?p=${p}&size=${size}`)
  return res.data
}

// Search API keys by keyword or token (with pagination)
export async function searchApiKeys(
  params: SearchApiKeysParams
): Promise<GetApiKeysResponse> {
  const { keyword = '', token = '', p, size } = params
  const queryParams = new URLSearchParams()
  if (keyword) queryParams.set('keyword', keyword)
  if (keyword && params.containsName) queryParams.set('contains_name', 'true')
  if (token) queryParams.set('token', token)
  if (p != null) queryParams.set('p', String(p))
  if (size != null) queryParams.set('size', String(size))
  const res = await api.get(`/api/token/search?${queryParams.toString()}`)
  return res.data
}

// Get single API key by ID
export async function getApiKey(id: number): Promise<ApiResponse<ApiKey>> {
  const res = await api.get(`/api/token/${id}`)
  return res.data
}

// Get the current user's global Auto order and the per-token selection limit.
export async function getTokenAutoGroups(): Promise<
  ApiResponse<TokenAutoGroupsConfig>
> {
  const res = await api.get('/api/token/auto-groups')
  return res.data
}

// Create a new API key
export async function createApiKey(
  data: ApiKeyFormData & { default_name?: string; return_summary?: boolean }
): Promise<ApiResponse<{ id: number; name?: string; key_tail?: string }>> {
  const res = await api.post('/api/token/', data)
  return res.data
}

// Update an existing API key
export async function updateApiKey(
  data: ApiKeyFormData & { id: number }
): Promise<ApiResponse<ApiKey>> {
  const res = await api.put('/api/token/', data)
  return res.data
}

// Delete a single API key
export async function deleteApiKey(id: number): Promise<ApiResponse> {
  const res = await api.delete(`/api/token/${id}/`)
  return res.data
}

// Batch delete multiple API keys
export async function batchDeleteApiKeys(
  ids: number[]
): Promise<ApiResponse<number>> {
  const res = await api.post('/api/token/batch', { ids })
  return res.data
}

// Update API key status (enable/disable)
export async function updateApiKeyStatus(
  id: number,
  status: number
): Promise<ApiResponse<ApiKey>> {
  const res = await api.put('/api/token/?status_only=true', { id, status })
  return res.data
}

// Fetch the real (unmasked) key for a token by ID
export async function fetchTokenKey(
  id: number
): Promise<{ success: boolean; message?: string; data?: { key: string } }> {
  const res = await api.post(`/api/token/${id}/key`)
  return res.data
}

// Keep the plaintext response out of the query cache.
export async function fetchMobileConfig(id: number): Promise<
  ApiResponse<{
    key: string
    models: string[]
    image_models?: string[]
    samples: string[]
    default_model: string
  }>
> {
  const res = await api.post(`/api/token/${id}/key?mobile=true`)
  return res.data
}

// Batch fetch real (unmasked) keys for multiple tokens
export async function fetchTokenKeysBatch(ids: number[]): Promise<{
  success: boolean
  message?: string
  data?: { keys: Record<number, string> }
}> {
  const res = await api.post('/api/token/batch/keys', { ids })
  return res.data
}
