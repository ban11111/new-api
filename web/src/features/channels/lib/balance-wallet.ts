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
import { z } from 'zod'

export const walletSchema = z.object({
  mode: z.enum(['default', 'usage', 'custom', 'shared']),
  name: z.string().max(80),
  url: z.string().max(2048),
  field: z.string().max(160),
  currency: z.enum(['CNY', 'USD', 'credits']),
  auth: z.enum(['bearer', 'x-api-key', 'api-key']),
  token: z.string().max(8192),
  dedicated: z.boolean(),
  interval: z.number().int(),
  auto_disable: z.boolean(),
  wallet_id: z.number().int(),
  revision: z.string(),
})
export type WalletConfig = z.infer<typeof walletSchema>
export type WalletSettings = {
  origin?: string
  config: WalletConfig
  members: number[]
  wallets: {
    id: number
    owner_id: number
    name: string
    currency: string
    interval: number
  }[]
}
export type WalletResult = {
  amount: number
  currency: string
  checked_at: number
  wallet_name: string
  error?: string
}
export function walletRequest(v: WalletConfig) {
  const { mode, revision } = v
  if (mode === 'default') return { mode, revision }
  if (mode === 'shared') return { mode, revision, wallet_id: v.wallet_id }
  return { ...v, token: v.dedicated ? v.token : '', wallet_id: 0 }
}

export function platformRequest(origin: string, input: WalletConfig) {
  const { mode, revision, currency, url, auth, field } = input
  if (mode === 'default') return { origin, mode, revision }
  if (mode === 'usage') return { origin, mode, currency, revision }
  return { origin, mode, currency, revision, url, auth, field }
}
