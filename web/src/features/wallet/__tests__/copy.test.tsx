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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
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
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { createInstance } from 'i18next'
import { I18nextProvider, initReactI18next } from 'react-i18next'
import { beforeEach, expect, it, vi } from 'vitest'

import {
  BillingHistory,
  BillingHistoryDialog,
} from '@/features/wallet/components/dialogs/billing-history-dialog'
import en from '@/i18n/locales/en.json'
import zh from '@/i18n/locales/zh.json'
import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { AffiliateRewardsCard } from '../components/affiliate-rewards-card'
import { FixedTopup } from '../components/fixed-topup'
import { Membership } from '../components/membership'
import { RecentTopups } from '../components/recent-topups'
import { RechargeFormCard } from '../components/recharge-form-card'
import { StripeTopupFrame } from '../components/stripe-topup-frame'
import { cnyPresets, canPayCNY, getMinTopupAmount } from '../lib/payment'
import { startStripeTopup } from '../stripe-topup'
import type { TopupInfo } from '../types'

const i18n = createInstance()

beforeEach(async () => {
  await i18n.use(initReactI18next).init({
    lng: 'zh',
    fallbackLng: false,
    nsSeparator: false,
    resources: { en, zh },
    interpolation: { escapeValue: false },
  })
})

it('shows yuan principal and bonus once when quota per yuan is fractional', async () => {
  await act(() => i18n.changeLanguage('en'))
  const { config, setConfig } = useSystemConfigStore.getState()
  try {
    setConfig({
      currency: {
        ...config.currency,
        linePricingEnabled: true,
        quotaDisplayType: 'CNY',
        usdExchangeRate: 7.3,
        quotaPerUnit: 500000,
      },
    })
    const membership = {
      principal: 5479452,
      quota_per_unit: 500000 / 7.3,
      token_mode: false,
      levels: Array.from({ length: 11 }, (_, level) => ({
        threshold: Math.round((level * 25000000) / 7.3),
        bonus_bps: level * 250,
      })),
    }
    const { container } = render(
      <I18nextProvider i18n={i18n}>
        <Membership membership={membership} amount={50} />
      </I18nextProvider>
    )
    expect(container).toHaveTextContent('¥80')
    expect(container).toHaveTextContent('¥2.5')
    expect(container).toHaveTextContent('¥52.5')
    expect(container).toHaveTextContent('→ VIP2')
  } finally {
    useSystemConfigStore.setState({ config })
  }
})

