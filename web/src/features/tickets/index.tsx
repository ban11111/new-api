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
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Dialog } from '@/components/dialog'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { SectionPageLayout } from '@/components/layout'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Textarea } from '@/components/ui/textarea'
import { formatCurrency } from '@/features/wallet/lib/format'
import { api } from '@/lib/api'
import { formatNumber, formatTimestamp } from '@/lib/format'
import { ROLE } from '@/lib/roles'
import { requireServerSuccess } from '@/lib/server-error-message'
import { type DashboardUserId, useAuthStore } from '@/stores/auth-store'

type Ticket = {
  id: number
  user_id: number
  subject: string
  status: 'open' | 'answered' | 'closed'
  updated_at: number
}
type Inbox = {
  eligible: boolean
  paid_cents: number
  email: string
  items: Ticket[]
  total: number
  page_size: number
}
type Thread = {
  ticket: Ticket
  messages: { id: number; body: string; staff: boolean; created_at: number }[]
}
type Draft = { body: string; subject?: string }

export function Tickets() {
  const { t } = useTranslation()
  const user = useAuthStore((s) => s.auth.user)
  const [personalOnly, setPersonalOnly] = useState(false)
  const [page, setPage] = useState(1)
  const [active, setActive] = useState<number | 'new'>()
  const admin = (user?.role ?? 0) >= ROLE.ADMIN
  const staff = admin && !personalOnly
  const base = staff ? '/api/admin/tickets' : '/api/tickets'
  const key = [base, user?.id]
  const { data, isPending, isError, refetch } = useQuery({
    queryKey: [...key, 'list', page],
    queryFn: async () =>
      requireServerSuccess((await api.get(base, { params: { page } })).data)
        .data as Inbox,
  })
  const status = {
    open: t('Awaiting reply'),
    answered: t('Answered'),
    closed: t('Closed'),
  }
  return (
    <>
      <SectionPageLayout>
        <SectionPageLayout.Title>
          {t('Support tickets')}
        </SectionPageLayout.Title>
        <SectionPageLayout.Actions>
          {admin && (
            <Button
              size='sm'
              variant='outline'
              onClick={() => {
                setPersonalOnly(!personalOnly)
                setPage(1)
              }}
            >
              {staff ? t('My tickets') : t('All tickets')}
            </Button>
          )}
          {!staff && data?.eligible && (
            <Button size='sm' onClick={() => setActive('new')}>
              {t('New ticket')}
            </Button>
          )}
        </SectionPageLayout.Actions>
        <SectionPageLayout.Content>
          <div className='mx-auto w-full max-w-4xl space-y-4'>
            {!staff && (
              <div className='bg-muted/50 space-y-1 rounded-xl p-4 text-sm'>
                {data && !data.eligible && (
                  <p>
                    {t(
                      'Top up {{amount}} more to reach ¥100 and open a ticket.',
                      {
                        amount: formatCurrency(
                          Math.max(0, 10000 - data.paid_cents) / 100
                        ),
                      }
                    )}{' '}
                    <Link className='font-medium underline' to='/wallet'>
                      {t('Add Funds')}
                    </Link>
                  </p>
                )}
                <p>
                  {t('Payment issues')} ·{' '}
                  <a
                    className='wrap-anywhere underline'
                    href='mailto:support@starlace-ai.com'
                  >
                    support@starlace-ai.com
                  </a>
                </p>
              </div>
            )}
            {isPending && <LoadingState />}
            {isError && <ErrorState onRetry={() => void refetch()} />}
            {!isError &&
              data &&
              (data.items?.length ? (
                <div className='divide-y rounded-xl border'>
                  {data.items.map((ticket) => (
                    <Button
                      key={ticket.id}
                      variant='ghost'
                      className='h-auto w-full justify-between gap-2 p-3 text-left whitespace-normal'
                      onClick={() => setActive(ticket.id)}
                    >
                      <span className='min-w-0'>
                        <span className='line-clamp-2 wrap-anywhere'>
                          {ticket.subject}
                        </span>
                        <span className='text-muted-foreground text-xs'>
                          #{ticket.id} ·{' '}
                          {staff && (
                            <>
                              {t('User ID')} {ticket.user_id} ·{' '}
                            </>
                          )}
                          {formatTimestamp(ticket.updated_at)}
                        </span>
                      </span>
                      <span className='max-w-[35%] text-xs'>
                        {status[ticket.status]}
                      </span>
                    </Button>
                  ))}
                </div>
              ) : (
                (staff || data.eligible) && (
                  <EmptyState title={t('No tickets yet')} />
                )
              ))}
            {data && data.total > data.page_size && (
              <div className='flex items-center justify-between'>
                <Button
                  variant='outline'
                  disabled={page <= 1}
                  onClick={() => setPage(page - 1)}
                >
                  {t('Previous')}
                </Button>
                {formatNumber(page)}
                <Button
                  variant='outline'
                  disabled={page * data.page_size >= data.total}
                  onClick={() => setPage(page + 1)}
                >
                  {t('Next')}
                </Button>
              </div>
            )}
          </div>
        </SectionPageLayout.Content>
      </SectionPageLayout>
      {active !== undefined && (
        <TicketDialog
          base={base}
          userId={user?.id}
          active={active}
          key={active}
          dismiss={() => setActive(undefined)}
          created={(id) => {
            setPage(1)
            setActive(id)
          }}
        />
      )}
    </>
  )
}

