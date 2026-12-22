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

import { Dialog } from '@/components/dialog'

import { DescriptionDialog } from './dialogs/description-dialog'
import { MissingModelsDialog } from './dialogs/missing-models-dialog'
import { ModelSquareOrderDialog } from './dialogs/model-square-order-dialog'
import { PrefillGroupManagement } from './dialogs/prefill-group-management'
import { PriceSyncDialog } from './dialogs/price-sync-dialog'
import { SyncWizardDialog } from './dialogs/sync-wizard-dialog'
import { VendorMutateDialog } from './dialogs/vendor-mutate-dialog'
import { ModelMutateDrawer } from './drawers/model-mutate-drawer'
import { ModelConnections } from './model-connections'
import { useModels } from './models-provider'

export function ModelsDialogs() {
  const { t } = useTranslation()
  const {
    canManage,
    open,
    setOpen,
    currentRow,
    currentVendor,
    descriptionData,
    setDescriptionData,
  } = useModels()

  if (open === 'description') {
    return (
      <DescriptionDialog
        open
        onOpenChange={(v) => {
          if (!v) {
            setOpen(null)
            setDescriptionData(null)
          }
        }}
        modelName={descriptionData?.modelName || ''}
        description={descriptionData?.description || ''}
      />
    )
  }

  if (!canManage) {
    const model = open === 'update-model' ? currentRow : null
    const vendor = open === 'update-vendor' ? currentVendor : null
    if (!model && !vendor) return null
    return (
      <Dialog
        open
        onOpenChange={(value) => !value && setOpen(null)}
        title={model?.model_name ?? vendor?.name}
        titleClassName='break-all pe-6'
        description={t('Read-only')}
        bodyClassName='space-y-3 text-sm [overflow-wrap:anywhere]'
      >
        <p className='whitespace-pre-wrap'>
          {model?.description || vendor?.description || '—'}
        </p>
        {model?.tags && (
          <p>
            {t('Tags')} · {model.tags}
          </p>
        )}
        {model?.endpoints && (
          <p>
            {t('Custom endpoints')} · {model.endpoints}
          </p>
        )}
        {model && <ModelConnections model={model} />}
      </Dialog>
    )
  }

  return (
    <>
      <PriceSyncDialog
        open={open === 'price-sync'}
        onOpenChange={(value) => !value && setOpen(null)}
      />
      {/* Model Create/Update Drawer */}
      <ModelMutateDrawer
        open={
          open === 'create-model' ||
          open === 'update-model' ||
          open === 'price-model'
        }
        initialSection={open === 'price-model' ? 'pricing' : 'metadata'}
        onOpenChange={(v) => !v && setOpen(null)}
        currentRow={currentRow}
      />

      {/* Vendor Create/Update Dialog */}
      <VendorMutateDialog
        key={`${open}-${currentVendor?.id ?? 'new'}`}
        open={open === 'create-vendor' || open === 'update-vendor'}
        onOpenChange={(v) => !v && setOpen(null)}
        currentVendor={open === 'update-vendor' ? currentVendor : null}
      />

      {/* Missing Models Dialog */}
      <MissingModelsDialog
        open={open === 'missing-models'}
        onOpenChange={(v) => !v && setOpen(null)}
      />

      {/* Sync Wizard Dialog */}
      <SyncWizardDialog
        open={open === 'sync-wizard'}
        onOpenChange={(v) => !v && setOpen(null)}
      />

      <ModelSquareOrderDialog
        open={open === 'model-square-order'}
        onOpenChange={(v) => !v && setOpen(null)}
      />

      {/* Prefill Groups Management */}
      <PrefillGroupManagement
        open={open === 'prefill-groups'}
        onOpenChange={(v) => !v && setOpen(null)}
      />
    </>
  )
}
