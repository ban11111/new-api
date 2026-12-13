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
import { getServerMessage } from '@/lib/server-error-message'

import {
  PAYMENT_TYPES,
  DEFAULT_PRESET_MULTIPLIERS,
  DEFAULT_PAYMENT_TYPE,
  DEFAULT_MIN_TOPUP,
} from '../constants'
import type { PaymentMethod, PresetAmount, TopupInfo, VIPQuote } from '../types'

// ============================================================================
// Payment Processing Functions
// ============================================================================

/**
 * Payment endpoints answer errors as {"message": "error", "data": text}. When
 * the response also carries a message_key, this is its translation; callers
 * fall back to the text they already read.
 */
export function getPaymentErrorTranslation(
  response: unknown
): string | undefined {
  if (!response || typeof response !== 'object') return undefined
  const body = response as Record<string, unknown>
  if (typeof body.message_key !== 'string' || !body.message_key) {
    return undefined
  }
  return getServerMessage(body)
}

/**
 * Check if browser is Safari
 */
function isSafariBrowser(): boolean {
  return (
    navigator.userAgent.includes('Safari') &&
    !navigator.userAgent.includes('Chrome')
  )
}

/**
 * Submit payment form (for non-Stripe payments)
 */
export function submitPaymentForm(
  url: string,
  params: Record<string, unknown>
): void {
  const form = document.createElement('form')
  form.action = url
  form.method = 'POST'

  // Don't open in new tab for Safari
  if (!isSafariBrowser()) {
    form.target = '_blank'
  }

  // Add form parameters
  Object.entries(params).forEach(([key, value]) => {
    const input = document.createElement('input')
    input.type = 'hidden'
    input.name = key
    input.value = String(value)
    form.appendChild(input)
  })

  document.body.appendChild(form)
  form.submit()
  document.body.removeChild(form)
}

/**
 * Check if payment method is Stripe
 */
export function isStripePayment(paymentType: string): boolean {
  return paymentType === PAYMENT_TYPES.STRIPE
}

/**
 * Check if payment method is Waffo
 */
export function isWaffoPayment(paymentType: string): boolean {
  return paymentType === PAYMENT_TYPES.WAFFO
}

/**
 * Check if payment method is Waffo Pancake
 *
 * Pancake is a metered-style payment that goes through a dedicated checkout
 * URL flow rather than the generic epay form submission, so it must be
 * special-cased in payment dispatch logic.
 */
export function isWaffoPancakePayment(paymentType: string): boolean {
  return paymentType === PAYMENT_TYPES.WAFFO_PANCAKE
}

export interface PaymentProcessors {
  regular: (topupAmount: number, paymentType: string) => Promise<boolean>
  waffo: (topupAmount: number, payMethodIndex: number) => Promise<boolean>
  waffoPancake: (topupAmount: number) => Promise<boolean>
}

export async function dispatchSelectedPayment(
  paymentMethod: PaymentMethod,
  topupAmount: number,
  waffoMethodIndex: number | null,
  processors: PaymentProcessors
): Promise<boolean> {
  if (isWaffoPayment(paymentMethod.type)) {
    if (waffoMethodIndex === null) {
      return false
    }
    return processors.waffo(topupAmount, waffoMethodIndex)
  }

  if (isWaffoPancakePayment(paymentMethod.type)) {
    return processors.waffoPancake(topupAmount)
  }

  return processors.regular(topupAmount, paymentMethod.type)
}

/**
 * Get default payment type from topup info
 */
export function getDefaultPaymentType(topupInfo: TopupInfo | null): string {
  if (!topupInfo) {
    return DEFAULT_PAYMENT_TYPE
  }

  // Return first available payment method or default
  if (topupInfo.pay_methods?.length > 0) {
    return topupInfo.pay_methods[0].type
  }

  if (topupInfo.enable_stripe_topup) {
    return PAYMENT_TYPES.STRIPE
  }

  if (topupInfo.enable_waffo_topup) {
    return PAYMENT_TYPES.WAFFO
  }

  if (topupInfo.enable_waffo_pancake_topup) {
    return PAYMENT_TYPES.WAFFO_PANCAKE
  }

  return DEFAULT_PAYMENT_TYPE
}

/**
 * Get minimum topup amount from topup info
 */
