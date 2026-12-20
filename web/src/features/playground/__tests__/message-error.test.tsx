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
import { fireEvent, render, screen } from '@testing-library/react'
import { expect, test, vi } from 'vitest'

import { MessageError } from '../components/message/message-error'
import { parseRequestErrorDetails } from '../lib/streaming/request-error-utils'
import { parseStreamErrorDetails } from '../lib/streaming/stream-utils'
import type { Message } from '../types'

vi.mock('@tanstack/react-router', () => ({
  Link: ({ to, ...props }: { to: string }) => <a href={to} {...props} />,
}))

const message: Message = {
  key: 'error',
  from: 'assistant',
  status: 'error',
  versions: [{ id: 'one', content: 'Server detail' }],
}

test('wallet failures offer a top-up for streaming and regular replies only', async () => {
  const data = {
    error: { code: 'insufficient_wallet_balance', message: 'Server detail' },
  }
  const view = render(<MessageError message={message} />)
  for (const details of [
    parseStreamErrorDetails(JSON.stringify(data)),
    parseRequestErrorDetails({ response: { data } }),
  ]) {
    view.rerender(
      <MessageError message={{ ...message, errorCode: details.errorCode }} />
    )
    expect(screen.getByRole('alert')).toHaveTextContent('Insufficient balance')
    expect(
      screen.getByRole('link', { name: 'Top up to continue' })
    ).toHaveAttribute('href', '/wallet')
  }
  for (const errorCode of ['insufficient_user_quota', 'model_not_found']) {
    view.rerender(<MessageError message={{ ...message, errorCode }} />)
    expect(screen.queryByRole('link')).not.toBeInTheDocument()
    const trigger = screen.getByRole('button', { name: 'Failure reason' })
    if (trigger.getAttribute('aria-expanded') !== 'true') {
      fireEvent.click(trigger)
    }
    expect(await screen.findByText(/Server detail/)).toBeVisible()
  }
})
