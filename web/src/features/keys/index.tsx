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
import { getRouteApi } from '@tanstack/react-router'
import { useEffect } from 'react'

import { ApiKeysDialogs } from './components/api-keys-dialogs'
import { ApiKeysProvider } from './components/api-keys-provider'
import { ApiKeysTable } from './components/api-keys-table'
import { MobileSetup } from './components/mobile-setup'

const route = getRouteApi('/_authenticated/keys/')

export function ApiKeys() {
  const { model, line, create, mobile } = route.useSearch()
  const navigate = route.useNavigate()
  useEffect(() => {
    if (create) {
      void navigate({
        replace: true,
        search: (prev) => ({ ...prev, create: undefined }),
      })
    }
  }, [create, navigate])
  if (mobile) return <MobileSetup />
  return (
    <ApiKeysProvider create={create}>
      <ApiKeysTable />
      <ApiKeysDialogs preferredModel={model} preferredLine={line} />
    </ApiKeysProvider>
  )
}