it('previews the new tier for the whole deposit and keeps the full table in a dialog', async () => {
  await act(() => i18n.changeLanguage('en'))
  const membership = {
    principal: 40000000,
    quota_per_unit: 500000,
    token_mode: false,
    levels: Array.from({ length: 11 }, (_, level) => ({
      threshold: level * 25000000,
      bonus_bps: level * 250,
    })),
  }
  const { rerender } = render(
    <I18nextProvider i18n={i18n}>
      <Membership membership={membership} amount={50} />
    </I18nextProvider>
  )
  expect(screen.getByText('VIP1 · +2.5%')).toBeInTheDocument()
  expect(screen.getByText('→ VIP2')).toBeInTheDocument()
  expect(screen.getByText(/2\.5 Top-up bonus/)).toBeInTheDocument()
  expect(screen.getByText(/52\.5/)).toBeInTheDocument()
  expect(screen.queryByText('VIP10')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Membership levels' }))
  expect(await screen.findByText('VIP10')).toBeInTheDocument()
  rerender(
    <I18nextProvider i18n={i18n}>
      <Membership membership={undefined} amount={50} />
    </I18nextProvider>
  )
  expect(screen.queryByText('→ VIP2')).toBeNull()
})

it('offers redemption when online payment is unavailable', async () => {
  await act(() => i18n.changeLanguage('en'))
  const redeem = vi.fn()
  render(
    <I18nextProvider i18n={i18n}>
      <RechargeFormCard
        topupInfo={{
          enable_online_topup: false,
          enable_stripe_topup: false,
          pay_methods: [],
          min_topup: 1,
          stripe_min_topup: 1,
          amount_options: [],
          discount: {},
        }}
        presetAmounts={[]}
        selectedPreset={null}
        topupAmount={1}
        paymentAmount={0}
        priceRatio={1}
        calculating={false}
        paymentLoading={null}
        redemptionCode='test-code'
        redeeming={false}
        onSelectPreset={vi.fn()}
        onTopupAmountChange={vi.fn()}
        onPaymentMethodSelect={vi.fn()}
        onRedemptionCodeChange={vi.fn()}
        onRedeem={redeem}
      />
    </I18nextProvider>
  )

  expect(screen.getByPlaceholderText('Enter your redemption code')).toHaveValue(
    'test-code'
  )
  fireEvent.click(screen.getByRole('button', { name: 'Redeem' }))
  expect(redeem).toHaveBeenCalledOnce()
})

it('keeps Stripe yuan orders in CNY while converting legacy USD amounts', async () => {
  const { config, setConfig } = useSystemConfigStore.getState()
  const records = [
    ['fde_sandbox_stripe_test', 'sandbox_success'],
    ['fde_live_stripe_test', 'pending'],
    ['stripe_legacy', 'pending'],
  ].map(([trade_no, status], id) => ({
    id,
    trade_no,
    status,
    amount: 10,
    money: 10,
    payment_cny: '10.00',
    payment_provider: 'stripe',
    payment_method: 'stripe',
    create_time: 1,
  }))
  vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: { total: records.length, items: records } },
  })
  try {
    setConfig({
      currency: {
        ...config.currency,
        linePricingEnabled: true,
        quotaDisplayType: 'CNY',
        usdExchangeRate: 7.3,
      },
    })
    render(
      <I18nextProvider i18n={i18n}>
        <BillingHistoryDialog open onOpenChange={vi.fn()} />
      </I18nextProvider>
    )
    await screen.findByText('stripe_legacy')
    for (const language of [
      'zhCN',
      'zhTW',
      'en',
      'fr',
      'ja',
      'ru',
      'vi',
      'invalid_locale',
    ]) {
      await act(() => i18n.changeLanguage(language))
      expect(screen.getAllByText('¥10')).toHaveLength(5)
      expect(screen.getAllByText('¥73')).toHaveLength(1)
    }
  } finally {
    useSystemConfigStore.setState({ config })
  }
})

it('translates billing history statuses and updates them when the language changes', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        total: 3,
        items: ['success', 'pending', 'expired'].map((status, id) => ({
          id,
          status,
          amount: 10,
          money: 10,
          trade_no: `order-${id}`,
          payment_method: 'stripe',
          create_time: 1,
        })),
      },
    },
  })
  render(
    <I18nextProvider i18n={i18n}>
      <BillingHistoryDialog open onOpenChange={vi.fn()} />
    </I18nextProvider>
  )
  await screen.findByText('order-0')
  for (const label of ['成功', '待确认', '已过期']) {
    expect(screen.getByText(label)).toBeVisible()
  }
  await act(() => i18n.changeLanguage('en'))
  for (const label of ['Success', 'Pending', 'Expired']) {
    expect(screen.getByText(label)).toBeVisible()
  }
})

