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
import { useQuery } from '@tanstack/react-query'
import { X } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Combobox } from '@/components/ui/combobox'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { getEnabledModels } from '@/features/channels/api'
import { requireServerSuccess } from '@/lib/server-error-message'

type GroupDefaultModelFieldProps = {
  group: string
  value?: string
  onChange: (model: string | undefined) => void
}

export function GroupDefaultModelField(props: GroupDefaultModelFieldProps) {
  const { t } = useTranslation()
  const models = useQuery({
    queryKey: ['group-enabled-models', props.group],
    queryFn: async () =>
      requireServerSuccess(await getEnabledModels(props.group)).data ?? [],
    meta: { errorToast: false },
  })
  const options =
    models.data?.map((model) => ({ value: model, label: model })) ?? []
  const unavailable =
    models.isSuccess && props.value && !models.data.includes(props.value)

  let placeholder = t('Search models')
  if (models.isPending) {
    placeholder = t('Loading...')
  } else if (models.isSuccess && !models.data.length) {
    placeholder = t('No models available')
  }

  return (
    <div className='grid min-w-0 gap-2' aria-busy={models.isPending}>
      <Label htmlFor='group-default-model'>{t('Default model')}</Label>
      <div className='flex min-w-0 items-center gap-2'>
        {models.isError ? (
          <Input
            id='group-default-model'
            value={props.value ?? ''}
            placeholder={t('Model name')}
            onChange={(event) =>
              props.onChange(event.target.value || undefined)
            }
            onBlur={(event) =>
              props.onChange(event.target.value.trim() || undefined)
            }
          />
        ) : (
          <Combobox
            id='group-default-model'
            aria-label={t('Default model')}
            className='min-w-0 flex-1'
            options={options}
            value={props.value}
            disabled={models.isPending || !options.length}
            placeholder={placeholder}
            emptyText={t('No models found')}
            onValueChange={(value) => props.onChange(value ?? undefined)}
          />
        )}
        {props.value && (
          <Button
            type='button'
            variant='outline'
            size='icon'
            aria-label={t('Clear selection')}
            title={t('Clear selection')}
            onClick={() => props.onChange(undefined)}
          >
            <X aria-hidden='true' />
          </Button>
        )}
      </div>
      {models.isError && (
        <div className='flex flex-wrap items-center gap-2'>
          <span className='text-muted-foreground text-sm'>
            {t('Failed to load models')}
          </span>
          <Button
            type='button'
            variant='outline'
            size='sm'
            onClick={() => void models.refetch()}
          >
            {t('Retry')}
          </Button>
        </div>
      )}
      {unavailable && (
        <span className='text-muted-foreground text-sm'>
          {t('Unavailable')}
        </span>
      )}
    </div>
  )
}
