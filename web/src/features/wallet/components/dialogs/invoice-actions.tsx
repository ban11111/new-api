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
import { zodResolver } from '@hookform/resolvers/zod'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useId, useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { api } from '@/lib/api'
import { handleServerError } from '@/lib/handle-server-error'
import { requireServerSuccess } from '@/lib/server-error-message'

import { invoiceSchema, type InvoiceFields } from '../../lib/invoice'
import type { InvoiceInfo, TopupRecord } from '../../types'

interface Props {
  order: TopupRecord
  info: InvoiceInfo
  admin: boolean
  compact?: boolean
  refresh: () => Promise<void>
}

async function downloadInvoice(id: number) {
  const response = await api.get<Blob>(`/api/user/topup/${id}/invoice/pdf`, {
    responseType: 'blob',
  })
  if (response.data.type.split(';')[0] !== 'application/pdf') {
    throw new Error('Could not process invoice')
  }
  const url = URL.createObjectURL(response.data)
  const link = document.createElement('a')
  link.href = url
  link.download =
    /filename="([\w.-]+)"/.exec(
      response.headers['content-disposition'] ?? ''
    )?.[1] ?? 'Invoice.pdf'
  link.click()
  setTimeout(() => URL.revokeObjectURL(url), 30000)
}

export function InvoiceActions(props: Props) {
  const { t } = useTranslation()
  const [mode, setMode] = useState<'review' | 'adjust' | null>(null)
  const { info, admin } = props
  const pending = info.state === 'pending'
  const download = useMutation({
    mutationFn: () => downloadInvoice(props.order.id),
    onError: (err) => handleServerError(err, t('Could not process invoice')),
  })
  let action = t('Create invoice')
  if (info.state === 'verify') action = t('Request verification')
  if (info.number) action = t('Change billing name')
  if (admin) {
    action = info.number ? t('Review name change') : t('Verify payment')
  }
  return (
    <div
      className={
        props.compact
          ? 'flex justify-end text-sm'
          : 'mt-2 flex flex-wrap items-center gap-2 text-sm @lg:col-span-full'
      }
    >
      {info.number && !admin && (
        <Button
          size='sm'
          className='min-h-9'
          variant='outline'
          disabled={download.isPending}
          onClick={() => download.mutate()}
        >
          {props.compact ? t('Download invoice') : t('Download PDF')}
        </Button>
      )}
      {!(props.compact && info.number) &&
        (pending && !admin ? (
          <span role='status'>
            {t('Pending review')}
            {!props.compact && <> · {info.requested}</>}
          </span>
        ) : (
          (!admin || pending) && (
            <Button
              className='h-auto min-h-9 whitespace-normal'
              variant={admin ? 'default' : 'outline'}
              size='sm'
              onClick={() => setMode('review')}
            >
              {action}
            </Button>
          )
        ))}
      {!props.compact && info.reason && (
        <span className='text-destructive'>
          {t('Rejected')} · {info.reason}
        </span>
      )}
      {admin && info.payment && (
        <Button
          className='min-h-9'
          variant='outline'
          size='sm'
          onClick={() => setMode('adjust')}
        >
          {t('Update payment status')}
        </Button>
      )}
      {mode && (
        <InvoiceDialog
          {...props}
          adjust={mode === 'adjust'}
          title={mode === 'adjust' ? t('Update payment status') : action}
          close={() => setMode(null)}
        />
      )}
    </div>
  )
}