it.each([
  { priceRatio: 7.3, paid: '584', saved: '146', full: '146' },
  { priceRatio: 0.000123, paid: '0.0098', saved: '0.0025', full: '0.0025' },
])(
  'translates recharge presets and minimum amount without changing precision at price ratio $priceRatio',
  async ({ priceRatio, paid, saved, full }) => {
    render(
      <I18nextProvider i18n={i18n}>
        <RechargeFormCard
          topupInfo={{
            enable_online_topup: true,
            enable_stripe_topup: false,
            pay_methods: [],
            min_topup: 1,
            stripe_min_topup: 1,
            amount_options: [100, 20],
            discount: {},
          }}
          presetAmounts={[{ value: 100, discount: 0.8 }, { value: 20 }]}
          selectedPreset={null}
          topupAmount={1}
          paymentAmount={priceRatio}
          priceRatio={priceRatio}
          calculating={false}
          paymentLoading={null}
          redemptionCode=''
          redeeming={false}
          onSelectPreset={vi.fn()}
          onTopupAmountChange={vi.fn()}
          onPaymentMethodSelect={vi.fn()}
          onRedemptionCodeChange={vi.fn()}
          onRedeem={vi.fn()}
        />
      </I18nextProvider>
    )
    expect(screen.getByRole('button', { name: /^100 / })).toHaveTextContent(
      `优惠 20%支付 ${paid} • 节省 ${saved}`
    )
    expect(screen.getByRole('button', { name: /^20 / })).toHaveTextContent(
      `支付 ${full}`
    )
    expect(screen.getByPlaceholderText('最低 1')).toBeVisible()
    await act(() => i18n.changeLanguage('en'))
    expect(screen.getByRole('button', { name: /^100 / })).toHaveTextContent(
      `20% OFFPay ${paid} • Save ${saved}`
    )
    expect(screen.getByRole('button', { name: /^20 / })).toHaveTextContent(
      `Pay ${full}`
    )
    expect(screen.getByPlaceholderText('Minimum 1')).toBeVisible()
  }
)

const cnyInfo = {
  amount_in_cny: true,
  enable_online_topup: true,
  enable_stripe_topup: true,
  pay_methods: [
    { type: 'alipay', name: 'DemoPay' },
    { type: 'stripe', name: 'Stripe' },
  ],
  min_topup: 1,
  stripe_min_topup: 1,
  stripe_unit_cny: 7.3,
  amount_options: [],
  discount: {},
  membership: {
    principal: 8000,
    quota_per_unit: 100,
    token_mode: false,
    levels: [
      { threshold: 0, bonus_bps: 0 },
      { threshold: 10000, bonus_bps: 500 },
    ],
  },
}

it('keeps the smallest CNY preset selected while highlighting 100 and offers the exact VIP gap', async () => {
  await act(() => i18n.changeLanguage('en'))
  const onSelectPreset = vi.fn(),
    onTopupAmountChange = vi.fn()
  const props = {
    topupInfo: cnyInfo,
    presetAmounts: cnyPresets(cnyInfo),
    selectedPreset: 10,
    topupAmount: 10,
    paymentAmount: 10,
    calculating: false,
    paymentLoading: null,
    redemptionCode: '',
    redeeming: false,
    onSelectPreset,
    onTopupAmountChange,
    onPaymentMethodSelect: vi.fn(),
    onRedemptionCodeChange: vi.fn(),
    onRedeem: vi.fn(),
  }
  const renderCard = (amount: number) => (
    <I18nextProvider i18n={i18n}>
      <RechargeFormCard {...props} topupAmount={amount} />
    </I18nextProvider>
  )
  const { rerender } = render(renderCard(10))
  expect(screen.getByRole('button', { name: /^¥10\s*\+/ })).toHaveAttribute(
    'aria-pressed',
    'true'
  )
  const recommended = screen.getByRole('button', {
    name: /^¥100.*Recommended/,
  })
  expect(recommended).toHaveAttribute('aria-pressed', 'false')
  fireEvent.click(recommended)
  expect(onSelectPreset).toHaveBeenCalledWith({ value: 100 })
  fireEvent.click(screen.getByRole('button', { name: /¥20 for VIP1/ }))
  expect(onTopupAmountChange).toHaveBeenCalledWith(20)
  expect(screen.getByRole('button', { name: /Stripe/ })).toBeDisabled()
  rerender(renderCard(73))
  expect(screen.getByRole('button', { name: /Stripe/ })).toBeEnabled()
  rerender(renderCard(5001))
  expect(screen.getByRole('spinbutton')).toHaveAttribute('aria-invalid', 'true')
  expect(screen.getByRole('button', { name: /DemoPay/ })).toBeDisabled()
})

