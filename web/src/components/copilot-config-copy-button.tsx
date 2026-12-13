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
import { useTranslation } from 'react-i18next'

import { CopyActionButton } from '@/components/copy-button'
import { useCopyToClipboard } from '@/hooks/use-copy-to-clipboard'
import type { buildCopilotModelEntry } from '@/lib/copilot-config'

export function CopilotConfigCopyButton(props: {
  models: ReturnType<typeof buildCopilotModelEntry>[]
  label: string
  loading: boolean
}) {
  const { t } = useTranslation()
  const { copiedText, copyToClipboard } = useCopyToClipboard({
    successMessage: t(
      'In chatLanguageModels.json, replace the models array of your Custom Endpoint, including [ and ], with the copied array.'
    ),
  })
  const value = JSON.stringify(props.models, null, 2)
  return (
    <CopyActionButton
      onClick={() => void copyToClipboard(value)}
      isCopied={copiedText === value}
      isLoading={props.loading}
      disabled={!props.models.length}
      aria-label={props.label}
      variant='outline'
      size='sm'
      className='h-auto min-h-10 max-w-full whitespace-normal'
    >
      {props.label}
    </CopyActionButton>
  )
}