function TicketDialog({
  base,
  userId,
  active,
  dismiss,
  created,
}: {
  base: string
  userId?: DashboardUserId
  active: number | 'new'
  dismiss: () => void
  created: (id: number) => void
}) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const [closing, setClosing] = useState(false)
  const key = [base, userId]
  const draft = active === 'new'
  const { data, isError, refetch } = useQuery({
    queryKey: [...key, active],
    enabled: !draft,
    queryFn: async () =>
      requireServerSuccess((await api.get(`${base}/${active}`)).data)
        .data as Thread,
  })
  const {
    register,
    handleSubmit,
    reset,
    formState: { isValid },
  } = useForm<Draft>({ mode: 'onChange' })
  const send = useMutation({
    mutationFn: async (values: Draft | null) => {
      const path = draft
        ? base
        : `${base}/${active}${values ? '/reply' : '/close'}`
      return requireServerSuccess(
        (await api.post(path, values ?? undefined)).data
      ).data as Ticket
    },
    retry: false,
    onSuccess: async (ticket) => {
      reset()
      setClosing(false)
      await client.invalidateQueries({ queryKey: key })
      if (draft) created(ticket.id)
    },
  })
  const open = draft || (data && data.ticket.status !== 'closed')
  return (
    <>
      <Dialog
        open
        onOpenChange={(value) => {
          if (!value && !send.isPending) dismiss()
        }}
        title={
          draft ? (
            t('New ticket')
          ) : (
            <span className='line-clamp-2 wrap-anywhere'>
              #{active} {data?.ticket.subject}
            </span>
          )
        }
        contentHeight='auto'
        contentClassName='max-h-[90dvh] max-sm:w-[calc(100vw-1.5rem)]'
        footer={
          open ? (
            <div className='flex w-full flex-wrap justify-end gap-2'>
              {!draft && (
                <Button
                  variant='outline'
                  disabled={send.isPending}
                  onClick={() => setClosing(true)}
                >
                  {t('Close ticket')}
                </Button>
              )}
              <Button
                type='submit'
                form='ticket-message'
                disabled={!isValid || send.isPending}
              >
                {draft ? t('Submit') : t('Reply')}
              </Button>
            </div>
          ) : undefined
        }
      >
        {!draft && isError && <ErrorState onRetry={() => void refetch()} />}
        {!draft && !isError && !data && <LoadingState />}
        {!draft && !isError && data && (
          <div className='mb-3 max-h-[40dvh] space-y-2 overflow-y-auto'>
            {data.messages.map((m) => (
              <article key={m.id} className='bg-muted/50 rounded-lg p-3'>
                <p className='text-muted-foreground text-xs'>
                  {m.staff ? t('Support') : t('User')} ·{' '}
                  {formatTimestamp(m.created_at)}
                </p>
                <p className='mt-1 text-sm wrap-anywhere whitespace-pre-wrap'>
                  {m.body}
                </p>
              </article>
            ))}
          </div>
        )}
        {open && (
          <form
            className='space-y-2'
            id='ticket-message'
            onSubmit={handleSubmit((values) => {
              if (!send.isPending) send.mutate(values)
            })}
          >
            {draft && (
              <Input
                placeholder={t('Subject')}
                aria-label={t('Subject')}
                maxLength={100}
                {...register('subject', {
                  required: true,
                  validate: (v) => !!v?.trim(),
                })}
              />
            )}
            <Textarea
              className='max-h-[28dvh]'
              aria-label={t('Message')}
              placeholder={t('Message')}
              maxLength={4000}
              {...register('body', {
                required: true,
                validate: (v) => !!v.trim(),
              })}
            />
          </form>
        )}
      </Dialog>
      <ConfirmDialog
        open={closing}
        onOpenChange={setClosing}
        title={t('Close ticket')}
        desc={t('Closed tickets cannot receive replies.')}
        handleConfirm={() => send.mutate(null)}
        isLoading={send.isPending}
      />
    </>
  )
}