it('limits CNY presets and custom payments to whole amounts supported by the channel', () => {
  expect(getMinTopupAmount(cnyInfo)).toBe(10)
  expect(cnyPresets(cnyInfo).map((x) => x.value)).toEqual([
    10, 20, 50, 100, 200, 500,
  ])
  expect(
    cnyPresets({ ...cnyInfo, amount_options: [1, 50, 50, 10.9, 5001] })
  ).toEqual([{ value: 50 }])
  for (const n of [0, 9, 10.2, 5001, Number.NaN]) {
    expect(canPayCNY(cnyInfo, n, cnyInfo.pay_methods[0])).toBe(false)
  }
  expect(canPayCNY(cnyInfo, 5000, cnyInfo.pay_methods[0])).toBe(true)
  const stripe = {
    ...cnyInfo,
    enable_online_topup: false,
    pay_methods: [cnyInfo.pay_methods[1]],
  }
  expect(getMinTopupAmount(stripe)).toBe(73)
  expect(cnyPresets(stripe).map((x) => x.value)).toEqual([
    73, 146, 219, 292, 365, 438,
  ])
})

it('shows a referral link and automatic payment date without a manual transfer action', async () => {
  await act(() => i18n.changeLanguage('en'))
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  const mock = vi
    .spyOn(api, 'get')
    .mockResolvedValueOnce({ data: { success: false, message: 'Unavailable' } })
    .mockResolvedValueOnce({
      data: {
        success: true,
        data: 'TEST',
        referrals: {
          enabled: true,
          total: 1,
          qualified: 1,
          pending: 12000,
          next_due: 1800000000,
          items: [
            {
              id: 127,
              ends: 1800000000,
              credited: 0,
              pending: 12000,
              next_due: 1800000000,
            },
          ],
        },
      },
    })
  try {
    const user = {
      id: 23,
      username: 'demo',
      quota: 0,
      used_quota: 0,
      request_count: 0,
      aff_quota: 0,
      aff_history_quota: 0,
      aff_count: 1,
      group: 'default',
    }
    render(
      <QueryClientProvider client={client}>
        <I18nextProvider i18n={i18n}>
          <AffiliateRewardsCard user={user} loading={false} onRetry={vi.fn()} />
        </I18nextProvider>
      </QueryClientProvider>
    )
    fireEvent.click(await screen.findByRole('button', { name: 'Retry' }))
    expect(await screen.findByText(/24 hours/)).toBeVisible()
    expect(screen.getByRole('textbox')).toHaveValue(
      `https://www.starlace-ai.com/sign-up?aff=TEST`
    )
    expect(screen.queryByRole('button', { name: /transfer/i })).toBeNull()
    fireEvent.click(screen.getByText('Details'))
    expect(screen.getByText('#127')).toBeVisible()
  } finally {
    mock.mockRestore()
    client.clear()
  }
})

it('only starts one Stripe checkout for a valid amount from the wallet iframe', async () => {
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { message: 'error' } })
  try {
    const { container } = render(
      <I18nextProvider i18n={i18n}>
        <StripeTopupFrame mode='sandbox' />
      </I18nextProvider>
    )
    const frame = container.querySelector('iframe')
    if (!frame?.contentWindow) throw new Error('Missing wallet frame')
    const source = frame.contentWindow
    const origin = new URL(frame.src).origin
    const send = (host: string, from: Window, amount: number) =>
      window.dispatchEvent(
        new MessageEvent('message', {
          origin: host,
          source: from,
          data: { type: 'xingzhi.checkout', amount },
        })
      )
    send('https://other.example', source, 50)
    send(origin, window, 50)
    send(origin, source, 49)
    expect(post).not.toHaveBeenCalled()
    send(origin, source, 50)
    send(origin, source, 50)
    expect(post).toHaveBeenCalledTimes(1)
    expect(post).toHaveBeenCalledWith(
      '/api/user/stripe/pay',
      { amount: 50, payment_method: 'stripe_fde' },
      expect.anything()
    )
    await act(async () => {})
  } finally {
    post.mockRestore()
  }
})

