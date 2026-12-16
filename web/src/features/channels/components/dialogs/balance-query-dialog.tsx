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
import { useQueryClient } from '@tanstack/react-query'
import { Loader2, RefreshCw, DollarSign } from 'lucide-react'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import {
  CodeBlock,
  CodeBlockCopyButton,
} from '@/components/ai-elements/code-block'
import { Dialog } from '@/components/dialog'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { IconBadge } from '@/components/ui/icon-badge'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { toIntlLocale } from '@/i18n/languages'
import {
  ADMIN_PERMISSION_ACTIONS,
  ADMIN_PERMISSION_RESOURCES,
  hasPermission,
} from '@/lib/admin-permissions'
import { formatTimestampToDate } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { createServerError } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { getCodexUsage, updateChannelBalance } from '../../api'
import { CHANNEL_TYPE_TASK_PLUGIN } from '../../constants'
import { channelsQueryKeys, isChannelEnabled } from '../../lib'
import { formatChannelBalanceSummary } from '../../lib/channel-balance'
import { ChannelBalanceDetails } from '../channel-balance-details'
import { useChannels } from '../channels-provider'
import { BalanceWalletSettings } from './balance-wallet-settings'
import {
  CodexUsageDialog,
  type CodexUsageDialogData,
} from './codex-usage-dialog'

type BalanceQueryDialogProps = {
  initialTab?: 'balance' | 'platform'
  initialRawResponse?: string
  open: boolean
  onOpenChange: (open: boolean) => void
}

