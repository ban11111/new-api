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
import { useEffect, useRef } from 'react'
import { useTranslation } from 'react-i18next'

import { startStripeTopup, validStripeAmount } from '../stripe-topup'

const origin = 'https://arcbridgefde.win'
export function StripeTopupFrame(props: { mode: 'sandbox' | 'live' }) {
  const { t, i18n } = useTranslation()
  const ref = useRef<HTMLIFrameElement>(null)
  const inFlight = useRef(false)
  const language = i18n.language.startsWith('zh') ? 'zh' : 'en'
  useEffect(() => {
    async function receive(event: MessageEvent) {
      const child = ref.current?.contentWindow
      if (
        !child ||
        event.origin !== origin ||
        event.source !== child ||
        event.data?.type !== 'xingzhi.checkout' ||
        !validStripeAmount(event.data.amount) ||
        inFlight.current
      ) {
        return
      }
      inFlight.current = true
      try {
        await startStripeTopup(event.data.amount)
      } catch {
        child.postMessage({ type: 'xingzhi.error' }, origin)
      } finally {
        inFlight.current = false
      }
    }
    window.addEventListener('message', receive)
    return () => window.removeEventListener('message', receive)
  }, [])
  return (
    <iframe
      ref={ref}
      title={t('Stripe')}
      // The fixed cross-origin frame cannot access its parent. Retain its real
      // origin so checkout messages can be checked against both origin and source.
      // oxlint-disable-next-line react/iframe-missing-sandbox
      sandbox='allow-scripts allow-same-origin'
      referrerPolicy='no-referrer'
      src={`${origin}/xingzhi-topup.html?embed=1&lang=${language}&mode=${props.mode}`}
      className='h-[315px] w-full rounded-xl border-0 [@media(min-width:700px)_and_(max-height:500px)]:col-span-full'
    />
  )
}