it('only accepts offered fixed amounts, waits for explicit payment and locks a pending trial', async () => {
  const client = new QueryClient()
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: false } })
  try {
    const panel = (amounts: number[]) => (
      <QueryClientProvider client={client}>
        <I18nextProvider i18n={i18n}>
          <FixedTopup
            info={
              {
                amount_options: amounts,
                trial_pending: !amounts.length,
                fde_stripe_mode: 'sandbox',
              } as TopupInfo
            }
          />
        </I18nextProvider>
      </QueryClientProvider>
    )
    const { rerender } = render(panel([30, 100, 200, 500]))
    expect(screen.getByRole('button', { name: '选择充值金额' })).toBeDisabled()
    expect(screen.queryByRole('status')).toBeNull()
    fireEvent.click(screen.getByText('仅限首次充值'))
    expect(post).not.toHaveBeenCalled()
    rerender(panel([1000, 2000, 5000]))
    expect(screen.getByRole('button', { name: '选择充值金额' })).toBeDisabled()
    expect(screen.queryByText('仅限首次充值')).toBeNull()
    await expect(startStripeTopup(30, [1000])).rejects.toThrow('Invalid amount')
    await expect(startStripeTopup(10, [10])).rejects.toThrow('Invalid amount')
    expect(post).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: /1,?000/ }))
    fireEvent.click(screen.getByRole('button', { name: /立即充值/ }))
    await screen.findByRole('alert')
    expect(post).toHaveBeenCalledTimes(1)
    expect(post.mock.calls[0]?.[1]).toEqual({
      amount: 1000,
      payment_method: 'stripe_fde',
    })
    rerender(panel([]))
    expect(screen.queryAllByRole('button')).toHaveLength(0)
    expect(screen.getByRole('status')).toBeVisible()
  } finally {
    post.mockRestore()
    client.clear()
  }
})

it('preserves the first bonus on the trial and requires consent if a parallel payment claims it', async () => {
  const client = new QueryClient()
  const post = vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      message: 'success',
      data: {
        pay_link: 'https://checkout.stripe.com/demo',
        amount_fen: 10000,
        first_bonus_fen: 0,
      },
    },
  })
  try {
    render(
      <QueryClientProvider client={client}>
        <I18nextProvider i18n={i18n}>
          <FixedTopup
            info={
              {
                amount_options: [30, 100],
                first_bonus_fen: 1000,
                fde_stripe_mode: 'live',
              } as TopupInfo
            }
          />
        </I18nextProvider>
      </QueryClientProvider>
    )
    const offer = screen.getByRole('status')
    expect(offer).toHaveTextContent('首充满 ¥100 送 10')
    expect(
      offer.compareDocumentPosition(screen.getByText('仅限首次充值')) &
        Node.DOCUMENT_POSITION_FOLLOWING
    ).toBeTruthy()
    fireEvent.click(screen.getByText('仅限首次充值'))
    expect(screen.getByText(/保留赠送资格/)).toBeVisible()
    expect(screen.queryByText(/110/)).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: /^100/ }))
    expect(offer).toHaveTextContent('首充满 ¥100 送 10')
    expect(offer).toHaveTextContent('预计到账 110')
    expect(post).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: /立即充值 100/ }))
    expect(await screen.findByRole('alertdialog')).toHaveTextContent(
      /100 额度，无额外赠送/
    )
    fireEvent.click(screen.getByRole('button', { name: '取消' }))
    expect(screen.queryByRole('status')).toBeNull()
    expect(post).toHaveBeenCalledTimes(1)
  } finally {
    post.mockRestore()
    client.clear()
  }
})

