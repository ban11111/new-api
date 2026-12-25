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
import { ArrowRight, Gift, Receipt } from 'lucide-react'
import { useState, useEffect, useCallback, useMemo, useRef } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { SectionPageLayout } from '@/components/layout'
import { Button } from '@/components/ui/button'
import { IconBadge } from '@/components/ui/icon-badge'
import { useMediaQuery } from '@/hooks/use-media-query'
import { useStatus } from '@/hooks/use-status'
import { useSystemConfig } from '@/hooks/use-system-config'
import { getSelf } from '@/lib/api'
import { cn } from '@/lib/utils'

import { AffiliateRewardsCard } from './components/affiliate-rewards-card'
import { BillingHistoryDialog } from './components/dialogs/billing-history-dialog'
import { CreemConfirmDialog } from './components/dialogs/creem-confirm-dialog'
import { PaymentConfirmDialog } from './components/dialogs/payment-confirm-dialog'
import { RecentTopups } from './components/recent-topups'
import { RechargeFormCard } from './components/recharge-form-card'
import { SubscriptionPlansCard } from './components/subscription-plans-card'
import { WalletStatsCard } from './components/wallet-stats-card'
import { DEFAULT_DISCOUNT_RATE, PAYMENT_TYPES } from './constants'
import {
  useTopupInfo,
  usePayment,
  useRedemption,
  useCreemPayment,
  useWaffoPayment,
  useWaffoPancakePayment,
} from './hooks'
import {
  cnyPaymentType,
  getDefaultPaymentType,
  getMinTopupAmount,
  dispatchSelectedPayment,
} from './lib'
import { checkoutOrder } from './stripe-topup'
import type {
  UserWalletData,
  PaymentMethod,
  PresetAmount,
  CreemProduct,
  WaffoPayMethod,
} from './types'

interface WalletProps {
  initialShowHistory?: boolean
  checkout?: string
}

