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
import { ApiKeysDeleteDialog } from './api-keys-delete-dialog'
import { ApiKeysMutateDrawer } from './api-keys-mutate-drawer'
import { useApiKeys } from './api-keys-provider'
import { ApiKeyConnectionDialog } from './dialogs/api-key-connection-dialog'
import { ApiKeyModelsDialog } from './dialogs/api-key-models-dialog'
import { CCSwitchDialog } from './dialogs/cc-switch-dialog'
import { CopilotDialog } from './dialogs/copilot-dialog'

export function ApiKeysDialogs(props: {
  preferredLine?: string
  preferredModel?: string
}) {
  const {
    open,
    setOpen,
    currentRow,
    connectionKeys,
    resolvedKeys,
    loadingKeys,
    resolveRealKey,
  } = useApiKeys()
  const importKey = connectionKeys[0]

  return (
    <>
      <ApiKeysMutateDrawer
        preferredLine={props.preferredLine}
        preferredModel={props.preferredModel}
        open={open === 'create' || open === 'update'}
        onOpenChange={(isOpen) => !isOpen && setOpen(null)}
        currentRow={open === 'update' ? currentRow || undefined : undefined}
      />
      <ApiKeysDeleteDialog />
      {open === 'models' && currentRow && (
        <ApiKeyModelsDialog
          key={currentRow.id}
          tokenId={currentRow.id}
          name={currentRow.name}
          onOpenChange={(isOpen) => !isOpen && setOpen(null)}
        />
      )}
      {open === 'connect' && importKey && (
        <ApiKeyConnectionDialog
          keys={connectionKeys}
          preferredModel={props.preferredModel}
        />
      )}
      {open === 'copilot' && importKey && (
        <CopilotDialog
          key={importKey.id}
          tokenId={importKey.id}
          onOpenChange={(isOpen) => !isOpen && setOpen(null)}
        />
      )}
      {open === 'cc-switch' && importKey && (
        <CCSwitchDialog
          key={importKey.id}
          tokenId={importKey.id}
          open
          onOpenChange={(isOpen) => !isOpen && setOpen(null)}
          tokenKey={resolvedKeys[importKey.id]}
          loadingKey={loadingKeys[importKey.id]}
          onRetryKey={() => void resolveRealKey(importKey.id)}
        />
      )}
    </>
  )
}