export function BalanceQueryDialog(props: BalanceQueryDialogProps) {
  const { t, i18n } = useTranslation()
  const { currentRow, setCurrentRow } = useChannels()
  const queryClient = useQueryClient()
  const [isQuerying, setIsQuerying] = useState(false)
  const [balance, setBalance] = useState<number | null>(null)
  const [balanceUpdatedTime, setBalanceUpdatedTime] = useState<number | null>(
    null
  )
  const [rawResponse, setRawResponse] = useState<string | null>(
    props.initialRawResponse ?? null
  )
  const [codexUsageResponse, setCodexUsageResponse] =
    useState<CodexUsageDialogData | null>(null)

  const isCodex = currentRow?.type === 57
  const user = useAuthStore((s) => s.auth.user)
  const canConfigure =
    currentRow?.type !== CHANNEL_TYPE_TASK_PLUGIN &&
    hasPermission(
      user,
      ADMIN_PERMISSION_RESOURCES.CHANNEL,
      ADMIN_PERMISSION_ACTIONS.SENSITIVE_WRITE
    )
  const [requestedTab, setTab] = useState<string>(props.initialTab ?? 'balance')

  const handleQueryCodexUsage = async () => {
    const row = currentRow
    if (!row) return
    setIsQuerying(true)
    try {
      const res = await getCodexUsage(row.id)
      if (!res.success) {
        throw createServerError(res, t('Failed to fetch usage'))
      }
      setCodexUsageResponse(res)
    } catch (error: unknown) {
      handleServerError(error, t('Failed to fetch usage'))
    } finally {
      setIsQuerying(false)
    }
  }

  useEffect(() => {
    if (!isCodex) return
    if (!props.open) return
    handleQueryCodexUsage()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [props.open, isCodex])

  if (!currentRow) return null

  const enabled = isChannelEnabled(currentRow)
  const tab = !enabled && requestedTab === 'balance' ? 'settings' : requestedTab
  const base = URL.parse(currentRow.base_url ?? '')
  const hasPlatform =
    canConfigure &&
    !currentRow.channel_info.is_multi_key &&
    [1, 8, 14, 24, 59, 60].includes(currentRow.type) &&
    base?.protocol === 'https:' &&
    !base.port &&
    !base.username &&
    !base.password &&
    base.pathname === '/' &&
    !base.search &&
    !base.hash

  const handleQueryBalance = async () => {
    setIsQuerying(true)
    try {
      const response = await updateChannelBalance(currentRow.id)
      if (response.success && response.balance !== undefined) {
        const newBalance = response.balance
        const now = Math.floor(Date.now() / 1000)

        setBalance(newBalance)
        setBalanceUpdatedTime(now)
        toast.success(t('Balance updated successfully'))

        // Update currentRow immediately with new balance and timestamp
        setCurrentRow({
          ...currentRow,
          balance: newBalance,
          balance_updated_time: now,
          balance_detail: response.balance_detail ?? currentRow.balance_detail,
        })

        // Invalidate queries to refresh the table
        await queryClient.invalidateQueries({
          queryKey: channelsQueryKeys.lists(),
        })
        setRawResponse(null)
      } else if (response.success && response.raw_response !== undefined) {
        setRawResponse(response.raw_response)
      } else {
        handleServerError(response, t('Failed to query balance'))
      }
    } catch (error: unknown) {
      handleServerError(error, t('Failed to query balance'))
    } finally {
      setIsQuerying(false)
    }
  }

  const handleClose = () => {
    setTab('balance')
    setBalance(null)
    setBalanceUpdatedTime(null)
    setRawResponse(null)
    setCodexUsageResponse(null)
    props.onOpenChange(false)
  }

  // The detail is the upstream's own currency and limits, kept on the row.
  const formatBalance = (bal: number) =>
    formatChannelBalanceSummary(currentRow.balance_detail, bal, {
      digitsLarge: 2,
      digitsSmall: 4,
      abbreviate: false,
      locale: toIntlLocale(i18n.resolvedLanguage || i18n.language),
    })

  const formatDate = (timestamp: number) => {
    if (!timestamp) return t('Never')
    return formatTimestampToDate(timestamp)
  }

  if (isCodex) {
    return (
      <CodexUsageDialog
        open={props.open}
        onOpenChange={(v) => {
          if (!v) handleClose()
        }}
        channelName={currentRow.name}
        channelId={currentRow.id}
        response={codexUsageResponse}
        onRefresh={handleQueryCodexUsage}
        isRefreshing={isQuerying}
      />
    )
  }

  const channelTitle = enabled ? t('Query Balance') : t('Balance settings')
  return (
    <Dialog
      open={props.open}
      onOpenChange={handleClose}
      title={tab === 'platform' ? t('Platform settings') : channelTitle}
      description={
        <span className='block truncate' title={currentRow.name}>
          {currentRow.name}
        </span>
      }
      contentHeight='auto'
      contentClassName='gap-2 p-4 sm:max-w-xl sm:p-5 sm:landscape:max-w-3xl sm:landscape:p-3'
      headerClassName='flex-row items-center gap-2 pr-6'
      titleClassName='max-w-[75%] shrink-0 break-words'
      descriptionClassName='min-w-0'
      bodyClassName='min-w-0'
    >
      <Tabs value={tab} onValueChange={(v) => setTab(String(v))}>
        {canConfigure && (enabled || hasPlatform) && (
          <TabsList variant='line' className='w-full pointer-coarse:min-h-11'>
            {enabled && (
              <TabsTrigger value='balance'>
                {hasPlatform ? t('Balance') : t('Current Balance')}
              </TabsTrigger>
            )}
            <TabsTrigger value='settings' disabled={isQuerying}>
              {hasPlatform ? t('Channel') : t('Balance settings')}
            </TabsTrigger>
            {hasPlatform && (
              <TabsTrigger value='platform' disabled={isQuerying}>
                {t('Platform')}
              </TabsTrigger>
            )}
          </TabsList>
        )}
        {canConfigure && (
          <TabsContent value='settings'>
            {props.open && tab === 'settings' && (
              <BalanceWalletSettings
                key={currentRow.id}
                channel={currentRow}
                onSaved={(result) => {
                  setRawResponse(null)
                  setBalance(null)
                  setBalanceUpdatedTime(null)
                  setCurrentRow({
                    ...currentRow,
                    balance: result?.currency === 'USD' ? result.amount : 0,
                    balance_detail: result,
                    balance_updated_time: result?.checked_at ?? 0,
                  })
                  setTab('balance')
                  toast.success(t('Settings saved'))
                  void queryClient.invalidateQueries({
                    queryKey: channelsQueryKeys.lists(),
                  })
                }}
              />
            )}
          </TabsContent>
        )}
        {hasPlatform && (
          <TabsContent value='platform'>
            {props.open && tab === 'platform' && (
              <BalanceWalletSettings
                key={currentRow.id}
                platform
                channel={currentRow}
                onSaved={() => {
                  setRawResponse(null)
                  setTab('balance')
                  toast.success(t('Settings saved'))
                }}
              />
            )}
          </TabsContent>
        )}
        {enabled && (
          <TabsContent value='balance' className='space-y-4 py-2'>
            {rawResponse !== null ? (
              <>
                <Alert>
                  <AlertTitle>
                    {t('Balance response not recognized')}
                  </AlertTitle>
                  <AlertDescription>
                    {t(
                      'The upstream response is valid JSON, but it does not match the OpenAI credit_summary format. The channel balance was not updated.'
                    )}
                  </AlertDescription>
                </Alert>
                <CodeBlock
                  code={rawResponse}
                  language='json'
                  maxExpandedLines={24}
                  showLineNumbers
                  title={t('Upstream JSON response')}
                >
                  <CodeBlockCopyButton />
                </CodeBlock>
              </>
            ) : (
              <>
                {/* Current Balance Display */}
                <div className='bg-muted/50 rounded-lg border p-4'>
                  <div className='text-muted-foreground mb-2 flex items-center gap-2 text-sm'>
                    <IconBadge tone='success' size='xs'>
                      <DollarSign />
                    </IconBadge>
                    <span>{t('Current Balance')}</span>
                    {currentRow.balance_detail?.wallet_name && (
                      <span className='truncate'>
                        {currentRow.balance_detail.wallet_name}
                      </span>
                    )}
                  </div>
                  <div className='text-2xl font-bold'>
                    {balance === null &&
                    !currentRow.balance_updated_time &&
                    !currentRow.balance_detail &&
                    !currentRow.balance
                      ? '—'
                      : formatBalance(balance ?? currentRow.balance)}
                  </div>
                  <ChannelBalanceDetails
                    result={currentRow.balance_detail}
                    className='mt-2'
                  />
                  <div className='text-muted-foreground mt-2 text-xs'>
                    {t('Last updated:')}{' '}
                    {formatDate(
                      balanceUpdatedTime ?? currentRow.balance_updated_time
                    )}
                  </div>
                </div>
              </>
            )}

            {/* Balance Update Button */}
            <Button
              className='w-full'
              onClick={handleQueryBalance}
              disabled={isQuerying}
            >
              {isQuerying && <Loader2 className='mr-2 h-4 w-4 animate-spin' />}
              {!isQuerying && <RefreshCw className='mr-2 h-4 w-4' />}
              {isQuerying ? t('Querying...') : t('Update Balance')}
            </Button>
          </TabsContent>
        )}
      </Tabs>
    </Dialog>
  )
}