export function Wallet(props: WalletProps) {
  const { t } = useTranslation()
  const [user, setUser] = useState<UserWalletData | null>(null)
  const [userLoading, setUserLoading] = useState(true)
  const [topupAmount, setTopupAmount] = useState(0)
  const [selectedPreset, setSelectedPreset] = useState<number | null>(null)
  const [selectedPaymentMethod, setSelectedPaymentMethod] =
    useState<PaymentMethod>()
  const [selectedWaffoMethodIndex, setSelectedWaffoMethodIndex] = useState<
    number | null
  >(null)
  const [paymentLoading, setPaymentLoading] = useState<string | null>(null)
  const [confirmDialogOpen, setConfirmDialogOpen] = useState(false)
  const [returnedOrder, setReturnedOrder] = useState<string>()
  const [billingDialogOpen, setBillingDialogOpen] = useState(false)
  const [redemptionCode, setRedemptionCode] = useState('')
  const [creemDialogOpen, setCreemDialogOpen] = useState(false)
  const [selectedCreemProduct, setSelectedCreemProduct] =
    useState<CreemProduct | null>(null)
  const [showSubscriptionPanel, setShowSubscriptionPanel] = useState(true)

  const { status } = useStatus()
  const { currency } = useSystemConfig()
  const { topupInfo, presetAmounts, loading: topupLoading } = useTopupInfo()

  // Calculate effective exchange rate - when display type is USD, use rate of 1
  const effectiveUsdExchangeRate = useMemo(() => {
    return topupInfo?.amount_in_cny || currency?.quotaDisplayType === 'USD'
      ? 1
      : currency?.usdExchangeRate || 1
  }, [
    topupInfo?.amount_in_cny,
    currency?.quotaDisplayType,
    currency?.usdExchangeRate,
  ])
  const {
    amount: paymentAmount,
    quote,
    calculating,
    processing,
    calculatePaymentAmount,
    processPayment,
  } = usePayment()
  const { redeeming, redeemCode } = useRedemption()
  const { processing: creemProcessing, processCreemPayment } = useCreemPayment()
  const { processing: waffoProcessing, processWaffoPayment } = useWaffoPayment()
  const { processing: pancakeProcessing, processWaffoPancakePayment } =
    useWaffoPancakePayment()

  // Fetch and refresh user data
  const fetchUser = useCallback(async () => {
    try {
      setUserLoading(true)
      const response = await getSelf()
      if (response.success && response.data) {
        setUser(response.data as UserWalletData)
      }
    } catch (error) {
      // eslint-disable-next-line no-console
      console.error('Failed to fetch user data:', error)
    } finally {
      setUserLoading(false)
    }
  }, [])

  useEffect(() => {
    fetchUser()
  }, [fetchUser])

  useEffect(() => {
    if (props.initialShowHistory) {
      setReturnedOrder(checkoutOrder(props.checkout))
      setBillingDialogOpen(true)
      window.history.replaceState({}, '', window.location.pathname)
    }
  }, [props.initialShowHistory, props.checkout])

  const previewPayment = useCallback(
    (amount: number, preferred?: string) => {
      if (topupInfo?.amount_in_cny) {
        const type = cnyPaymentType(topupInfo, amount, preferred)
        return calculatePaymentAmount(type ? amount : 0, type ?? '')
      }
      return calculatePaymentAmount(
        amount,
        preferred ?? getDefaultPaymentType(topupInfo)
      )
    },
    [calculatePaymentAmount, topupInfo]
  )

  // Initialize topup amount when topup info is loaded
  const topupAmountInitializedRef = useRef(false)
  useEffect(() => {
    if (
      topupInfo &&
      !topupInfo.fixed_amounts &&
      !topupAmountInitializedRef.current
    ) {
      topupAmountInitializedRef.current = true
      const minTopup = getMinTopupAmount(topupInfo)
      setTopupAmount(minTopup)
      if (topupInfo.amount_in_cny) setSelectedPreset(minTopup)

      // Calculate initial payment amount with default payment type
      const defaultPaymentType = getDefaultPaymentType(topupInfo)
      previewPayment(minTopup, defaultPaymentType)
    }
  }, [topupInfo, previewPayment])

  // Get current payment type (selected or default)
  const getCurrentPaymentType = useCallback(() => {
    return selectedPaymentMethod?.type || getDefaultPaymentType(topupInfo)
  }, [selectedPaymentMethod, topupInfo])

  // Handle preset selection
  const handleSelectPreset = (preset: PresetAmount) => {
    setTopupAmount(preset.value)
    setSelectedPreset(preset.value)
    previewPayment(preset.value, getCurrentPaymentType())
  }

  // Handle topup amount change
  const handleTopupAmountChange = (amount: number) => {
    setTopupAmount(amount)
    setSelectedPreset(topupInfo?.amount_in_cny ? amount : null)
    previewPayment(amount, getCurrentPaymentType())
  }

  // Handle payment method selection
  const handlePaymentMethodSelect = async (method: PaymentMethod) => {
    setSelectedPaymentMethod(method)
    setSelectedWaffoMethodIndex(null)
    setPaymentLoading(method.type)

    try {
      // Validate minimum topup
      const minTopup = getMinTopupAmount(topupInfo)
      if (topupAmount < minTopup) {
        return
      }

      // Calculate payment amount and show confirmation dialog
      const payable = await calculatePaymentAmount(topupAmount, method.type)
      if (payable > 0) setConfirmDialogOpen(true)
    } finally {
      setPaymentLoading(null)
    }
  }

  // Handle payment confirmation
  const handlePaymentConfirm = async () => {
    if (!selectedPaymentMethod) return

    const success = await dispatchSelectedPayment(
      selectedPaymentMethod,
      topupAmount,
      selectedWaffoMethodIndex,
      {
        regular: processPayment,
        waffo: processWaffoPayment,
        waffoPancake: processWaffoPancakePayment,
      }
    )

    if (success) {
      setConfirmDialogOpen(false)
      await fetchUser()
    }
  }

  // Handle redemption
  const handleRedeem = async () => {
    if (!redemptionCode) return

    const success = await redeemCode(redemptionCode)
    if (success) {
      setRedemptionCode('')
      await fetchUser()
    }
  }

  // Handle Creem product selection
  const handleCreemProductSelect = (product: CreemProduct) => {
    setSelectedCreemProduct(product)
    setCreemDialogOpen(true)
  }

  // Handle Creem payment confirmation
  const handleCreemConfirm = async () => {
    if (!selectedCreemProduct) return

    const success = await processCreemPayment(selectedCreemProduct.productId)
    if (success) {
      setCreemDialogOpen(false)
      setSelectedCreemProduct(null)
      await fetchUser()
    }
  }

  const handleWaffoMethodSelect = async (
    method: WaffoPayMethod,
    index: number
  ) => {
    const loadingKey = `waffo-${index}`
    setSelectedPaymentMethod({
      name: method.name,
      type: PAYMENT_TYPES.WAFFO,
      icon: method.icon,
    })
    setSelectedWaffoMethodIndex(index)
    setPaymentLoading(loadingKey)

    try {
      const payable = await calculatePaymentAmount(
        topupAmount,
        PAYMENT_TYPES.WAFFO
      )
      if (payable > 0) setConfirmDialogOpen(true)
    } finally {
      setPaymentLoading(null)
    }
  }

  // Get discount rate for current topup amount
  const getDiscountRate = useCallback(() => {
    return topupInfo?.discount?.[topupAmount] || DEFAULT_DISCOUNT_RATE
  }, [topupInfo, topupAmount])

  const handleSubscriptionAvailabilityChange = useCallback(
    (available: boolean) => {
      setShowSubscriptionPanel(available)
    },
    []
  )

  const desktop = useMediaQuery('(min-width: 64rem) and (min-height: 32rem)')
  const hasPlans = showSubscriptionPanel && !topupInfo?.fixed_amounts
  return (
    <>
      <SectionPageLayout>
        <SectionPageLayout.Title>{t('Wallet')}</SectionPageLayout.Title>
        <SectionPageLayout.Actions>
          <Button
            variant='outline'
            size='sm'
            className='min-h-9'
            onClick={() => setBillingDialogOpen(true)}
          >
            <Receipt className='size-4' />
            {t('Top-up history & invoices')}
          </Button>
        </SectionPageLayout.Actions>
        <SectionPageLayout.Content>
          <div
            data-fit-content={desktop || undefined}
            className='@container mx-auto w-full max-w-7xl'
          >
            <div
              className={cn(
                'grid grid-cols-1 gap-3 sm:gap-4 [@media(max-height:500px)]:gap-2',
                hasPlans
                  ? '@5xl:grid-cols-2 @5xl:items-start'
                  : '@4xl:grid-cols-[minmax(0,1.55fr)_minmax(0,1fr)] @4xl:grid-rows-[1fr_auto]'
              )}
            >
              <div
                className={cn(
                  'min-w-0 [@media(max-height:500px)]:order-1',
                  hasPlans
                    ? 'col-span-full'
                    : '@4xl:col-start-2 @4xl:row-start-1'
                )}
              >
                <WalletStatsCard
                  user={user}
                  loading={userLoading}
                  sidebar={!hasPlans}
                />
              </div>
              <div
                id='wallet-add-funds'
                className={cn(
                  'min-w-0 scroll-mt-4',
                  !hasPlans &&
                    '@4xl:col-start-1 @4xl:row-span-2 @4xl:row-start-1'
                )}
              >
                <RechargeFormCard
                  topupInfo={topupInfo}
                  presetAmounts={presetAmounts}
                  selectedPreset={selectedPreset}
                  onSelectPreset={handleSelectPreset}
                  topupAmount={topupAmount}
                  onTopupAmountChange={handleTopupAmountChange}
                  paymentAmount={paymentAmount}
                  calculating={calculating}
                  onPaymentMethodSelect={handlePaymentMethodSelect}
                  paymentLoading={paymentLoading}
                  redemptionCode={redemptionCode}
                  onRedemptionCodeChange={setRedemptionCode}
                  onRedeem={handleRedeem}
                  redeeming={redeeming}
                  topupLink={topupInfo?.topup_link}
                  loading={topupLoading}
                  priceRatio={
                    topupInfo?.amount_in_cny
                      ? 1
                      : (status?.price as number) || 1
                  }
                  usdExchangeRate={effectiveUsdExchangeRate}
                  creemProducts={topupInfo?.creem_products}
                  enableCreemTopup={topupInfo?.enable_creem_topup}
                  onCreemProductSelect={handleCreemProductSelect}
                  enableWaffoTopup={topupInfo?.enable_waffo_topup}
                  waffoPayMethods={topupInfo?.waffo_pay_methods}
                  waffoMinTopup={topupInfo?.waffo_min_topup}
                  onWaffoMethodSelect={handleWaffoMethodSelect}
                  enableWaffoPancakeTopup={
                    topupInfo?.enable_waffo_pancake_topup
                  }
                />
              </div>

              {!topupInfo?.fixed_amounts && (
                <SubscriptionPlansCard
                  topupInfo={topupInfo}
                  onAvailabilityChange={handleSubscriptionAvailabilityChange}
                  userQuota={user?.quota}
                  onPurchaseSuccess={fetchUser}
                />
              )}
              <div
                className={cn(
                  'min-w-0 [@media(max-height:500px)]:order-2',
                  hasPlans
                    ? 'col-span-full'
                    : '@4xl:col-start-2 @4xl:row-start-2'
                )}
              >
                <Dialog
                  title={t('Referral Program')}
                  contentHeight='auto'
                  contentClassName='max-h-[86dvh] max-sm:w-[calc(100vw-1.5rem)]'
                  trigger={
                    <Button
                      variant='ghost'
                      className='group/referral h-auto min-h-12 w-full justify-start gap-3 rounded-xl border-violet-200 bg-linear-to-r from-violet-50 to-indigo-50 px-3 py-3 text-start whitespace-normal hover:border-violet-400 sm:gap-3 sm:px-4 dark:border-violet-400/30 dark:from-violet-950/60 dark:to-indigo-950/50 dark:hover:border-violet-400 [@media(max-height:500px)]:py-1'
                    >
                      <IconBadge size='md' className='bg-violet-600 text-white'>
                        <Gift />
                      </IconBadge>
                      <span className='min-w-0 flex-1 wrap-anywhere'>
                        <span className='block text-base font-semibold text-violet-950 dark:text-violet-100'>
                          {t('Referral Program')}
                        </span>
                        <span className='block text-sm font-normal text-violet-900/80 dark:text-violet-200 [@media(max-height:500px)]:hidden'>
                          {t(
                            'Earn rewards on eligible top-ups by friends you invite.'
                          )}
                        </span>
                      </span>
                      <span className='flex shrink-0 items-center gap-2 font-semibold text-violet-700 dark:text-violet-300'>
                        <span className='max-lg:sr-only'>
                          {t('Invite friends')}
                        </span>
                        <ArrowRight className='size-5' aria-hidden='true' />
                      </span>
                    </Button>
                  }
                >
                  <AffiliateRewardsCard
                    user={user}
                    loading={userLoading}
                    onRetry={fetchUser}
                  />
                </Dialog>
              </div>
            </div>
            {desktop && user && (
              <RecentTopups
                userId={user.id}
                onViewAll={() => setBillingDialogOpen(true)}
              />
            )}
          </div>
        </SectionPageLayout.Content>
      </SectionPageLayout>

      <PaymentConfirmDialog
        quote={quote}
        membership={topupInfo?.membership}
        open={confirmDialogOpen}
        onOpenChange={setConfirmDialogOpen}
        onConfirm={handlePaymentConfirm}
        topupAmount={topupAmount}
        paymentAmount={paymentAmount}
        paymentMethod={selectedPaymentMethod}
        calculating={calculating}
        processing={processing || waffoProcessing || pancakeProcessing}
        discountRate={getDiscountRate()}
        usdExchangeRate={effectiveUsdExchangeRate}
      />

      <BillingHistoryDialog
        open={billingDialogOpen}
        returnedOrder={returnedOrder}
        onViewAll={() => setReturnedOrder(undefined)}
        onOpenChange={(open) => {
          setBillingDialogOpen(open)
          if (!open) setReturnedOrder(undefined)
        }}
      />

      <CreemConfirmDialog
        membership={topupInfo?.membership}
        open={creemDialogOpen}
        onOpenChange={setCreemDialogOpen}
        onConfirm={handleCreemConfirm}
        product={selectedCreemProduct}
        processing={creemProcessing}
      />
    </>
  )
}