it('shows the net partner credit once in fixed order history after a partial reversal', async () => {
  const get = vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        total: 1,
        items: [
          {
            id: 21,
            trade_no: 'fde_live_stripe_sample',
            amount: 100,
            money: 100,
            payment_provider: 'stripe',
            payment_method: 'stripe',
            status: 'success',
            fixed_amounts: true,
            principal_quota: 50000000,
            bonus_quota: 5000000,
            partner_bonus_fen: 750,
            create_time: 1,
          },
        ],
      },
    },
  })
  try {
    render(
      <I18nextProvider i18n={i18n}>
        <BillingHistoryDialog open onOpenChange={vi.fn()} />
      </I18nextProvider>
    )
    expect(await screen.findByText(/赠送额度 7\.5/)).toBeVisible()
    expect(screen.queryByText(/110|VIP/)).toBeNull()
  } finally {
    get.mockRestore()
  }
})

it('keeps admin wallet history personal and hides order management', async () => {
  const { auth } = useAuthStore.getState()
  auth.setUser({ id: 7, username: 'admin', role: 10 })
  const get = vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        total: 1,
        items: [
          {
            id: 1,
            user_id: 7,
            status: 'pending',
            amount: 30,
            money: 30,
            trade_no: 'personal-order',
            payment_method: 'stripe',
            create_time: 1,
          },
        ],
      },
    },
  })
  try {
    render(
      <I18nextProvider i18n={i18n}>
        <BillingHistoryDialog open onOpenChange={vi.fn()} />
      </I18nextProvider>
    )
    await screen.findByText('personal-order')
    expect(
      screen.getByRole('textbox', { name: i18n.t('Search by order number...') })
    ).toBeVisible()
    expect(get).toHaveBeenCalledWith('/api/user/topup/self?p=1&page_size=10')
    expect(
      screen.queryByRole('button', { name: i18n.t('Complete Order') })
    ).not.toBeInTheDocument()
  } finally {
    get.mockRestore()
    auth.setUser(auth.user)
  }
})

it('shows user IDs and requires confirmation only for eligible pending orders in the admin view', async () => {
  const get = vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        total: 2,
        items: ['pending-order', 'fde_live_stripe_test'].map(
          (trade_no, id) => ({
            id,
            user_id: 42,
            username: id === 0 ? 'alice' : undefined,
            status: 'pending',
            amount: 100,
            money: 100,
            trade_no,
            payment_method: 'stripe',
            create_time: 1,
          })
        ),
      },
    },
  })
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true } })
  try {
    render(
      <I18nextProvider i18n={i18n}>
        <BillingHistory scope='all' />
      </I18nextProvider>
    )
    await screen.findByText('pending-order')
    expect(get).toHaveBeenCalledWith('/api/user/topup?p=1&page_size=10')
    const search = screen.getByRole('textbox', {
      name: i18n.t('Order number, username or user ID'),
    })
    fireEvent.change(search, { target: { value: 'alice' } })
    await waitFor(() =>
      expect(get).toHaveBeenCalledWith(
        '/api/user/topup?p=1&page_size=10&keyword=alice'
      )
    )
    expect(await screen.findByText('alice')).toBeVisible()
    expect(screen.getAllByText(`${i18n.t('User ID')} 42`)).toHaveLength(2)
    fireEvent.click(
      screen.getByRole('button', { name: i18n.t('Complete Order') })
    )
    expect(post).not.toHaveBeenCalled()
    fireEvent.click(
      await screen.findByRole('button', { name: i18n.t('Confirm') })
    )
    expect(post).toHaveBeenCalledWith('/api/user/topup/complete', {
      trade_no: 'pending-order',
    })
  } finally {
    get.mockRestore()
    post.mockRestore()
  }
})

