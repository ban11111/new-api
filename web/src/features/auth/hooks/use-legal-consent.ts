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
import { useRef, useState } from 'react'

import type { SystemStatus } from '../types'

export function useLegalConsent(status: SystemStatus | null) {
  const required = Boolean(
    status?.privacy_policy_enabled || status?.user_agreement_enabled
  )
  const [checked, setChecked] = useState(false)
  const [invalid, setInvalid] = useState(false)
  const checkboxRef = useRef<HTMLElement>(null)

  function validate() {
    if (!required || checked) return true
    setInvalid(true)
    checkboxRef.current?.focus()
    return false
  }

  return {
    required,
    validate,
    field: {
      status,
      checked,
      checkboxRef,
      invalid: required && invalid,
      onCheckedChange(value: boolean) {
        setChecked(value)
        setInvalid(false)
      },
    },
  }
}
