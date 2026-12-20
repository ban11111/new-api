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
import { Gift, ExternalLink, Loader2, Receipt, WalletCards } from 'lucide-react'
import { useState, useEffect } from 'react'
import { Trans, useTranslation } from 'react-i18next'

import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader } from '@/components/ui/card'
import { IconBadge } from '@/components/ui/icon-badge'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Skeleton } from '@/components/ui/skeleton'
import { TitledCard } from '@/components/ui/titled-card'
import {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { formatNumber } from '@/lib/format'
import { cn } from '@/lib/utils'

import {
  formatCurrency,
  getDiscountLabel,
  getPaymentIcon,
  getMinTopupAmount,
  canPayCNY,
  calculatePresetPricing,
} from '../lib'
import { formatWalletQuota } from '../lib/format'
import { previewMembership } from '../lib/payment'
import type {
  PaymentMethod,
  PresetAmount,
  TopupInfo,
  CreemProduct,
  WaffoPayMethod,
} from '../types'
import { CreemProductsSection } from './creem-products-section'
import { FixedTopup } from './fixed-topup'
import { Membership } from './membership'
import { StripeTopupFrame } from './stripe-topup-frame'

interface RechargeFormCardProps {
  topupInfo: TopupInfo | null
  presetAmounts: PresetAmount[]
  selectedPreset: number | null
  onSelectPreset: (preset: PresetAmount) => void
  topupAmount: number
  onTopupAmountChange: (amount: number) => void
  paymentAmount: number
  calculating: boolean
  onPaymentMethodSelect: (method: PaymentMethod) => void
  paymentLoading: string | null
  redemptionCode: string
  onRedemptionCodeChange: (code: string) => void
  onRedeem: () => void
  redeeming: boolean
  topupLink?: string
  loading?: boolean
  priceRatio?: number
  usdExchangeRate?: number
  onOpenBilling?: () => void
  creemProducts?: CreemProduct[]
  enableCreemTopup?: boolean
  onCreemProductSelect?: (product: CreemProduct) => void
  enableWaffoTopup?: boolean
  waffoPayMethods?: WaffoPayMethod[]
  waffoMinTopup?: number
  onWaffoMethodSelect?: (method: WaffoPayMethod, index: number) => void
  enableWaffoPancakeTopup?: boolean
}

export function RechargeFormCard({
  topupInfo,
  presetAmounts,
  selectedPreset,
  onSelectPreset,
  topupAmount,
  onTopupAmountChange,
  paymentAmount,
  calculating,
  onPaymentMethodSelect,
  paymentLoading,
  redemptionCode,
  onRedemptionCodeChange,
  onRedeem,
  redeeming,
  topupLink,
  loading,
  priceRatio = 1,
  usdExchangeRate = 1,
  onOpenBilling,
  creemProducts,
  enableCreemTopup,
  onCreemProductSelect,
  enableWaffoTopup,
  waffoPayMethods,
  waffoMinTopup,
  onWaffoMethodSelect,
  enableWaffoPancakeTopup,
}: RechargeFormCardProps) {
  const { t } = useTranslation()
  const [localAmount, setLocalAmount] = useState(topupAmount.toString())

  useEffect(() => {
    // Empty string must survive, otherwise the field can never be cleared
    setLocalAmount((prev) =>
      topupAmount === 0 &&
      (prev === '' || !Number.isSafeInteger(Number(prev)) || Number(prev) < 0)
        ? prev
        : topupAmount.toString()
    )
  }, [topupAmount])

  const handleAmountChange = (value: string) => {
    setLocalAmount(value)
    if (topupInfo?.amount_in_cny) {
      const n = Number(value)
      onTopupAmountChange(Number.isSafeInteger(n) && n >= 0 ? n : 0)
      return
    }
    const numValue = Number.parseInt(value) || 0
    if (numValue >= 0) {
      onTopupAmountChange(numValue)
    }
  }

  const hasConfigurableTopup =
    topupInfo?.enable_online_topup ||
    topupInfo?.enable_stripe_topup ||
    enableWaffoTopup ||
    enableWaffoPancakeTopup
  const hasAnyTopup = hasConfigurableTopup || enableCreemTopup
  const hasStandardPaymentMethods =
    Array.isArray(topupInfo?.pay_methods) && topupInfo.pay_methods.length > 0
  const hasWaffoPaymentMethods =
    Array.isArray(waffoPayMethods) && waffoPayMethods.length > 0
  const minTopup = getMinTopupAmount(topupInfo)

  const cny = topupInfo?.amount_in_cny
  const compact = cny || topupInfo?.membership
  const maxTopup = cny ? (topupInfo?.max_topup ?? 5000) : undefined
  const invalid =
    !!cny &&
    (!Number.isSafeInteger(topupAmount) ||
      topupAmount < minTopup ||
      topupAmount > (maxTopup ?? 5000))

  if (loading) {
    return (
      <Card data-card-hover='false' className='gap-0 overflow-hidden py-0'>
        <CardHeader className='border-b p-3 !pb-3 sm:p-5 sm:!pb-5'>
          <Skeleton className='h-6 w-32' />
          <Skeleton className='mt-2 h-4 w-48' />
        </CardHeader>
        <CardContent className='space-y-4 p-3 sm:space-y-6 sm:p-5'>
          <div className='space-y-4 sm:space-y-6'>
            {/* Preset Amounts Skeleton */}
            <div className='space-y-3'>
              <Skeleton className='h-3 w-16' />
              <div className='grid grid-cols-2 gap-3 sm:grid-cols-4'>
                {Array.from({ length: 8 }, (_, index) => `preset-${index}`).map(
                  (key) => (
                    <Skeleton key={key} className='h-[72px] rounded-lg' />
                  )
                )}
              </div>
            </div>

            {/* Custom Amount Input Skeleton */}
            <div className='space-y-3'>
              <Skeleton className='h-3 w-28' />
              <Skeleton className='h-[42px] w-full' />
            </div>

            {/* Payment Methods Skeleton */}
            <div className='space-y-3'>
              <Skeleton className='h-3 w-32' />
              <div className='flex flex-wrap gap-3'>
                {['primary', 'secondary', 'tertiary'].map((key) => (
                  <Skeleton key={key} className='h-10 w-24 rounded-lg' />
                ))}
              </div>
            </div>
          </div>

          {/* Redemption Code Section Skeleton */}
          <div className='space-y-3 border-t pt-8'>
            <Skeleton className='h-3 w-24' />
            <div className='flex gap-2'>
              <Skeleton className='h-10 flex-1' />
              <Skeleton className='h-10 w-20' />
            </div>
          </div>
        </CardContent>
      </Card>
    )
  }

  return (
    <TitledCard
      title={t('Add Funds')}
      description={
        compact ? undefined : t('Choose an amount and payment method')
      }
      headerClassName={
        compact
          ? '[@media(max-height:500px)]:!p-2 [&>div]:justify-between [&>div]:flex-row [&>div]:items-center [&>div>div:last-child]:w-auto'
          : undefined
      }
      icon={<WalletCards className='h-4 w-4' />}
      iconTone='success'
      disableHoverEffect
      action={
        onOpenBilling ? (
          <Button
            variant='outline'
            size='sm'
            onClick={onOpenBilling}
            className='h-auto min-h-9 gap-2 whitespace-normal'
          >
            <Receipt className='h-4 w-4' />
            {t('My top-ups')}
          </Button>
        ) : null
      }
      contentClassName={
        compact
          ? cn(
              'space-y-3 [@media(min-width:700px)_and_(max-height:500px)]:p-2',
              topupInfo?.membership &&
                '[@media(min-width:700px)_and_(max-height:500px)]:grid [@media(min-width:700px)_and_(max-height:500px)]:grid-cols-[minmax(170px,1fr)_minmax(0,2.5fr)] [@media(min-width:700px)_and_(max-height:500px)]:gap-2 [@media(min-width:700px)_and_(max-height:500px)]:items-start'
            )
          : 'space-y-4 sm:space-y-6'
      }
    >
      <Membership
        membership={
          topupInfo?.fixed_amounts ? undefined : topupInfo?.membership
        }
        amount={invalid ? 0 : topupAmount}
        min={minTopup}
        max={maxTopup}
        onUpgrade={
          cny && hasConfigurableTopup ? onTopupAmountChange : undefined
        }
      />
      {topupInfo?.fixed_amounts && <FixedTopup info={topupInfo} />}
      {!topupInfo?.fixed_amounts && topupInfo?.fde_stripe_mode && (
        <StripeTopupFrame mode={topupInfo.fde_stripe_mode} />
      )}
      {/* Online Topup Section */}
      {!topupInfo?.fixed_amounts && hasAnyTopup ? (
        <div
          className={cn(
            'flex flex-col gap-4 sm:gap-6',
            compact && 'gap-3 sm:gap-3 [@media(max-height:680px)]:gap-2',
            cny &&
              presetAmounts.length > 0 &&
              '[@media(min-width:700px)_and_(max-height:500px)]:grid [@media(min-width:700px)_and_(max-height:500px)]:grid-cols-[minmax(0,1fr)_minmax(0,1.1fr)] [@media(min-width:700px)_and_(max-height:500px)]:items-start [@media(min-width:700px)_and_(max-height:500px)]:[&>div:first-child]:row-span-2'
          )}
        >
          {hasConfigurableTopup && (
            <>
              {presetAmounts.length > 0 && (
                <div
                  className={
                    topupInfo?.membership && !cny
                      ? 'order-last space-y-2.5'
                      : 'space-y-2.5 sm:space-y-3'
                  }
                >
                  <Label
                    className={cn(
                      'text-muted-foreground text-xs font-medium tracking-wider uppercase',
                      cny && '[@media(max-height:680px)]:sr-only'
                    )}
                  >
                    {t('Amount')}
                  </Label>
                  <div
                    className={
                      cny
                        ? 'grid grid-cols-3 gap-1.5 sm:gap-2'
                        : 'grid grid-cols-2 gap-1.5 sm:gap-3 md:grid-cols-4'
                    }
                  >
                    {presetAmounts.map((preset) => {
                      if (cny && topupInfo) {
                        const preview = previewMembership(
                          topupInfo.membership,
                          preset.value
                        )
                        return (
                          <Button
                            key={preset.value}
                            variant='outline'
                            aria-pressed={selectedPreset === preset.value}
                            onClick={() => onSelectPreset(preset)}
                            className='aria-pressed:border-primary aria-pressed:bg-primary/10 h-auto min-h-12 min-w-0 flex-col gap-0.5 rounded-lg px-1 py-1 text-center whitespace-normal'
                          >
                            <span className='text-base font-semibold'>
                              ¥{formatNumber(preset.value)}
                            </span>
                            {preview && (
                              <span className='text-xs text-emerald-700 dark:text-emerald-400'>
                                +{formatWalletQuota(preview.bonus)}
                              </span>
                            )}
                            {preset.value === 100 && (
                              <span className='text-primary max-w-full text-xs wrap-anywhere'>
                                {t('Recommended')}
                              </span>
                            )}
                          </Button>
                        )
                      }
                      const discount =
                        preset.discount ||
                        topupInfo?.discount?.[preset.value] ||
                        1.0
                      const {
                        displayValue,
                        actualPrice,
                        savedAmount,
                        hasDiscount,
                      } = calculatePresetPricing(
                        preset.value,
                        priceRatio,
                        discount,
                        usdExchangeRate
                      )
                      return (
                        <Button
                          key={preset.value}
                          variant='outline'
                          className={cn(
                            'flex min-h-16 flex-col items-start rounded-lg px-3 py-2.5 text-left whitespace-normal sm:min-h-[72px] sm:p-4',
                            selectedPreset === preset.value
                              ? 'border-foreground bg-foreground/5 dark:border-foreground dark:bg-foreground/10'
                              : 'border-muted'
                          )}
                          onClick={() => onSelectPreset(preset)}
                        >
                          <div className='flex w-full items-center justify-between'>
                            <div className='text-base font-semibold sm:text-lg'>
                              {topupInfo?.amount_in_cny
                                ? formatCurrency(displayValue)
                                : formatNumber(displayValue)}
                            </div>
                            {hasDiscount && (
                              <div className='text-xs font-medium text-green-600'>
                                {getDiscountLabel(discount, t)}
                              </div>
                            )}
                          </div>
                          <div className='text-muted-foreground mt-1.5 w-full text-xs sm:mt-2'>
                            {hasDiscount && savedAmount > 0 ? (
                              <Trans
                                t={t}
                                i18nKey='Pay {{amount}} <savings>• Save {{saved}}</savings>'
                                values={{
                                  amount: formatCurrency(actualPrice),
                                  saved: formatCurrency(savedAmount),
                                }}
                                components={{
                                  savings: <span className='text-green-600' />,
                                }}
                              />
                            ) : (
                              t('Pay {{amount}}', {
                                amount: formatCurrency(actualPrice),
                              })
                            )}
                          </div>
                        </Button>
                      )
                    })}
                  </div>
                </div>
              )}

              <div className='space-y-2.5 sm:space-y-3'>
                <Label
                  htmlFor='topup-amount'
                  className='text-muted-foreground text-xs font-medium tracking-wider uppercase'
                >
                  {t('Custom Amount')}
                  {cny && (
                    <span className={invalid ? 'text-destructive' : undefined}>
                      ¥{formatNumber(minTopup)}–{formatNumber(maxTopup ?? 5000)}
                    </span>
                  )}
                </Label>
                <div className='grid grid-cols-[minmax(0,1fr)_minmax(110px,0.55fr)] gap-2 lg:grid-cols-[minmax(0,1fr)_auto] lg:items-center'>
                  <Input
                    id='topup-amount'
                    type='number'
                    value={localAmount}
                    onChange={(e) => handleAmountChange(e.target.value)}
                    min={minTopup}
                    max={maxTopup}
                    step={1}
                    aria-invalid={invalid || undefined}
                    placeholder={t('Minimum {{amount}}', { amount: minTopup })}
                    className='h-9 text-base sm:h-10 sm:text-lg'
                  />
                  <div className='bg-muted/30 flex min-h-9 flex-wrap items-center justify-center gap-2 rounded-md border px-2 lg:min-w-52'>
                    <span className='text-muted-foreground text-xs [@media(max-height:500px)]:sr-only [@media(max-width:500px)]:sr-only'>
                      {t('Amount to pay:')}
                    </span>
                    {calculating ? (
                      <Skeleton className='h-5 w-16' />
                    ) : (
                      <span className='text-sm font-semibold'>
                        {cny && paymentAmount > 0 && (
                          <span
                            aria-hidden
                            className='hidden [@media(max-height:500px)]:inline [@media(max-width:500px)]:inline'
                          >
                            ={' '}
                          </span>
                        )}
                        {cny && paymentAmount <= 0
                          ? '—'
                          : formatCurrency(paymentAmount)}
                      </span>
                    )}
                  </div>
                </div>
              </div>

              <div className='space-y-2.5 sm:space-y-3'>
                <Label
                  className={cn(
                    'text-muted-foreground text-xs font-medium tracking-wider uppercase',
                    cny && '[@media(max-height:680px)]:sr-only'
                  )}
                >
                  {t('Payment Method')}
                </Label>
                {hasStandardPaymentMethods ? (
                  <div className='grid grid-cols-2 gap-1.5 sm:gap-3 lg:grid-cols-3'>
                    {topupInfo?.pay_methods?.map((method) => {
                      const minTopup = Math.max(
                        method.min_topup || 0,
                        getMinTopupAmount(topupInfo)
                      )
                      const unavailable = !!(
                        cny &&
                        topupInfo &&
                        !canPayCNY(topupInfo, topupAmount, method)
                      )
                      const disabled = minTopup > topupAmount || unavailable
                      const disabledReason =
                        minTopup > topupAmount
                          ? t('Minimum topup amount: {{amount}}', {
                              amount: minTopup,
                            })
                          : undefined
                      const reason =
                        disabledReason ??
                        (unavailable ? t('Not available') : undefined)
                      const disabledLabel =
                        minTopup > topupAmount
                          ? `${t('Minimum:')} ${minTopup}`
                          : undefined

                      const button = (
                        <Button
                          key={method.type}
                          variant='outline'
                          onClick={() => onPaymentMethodSelect(method)}
                          disabled={disabled || !!paymentLoading}
                          title={reason}
                          aria-label={
                            reason ? `${method.name}. ${reason}` : method.name
                          }
                          className='h-auto min-h-14 min-w-0 justify-start gap-2 rounded-lg px-3 py-2 text-left [@media(max-height:500px)]:gap-1 [@media(max-height:500px)]:px-1 [@media(max-height:680px)]:min-h-11'
                        >
                          {paymentLoading === method.type ? (
                            <Loader2 className='h-4 w-4 animate-spin' />
                          ) : (
                            getPaymentIcon(
                              method.type,
                              'h-4 w-4',
                              method.icon,
                              method.name
                            )
                          )}
                          <span className='flex min-w-0 flex-col items-start gap-0.5'>
                            <span className='max-w-full wrap-anywhere whitespace-normal'>
                              {method.name}
                            </span>
                            {disabledLabel && (
                              <span className='text-muted-foreground max-w-full truncate text-[11px] leading-4 font-normal'>
                                {disabledLabel}
                              </span>
                            )}
                          </span>
                        </Button>
                      )

                      return disabled ? (
                        <TooltipProvider key={method.type}>
                          <Tooltip>
                            <TooltipTrigger render={button} />
                            <TooltipContent>{reason}</TooltipContent>
                          </Tooltip>
                        </TooltipProvider>
                      ) : (
                        button
                      )
                    })}
                  </div>
                ) : null}
                {!hasStandardPaymentMethods && !hasWaffoPaymentMethods && (
                  <Alert>
                    <AlertDescription>
                      {t(
                        'No payment methods available. Please contact administrator.'
                      )}
                    </AlertDescription>
                  </Alert>
                )}
              </div>

              {enableWaffoTopup &&
                hasWaffoPaymentMethods &&
                onWaffoMethodSelect && (
                  <div className='space-y-2.5 sm:space-y-3'>
                    <Label className='text-muted-foreground text-xs font-medium tracking-wider uppercase'>
                      {t('Waffo Payment')}
                    </Label>
                    <div className='grid grid-cols-2 gap-1.5 sm:gap-3 lg:grid-cols-3'>
                      {waffoPayMethods?.map((method, index) => {
                        const loadingKey = `waffo-${index}`
                        const methodKey = `${method.payMethodType ?? 'unknown'}-${method.payMethodName ?? method.name}`
                        const waffoMin = waffoMinTopup || 0
                        const belowMin = waffoMin > topupAmount || invalid
                        const disabledReason =
                          waffoMin > topupAmount
                            ? t('Minimum topup amount: {{amount}}', {
                                amount: waffoMin,
                              })
                            : undefined
                        const disabledLabel =
                          waffoMin > topupAmount
                            ? `${t('Minimum:')} ${waffoMin}`
                            : undefined

                        let methodIcon = getPaymentIcon('waffo')
                        if (paymentLoading === loadingKey) {
                          methodIcon = (
                            <Loader2 className='h-4 w-4 animate-spin' />
                          )
                        } else if (method.icon) {
                          methodIcon = (
                            <img
                              src={method.icon}
                              alt={method.name}
                              className='h-4 w-4 object-contain'
                            />
                          )
                        }

                        const button = (
                          <Button
                            key={methodKey}
                            variant='outline'
                            onClick={() => onWaffoMethodSelect(method, index)}
                            disabled={belowMin || !!paymentLoading}
                            title={disabledReason}
                            aria-label={
                              disabledReason
                                ? `${method.name}. ${disabledReason}`
                                : method.name
                            }
                            className='h-auto min-h-14 min-w-0 justify-start gap-2 rounded-lg px-3 py-2 text-left [@media(max-height:500px)]:gap-1 [@media(max-height:500px)]:px-1 [@media(max-height:680px)]:min-h-11'
                          >
                            {methodIcon}
                            <span className='flex min-w-0 flex-col items-start gap-0.5'>
                              <span className='max-w-full wrap-anywhere whitespace-normal'>
                                {method.name}
                              </span>
                              {disabledLabel && (
                                <span className='text-muted-foreground max-w-full truncate text-[11px] leading-4 font-normal'>
                                  {disabledLabel}
                                </span>
                              )}
                            </span>
                          </Button>
                        )

                        return belowMin ? (
                          <TooltipProvider key={methodKey}>
                            <Tooltip>
                              <TooltipTrigger render={button} />
                              <TooltipContent>{disabledReason}</TooltipContent>
                            </Tooltip>
                          </TooltipProvider>
                        ) : (
                          button
                        )
                      })}
                    </div>
                  </div>
                )}
            </>
          )}
        </div>
      ) : (
        !topupInfo?.fixed_amounts &&
        !topupInfo?.fde_stripe_mode && (
          <Alert>
            <AlertDescription>
              {t(
                'Online topup is not enabled. Please use redemption code or contact administrator.'
              )}
            </AlertDescription>
          </Alert>
        )
      )}

      {/* Creem Products Section */}
      {enableCreemTopup &&
        Array.isArray(creemProducts) &&
        creemProducts.length > 0 &&
        onCreemProductSelect && (
          <div className='space-y-2.5 border-t pt-4 sm:space-y-3 sm:pt-6'>
            <Label className='text-muted-foreground text-xs font-medium tracking-wider uppercase'>
              {t('Creem Payment')}
            </Label>
            <CreemProductsSection
              products={creemProducts}
              onProductSelect={onCreemProductSelect}
            />
          </div>
        )}

      {/* Redemption Code Section */}
      <div className='space-y-2.5 border-t pt-4 sm:space-y-3 sm:pt-6'>
        <div className='flex items-center gap-2'>
          <IconBadge tone='warning' size='xs'>
            <Gift />
          </IconBadge>
          <Label
            htmlFor='redemption-code'
            className='text-muted-foreground text-xs font-medium tracking-wider uppercase'
          >
            {t('Have a Code?')}
          </Label>
        </div>
        <div className='grid grid-cols-[minmax(0,1fr)_auto] gap-2'>
          <Input
            id='redemption-code'
            value={redemptionCode}
            onChange={(e) => onRedemptionCodeChange(e.target.value)}
            placeholder={t('Enter your redemption code')}
            className='h-9 min-w-0'
          />
          <Button
            onClick={onRedeem}
            disabled={redeeming}
            variant='outline'
            className='h-9 px-4'
          >
            {redeeming && <Loader2 className='mr-2 h-4 w-4 animate-spin' />}
            {t('Redeem')}
          </Button>
        </div>
        {topupLink && (
          <p className='text-muted-foreground text-xs'>
            {t('Need a redemption code?')}{' '}
            <a
              href={topupLink}
              target='_blank'
              rel='noopener noreferrer'
              className='inline-flex items-center gap-1 underline-offset-4 hover:underline'
            >
              {t('Get one here')}
              <ExternalLink className='h-3 w-3' />
            </a>
          </p>
        )}
      </div>
    </TitledCard>
  )
}