it('previews at most five personal top-ups and collapses the preview for a different user with no orders', async () => {
  const queryClient = new QueryClient()
  const get = vi
    .spyOn(api, 'get')
    .mockResolvedValueOnce({
      data: {
        success: true,
        data: {
          items: Array.from({ length: 6 }, (_, id) => ({
            id,
            trade_no: `order-${id}`,
            status: 'pending',
            amount: 100,
            create_time: 1,
            payment_method: 'stripe',
          })),
        },
      },
    })
    .mockResolvedValueOnce({ data: { success: true, data: { items: [] } } })
  const open = vi.fn()
  const preview = (userId: number) => (
    <QueryClientProvider client={queryClient}>
      <I18nextProvider i18n={i18n}>
        <RecentTopups userId={userId} onViewAll={open} />
      </I18nextProvider>
    </QueryClientProvider>
  )
  try {
    const view = render(preview(7))
    await screen.findByRole('table')
    expect(get).toHaveBeenCalledWith('/api/user/topup/self?p=1&page_size=5')
    expect(screen.getAllByText(i18n.t('Pending'))).toHaveLength(5)
    fireEvent.click(screen.getByRole('button', { name: i18n.t('Show All') }))
    expect(open).toHaveBeenCalledOnce()
    view.rerender(preview(8))
    expect(screen.queryByRole('table')).not.toBeInTheDocument()
    await waitFor(() => expect(queryClient.isFetching()).toBe(0))
    expect(screen.queryByText(i18n.t('Recent top-ups'))).not.toBeInTheDocument()
  } finally {
    get.mockRestore()
    queryClient.clear()
  }
})

it('combines admin time and status filters and replaces the successful total even for empty results', async () => {
  const get = vi
    .spyOn(api, 'get')
    .mockResolvedValue({
      data: {
        success: true,
        data: { total: 0, items: [], successful_amount: '0.00' },
      },
    })
    .mockResolvedValueOnce({
      data: {
        success: true,
        data: {
          total: 12,
          items: [
            {
              trade_no: 'only-visible',
              status: 'success',
              id: 1,
              create_time: 1,
              money: 1,
              amount: 1,
              payment_method: 'stripe',
            },
          ],
          successful_amount: '543.21',
        },
      },
    })
  try {
    render(
      <I18nextProvider i18n={i18n}>
        <BillingHistory scope='all' />
      </I18nextProvider>
    )
    expect(await screen.findByText(/543\.21/)).toBeVisible()
    const status = screen.getByRole('combobox', { name: i18n.t('Status') })
    fireEvent.change(status, { target: { value: 'failed' } })
    await screen.findByText(i18n.t('No billing records found'))
    expect(screen.getByRole('status')).toHaveTextContent('0')
    expect(screen.queryByText(/543\.21/)).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: i18n.t('Created At') }))
    const start = await screen.findByLabelText(i18n.t('Start Time'))
    const end = screen.getByLabelText(i18n.t('End Time'))
    fireEvent.change(start, { target: { value: '2026-12-12T12:00:00' } })
    fireEvent.change(end, { target: { value: '2026-12-11T12:00:00' } })
    const confirm = screen.getByRole('button', { name: i18n.t('Confirm') })
    expect(confirm).toBeDisabled()
    fireEvent.change(end, { target: { value: '2026-12-13T12:00:00' } })
    fireEvent.click(confirm)
    const from = new Date(2026, 11, 12, 12).getTime() / 1000
    const to = new Date(2026, 11, 13, 12).getTime() / 1000
    await waitFor(() =>
      expect(get).toHaveBeenLastCalledWith(
        `/api/user/topup?p=1&page_size=10&status=failed&start_timestamp=${from}&end_timestamp=${to}`
      )
    )
    fireEvent.click(screen.getByRole('button', { name: /^2026-12-12/ }))
    fireEvent.click(
      await screen.findByRole('button', { name: i18n.t('Clear') })
    )
    await waitFor(() =>
      expect(get).toHaveBeenLastCalledWith(
        '/api/user/topup?p=1&page_size=10&status=failed'
      )
    )
  } finally {
    get.mockRestore()
  }
})
