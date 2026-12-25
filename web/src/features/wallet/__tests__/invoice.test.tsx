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
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { createInstance } from 'i18next'
import { I18nextProvider, initReactI18next } from 'react-i18next'
import { beforeEach, expect, it, vi } from 'vitest'

import en from '@/i18n/locales/en.json'
import { api } from '@/lib/api'

import { BillingHistory } from '../components/dialogs/billing-history-dialog'
import type { InvoiceInfo } from '../types'

const i18n = createInstance()
beforeEach(async () => {
  await i18n.use(initReactI18next).init({ lng: 'en', resources: { en } })
})

function history(invoice: InvoiceInfo, admin = false) {
  const item = {
    id: 9,
    trade_no: 'order-9',
    status: 'success',
    amount: 10,
    money: 10,
    create_time: 1,
    payment_method: 'stripe',
    invoice,
  }
  const get = vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: { items: [item], total: 1, pending_reviews: 1 },
    },
  })
  render(
    <QueryClientProvider client={new QueryClient()}>
      <I18nextProvider i18n={i18n}>
        <BillingHistory scope={admin ? 'all' : 'personal'} />
      </I18nextProvider>
    </QueryClientProvider>
  )
  return get
}

it('allows searching all time and submitting a billing name for a historical payment without issuing a PDF', async () => {
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true } })
  const get = history({ state: 'verify' })
  fireEvent.change(await screen.findByLabelText('Time range'), {
    target: { value: 'all' },
  })
  await waitFor(() =>
    expect(get).toHaveBeenCalledWith(expect.stringContaining('range=all'))
  )
  fireEvent.click(
    await screen.findByRole('button', { name: 'Request verification' })
  )
  fireEvent.change(await screen.findByLabelText('Full name or company name'), {
    target: { value: ' Example Ltd ' },
  })
  fireEvent.click(screen.getByRole('button', { name: 'Submit request' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/user/topup/9/invoice/verification-requests',
      { name: 'Example Ltd' }
    )
  )
  expect(screen.queryByText('Download PDF')).toBeNull()
})

it('keeps the current invoice available while a name change is pending and prevents duplicate submissions', async () => {
  history({ state: 'pending', number: 'INV-1', requested: '新'.repeat(100) })
  expect(
    await screen.findByRole('button', { name: 'Download PDF' })
  ).toBeEnabled()
  expect(screen.getByText(/Pending review/)).toBeVisible()
  expect(
    screen.queryByRole('button', { name: 'Change billing name' })
  ).toBeNull()
})

it('shows both names and submits the selected review decision only after a reason is supplied', async () => {
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true } })
  history(
    {
      state: 'pending',
      number: 'INV-1',
      name: 'Old Ltd',
      requested: 'New Ltd',
      request_id: 7,
    },
    true
  )
  fireEvent.click(
    await screen.findByRole('button', { name: 'Review name change' })
  )
  expect(await screen.findByText(/Old Ltd/)).toBeVisible()
  expect(screen.getByText('New Ltd')).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: 'Reject request' }))
  fireEvent.click(screen.getByRole('button', { name: 'Reject' }))
  expect(post).not.toHaveBeenCalled()
  fireEvent.change(screen.getByLabelText('Reason for rejection'), {
    target: { value: 'Mismatched name' },
  })
  fireEvent.click(screen.getByRole('button', { name: 'Reject' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/user/topup/invoice/name-requests/7/decision',
      { decision: 'reject', reason: 'Mismatched name' }
    )
  )
})