export function getMinTopupAmount(topupInfo: TopupInfo | null): number {
  if (!topupInfo) {
    return DEFAULT_MIN_TOPUP
  }

  if (topupInfo.amount_in_cny) {
    const minima: number[] = []
    if (topupInfo.enable_online_topup) minima.push(topupInfo.min_topup ?? 10)
    if (topupInfo.enable_stripe_topup) {
      minima.push(topupInfo.stripe_min_topup ?? 10)
    }
    if (topupInfo.enable_waffo_topup) {
      minima.push(topupInfo.waffo_min_topup ?? 10)
    }
    if (topupInfo.enable_waffo_pancake_topup) {
      minima.push(topupInfo.waffo_pancake_min_topup ?? 10)
    }
    const min = Math.max(10, minima.length ? Math.min(...minima) : 10)
    if (
      topupInfo.enable_stripe_topup &&
      !topupInfo.enable_online_topup &&
      !topupInfo.enable_waffo_topup &&
      !topupInfo.enable_waffo_pancake_topup
    ) {
      const stripe = topupInfo.pay_methods.find((m) => isStripePayment(m.type))
      if (stripe) {
        for (
          let i = min;
          i <= Math.min(5000, topupInfo.max_topup ?? 5000);
          i++
        ) {
          if (canPayCNY(topupInfo, i, stripe)) return i
        }
      }
    }
    return min
  }
  if (topupInfo.enable_online_topup) {
    return topupInfo.min_topup
  }

  if (topupInfo.enable_stripe_topup) {
    return topupInfo.stripe_min_topup
  }

  if (topupInfo.enable_waffo_topup) {
    return topupInfo.waffo_min_topup || DEFAULT_MIN_TOPUP
  }

  if (topupInfo.enable_waffo_pancake_topup) {
    return topupInfo.waffo_pancake_min_topup || DEFAULT_MIN_TOPUP
  }

  return DEFAULT_MIN_TOPUP
}

/**
 * Generate preset amounts based on minimum topup
 */
export function generatePresetAmounts(minAmount: number): PresetAmount[] {
  return DEFAULT_PRESET_MULTIPLIERS.map((multiplier) => ({
    value: minAmount * multiplier,
  }))
}

/**
 * Merge custom preset amounts with discounts
 */
export function mergePresetAmounts(
  amountOptions: number[],
  discounts: Record<number, number>
): PresetAmount[] {
  if (!amountOptions || amountOptions.length === 0) {
    return []
  }

  return amountOptions.map((amount) => ({
    value: amount,
    discount: discounts[amount] || 1.0,
  }))
}

export function canPayCNY(
  info: TopupInfo,
  amount: number,
  method: PaymentMethod
): boolean {
  if (
    !Number.isInteger(amount) ||
    amount < 10 ||
    amount > (info.max_topup ?? 5000) ||
    amount < (method.min_topup ?? 0)
  ) {
    return false
  }
  if (isStripePayment(method.type)) {
    const unit = info.stripe_unit_cny
    if (!unit || amount < info.stripe_min_topup) return false
    const count = amount / unit
    return count <= 10000 && Math.abs(count - Math.round(count)) < 1e-9
  }
  if (isWaffoPayment(method.type)) return amount >= (info.waffo_min_topup ?? 0)
  if (isWaffoPancakePayment(method.type)) {
    return amount >= (info.waffo_pancake_min_topup ?? 0)
  }
  return amount >= (info.min_topup ?? 10)
}

export function cnyPresets(info: TopupInfo): PresetAmount[] {
  const options = info.amount_options.length
    ? info.amount_options
    : [10, 20, 50, 100, 200, 500]
  const minimum = getMinTopupAmount(info)
  const maximum = info.max_topup ?? 5000
  const presets = [...new Set(options)].filter(
    (x) =>
      Number.isInteger(x) &&
      x >= minimum &&
      x <= maximum &&
      !!cnyPaymentType(info, x)
  )
  if (
    !presets.length &&
    info.enable_stripe_topup &&
    info.pay_methods.every((m) => isStripePayment(m.type)) &&
    !info.enable_waffo_topup
  ) {
    for (
      let i = minimum;
      i <= Math.min(5000, maximum) && presets.length < 6;
      i++
    ) {
      if (cnyPaymentType(info, i)) presets.push(i)
    }
  }
  return presets.map((value) => ({ value }))
}

export function cnyPaymentType(
  info: TopupInfo,
  amount: number,
  preferred?: string
) {
  const valid = info.pay_methods
    .filter((m) => canPayCNY(info, amount, m))
    .map((m) => m.type)
  if (
    info.enable_waffo_topup &&
    info.waffo_pay_methods?.length &&
    canPayCNY(info, amount, { type: PAYMENT_TYPES.WAFFO, name: 'Waffo' })
  ) {
    valid.push(PAYMENT_TYPES.WAFFO)
  }
  return preferred && valid.includes(preferred) ? preferred : valid[0]
}

export function previewMembership(
  membership: TopupInfo['membership'],
  amount: number,
  quota?: number,
  quote?: VIPQuote
) {
  if (!membership?.levels.length) return null
  const { levels, principal, quota_per_unit: unit } = membership
  const thresholds = membership.minimum_quota ?? levels.map((l) => l.threshold)
  const current = thresholds.filter((x) => x <= principal).length - 1
  const base =
    quote?.principal ??
    quota ??
    (membership.token_mode
      ? Math.floor(amount / unit) * unit
      : Math.round(Math.floor(amount) * unit))
  if (!Number.isSafeInteger(base) || base < 0 || current < 0) return null
  const level =
    quote?.level ?? thresholds.filter((x) => x <= principal + base).length - 1
  if (!levels[level]) return null
  const bonus =
    quote?.bonus ??
    Number((BigInt(base) * BigInt(levels[level].bonus_bps) + 5000n) / 10000n)
  const gap = thresholds[current + 1] - principal
  const needed = Math.max(1, Math.ceil((gap - 0.5) / unit))
  return { current, level, base, bonus, needed }
}