function InvoiceDialog(
  props: Props & { title: string; close: () => void; adjust: boolean }
) {
  const { t } = useTranslation()
  const { info, admin, order, adjust } = props
  const id = useId()
  const [reject, setReject] = useState(false)
  const verify = admin && !info.number
  const client = useQueryClient()
  const issue = !admin && info.state === 'ready'
  const form = useForm<InvoiceFields>({
    resolver: zodResolver(invoiceSchema),
    shouldUnregister: true,
    defaultValues: adjust
      ? {
          refunded: info.payment?.refunded,
          held: info.payment?.held,
          charged_back: info.payment?.charged_back,
        }
      : { name: info.name ?? '' },
  })
  const save = useMutation({
    mutationFn: async (values: InvoiceFields) => {
      let path = `${order.id}/invoice`
      if (admin) {
        const kind = verify ? 'verification-requests' : 'name-requests'
        path = `invoice/${kind}/${info.request_id}/decision`
      } else if (info.number) path += '/name-requests'
      else if (info.state === 'verify') path += '/verification-requests'
      let body: Record<string, unknown> = { name: values.name?.trim() }
      if (admin) {
        body = {
          decision: reject ? 'reject' : 'approve',
          reason: values.reason,
        }
        if (verify && !reject) {
          body = {
            ...body,
            ...values,
            currency: values.currency?.toUpperCase(),
            paid_at: Math.floor(
              new Date(values.paid_at ?? '').getTime() / 1000
            ),
          }
        }
      }
      if (adjust) {
        path = `${order.id}/invoice/adjustments`
        body = { ...values, version: info.version }
      }
      const response = await api.post(`/api/user/topup/${path}`, body)
      requireServerSuccess(response.data)
      if (issue) await downloadInvoice(order.id)
    },
    onSuccess: () => {
      if (!issue) {
        toast.success(admin ? t('Review saved') : t('Request submitted'))
      }
      props.close()
      void props.refresh()
      if (!props.compact) {
        void client.invalidateQueries({ queryKey: ['wallet', 'recent-topups'] })
      }
    },
    onError: (error) =>
      handleServerError(error, t('Could not process invoice')),
  })
  const primary = [
    ['paid', t('Amount paid')],
    ['currency', t('Currency (ISO)')],
    ['paid_at', t('Payment time (local)')],
    ['credits', t('Purchased credits')],
    ['evidence', t('Payment evidence reference')],
  ] as const
  const adjustments = [
    ['refunded', t('Refunded')],
    ['held', t('Under dispute')],
    ['charged_back', t('Chargeback')],
  ] as const
  function renderField([key, label]:
    | (typeof primary)[number]
    | (typeof adjustments)[number]) {
    const wide = key === 'paid_at' || (adjust && key === 'evidence')
    return (
      <div
        key={key}
        className={wide ? 'col-span-2 min-w-0 space-y-1' : 'min-w-0 space-y-1'}
      >
        <Label htmlFor={`${id}${key}`}>{label}</Label>
        <Input
          className='min-w-0'
          id={`${id}${key}`}
          type={key === 'paid_at' ? 'datetime-local' : 'text'}
          step={key === 'paid_at' ? 1 : undefined}
          maxLength={key === 'evidence' ? 150 : 24}
          required={
            adjust || !['refunded', 'held', 'charged_back'].includes(key)
          }
          {...form.register(key)}
        />
      </div>
    )
  }
  let submit = t('Submit request')
  if (issue) submit = t('Download PDF')
  if (admin) submit = reject ? t('Reject') : t('Approve')
  if (adjust) submit = t('Save changes')
  return (
    <Dialog
      open
      onOpenChange={(v) => {
        if (!v && !save.isPending) props.close()
      }}
      title={props.title}
      description={
        <span className='block wrap-anywhere'>{order.trade_no}</span>
      }
      contentClassName='gap-3 sm:max-w-lg [@media(max-height:500px)]:max-w-3xl [@media(max-height:500px)]:gap-2 [@media(max-height:500px)]:p-3'
      footerClassName='max-sm:flex-row max-sm:justify-end max-sm:flex-wrap'
      footer={
        <>
          {admin && !adjust && (
            <Button
              disabled={save.isPending}
              variant='outline'
              onClick={() => {
                form.clearErrors()
                setReject(!reject)
              }}
            >
              {reject ? t('Back') : t('Reject request')}
            </Button>
          )}
          <Button
            disabled={save.isPending}
            type='submit'
            form={id}
            variant={reject ? 'destructive' : 'default'}
          >
            {submit}
          </Button>
        </>
      }
    >
      <form
        id={id}
        className='space-y-3 wrap-anywhere'
        onSubmit={form.handleSubmit((v) => save.mutate(v))}
      >
        {admin ? (
          <div className='space-y-1'>
            {info.name && (
              <p>
                {t('Current billing name')} · {info.name}
              </p>
            )}
            {adjust ? (
              <p>
                {t(
                  'Enter cumulative amounts in {{currency}}. This only updates the invoice.',
                  { currency: info.payment?.currency }
                )}
              </p>
            ) : (
              <p>
                {t('Requested billing name')} ·{' '}
                <strong>{info.requested}</strong>
              </p>
            )}
          </div>
        ) : (
          <div className='space-y-2'>
            <Label htmlFor={`${id}name`}>
              {t('Full name or company name')}
            </Label>
            <Input
              id={`${id}name`}
              required
              maxLength={100}
              pattern='.*\S.*'
              {...form.register('name')}
            />
            <p className='text-muted-foreground text-sm'>
              {info.state === 'verify'
                ? t(
                    'Payment details need verification. Download the PDF here after approval.'
                  )
                : t('Billing name changes require admin approval.')}
            </p>
          </div>
        )}
        {reject && (
          <div className='space-y-2'>
            <Label htmlFor={`${id}reason`}>{t('Reason for rejection')}</Label>
            <Input
              id={`${id}reason`}
              required
              maxLength={200}
              {...form.register('reason')}
            />
          </div>
        )}
        {(verify || adjust) && !reject && (
          <div className='grid grid-cols-2 gap-2 [@media(max-height:500px)]:grid-cols-4'>
            {(adjust ? [...adjustments, primary[4]] : primary).map(renderField)}
            {verify && (
              <Collapsible className='col-span-full'>
                <CollapsibleTrigger className='flex min-h-9 w-full items-center text-sm underline underline-offset-4'>
                  {t('Refunds and disputes')}
                </CollapsibleTrigger>
                <CollapsibleContent
                  keepMounted
                  className='grid grid-cols-2 gap-2 sm:grid-cols-3'
                >
                  {adjustments.map(renderField)}
                </CollapsibleContent>
              </Collapsible>
            )}
          </div>
        )}
        {Object.keys(form.formState.errors).length > 0 && (
          <p role='alert'>
            {t('Check the invoice details and supported characters')}
          </p>
        )}
      </form>
    </Dialog>
  )
}
