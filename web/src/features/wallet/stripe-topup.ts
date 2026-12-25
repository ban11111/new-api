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
import { requestStripePayment } from './api'

export function validStripeAmount(value: unknown): value is number {
  return (
    typeof value === 'number' && [10, 20, 50, 100, 200, 500].includes(value)
  )
}

export async function startStripeTopup(
  amount: number,
  options?: number[],
  estimatedBonusFen = 0
) {
  const allowed = options
    ? options.includes(amount) &&
      [30, 100, 200, 500, 1000, 2000, 5000].includes(amount)
    : validStripeAmount(amount)
  if (!allowed) throw new Error('Invalid amount')
  const result = await requestStripePayment({
    amount,
    payment_method: 'stripe_fde',
  })
  const link = result.data?.pay_link
  if (
    result.message !== 'success' ||
    !link ||
    (result.data?.amount_fen != null &&
      result.data.amount_fen !== amount * 100) ||
    new URL(link).origin !== 'https://checkout.stripe.com'
  ) {
    throw new Error('Checkout unavailable')
  }
  const checkout = () => {
    const { checkout_ref, trade_no } = result.data ?? {}
    if (checkout_ref && trade_no) {
      try {
        sessionStorage.setItem(
          'wallet.checkout',
          JSON.stringify({ checkout_ref, trade_no })
        )
      } catch {
        // Storage may be disabled. The return link still opens billing history.
      }
    }
    window.location.assign(link)
  }
  // A parallel order may have qualified first. Reconfirm before sending
  // the customer to Stripe if this order now receives less credit.
  if (
    estimatedBonusFen > 0 &&
    result.data?.first_bonus_fen !== estimatedBonusFen
  ) {
    return { amount, checkout }
  }
  checkout()
}

export function checkoutOrder(ref?: string): string | undefined {
  if (!ref) return
  if (/^WAFFO-\d{13}-[A-Za-z0-9]{12}$/.test(ref)) return ref
  try {
    const item = JSON.parse(sessionStorage.getItem('wallet.checkout') ?? 'null')
    if (
      item?.checkout_ref === ref &&
      typeof item.trade_no === 'string' &&
      /^fde_(live|sandbox)_stripe_[a-f0-9]{32}$/.test(item.trade_no)
    ) {
      return item.trade_no
    }
  } catch {
    return
  }
}
