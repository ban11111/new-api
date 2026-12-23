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
import { useState } from 'react'
import { useFieldArray, useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Switch } from '@/components/ui/switch'
import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

import { base, schema, type Policy, type Rules, type Row } from './data'

type Props = { row?: Row; defaults: Policy; close: () => void }
export function InventorySettings(props: Props) {
  const { t } = useTranslation()
  const row = props.row
  const policy = row?.Policy ?? props.defaults
  const [over, setOver] = useState(policy.Overrides ?? [])
  const query = useQueryClient()
  const form = useForm<Rules>({
    resolver: zodResolver(schema),
    defaultValues: policy.Rules,
  })
  const tiers = useFieldArray({ control: form.control, name: 'Tiers' })
  const save = useMutation({
    mutationFn: async (rules: Rules) => {
      const scope = row?.Platform.ID ?? 'global'
      requireServerSuccess(
        (
          await api.put(`${base}/policies/${scope}`, {
            Revision: policy.Revision,
            Rules: rules,
            Overrides: over,
          })
        ).data
      )
    },
    onSuccess: async () => {
      await query.invalidateQueries({ queryKey: ['inventory'] })
      toast.success(t('Saved'))
      props.close()
    },
  })
  function field(key: Exclude<keyof Rules, 'Burn' | 'Tiers'>, label: string) {
    return (
      <label className='grid min-w-0 content-between gap-1 text-sm'>
        {label}
        <Input
          type='number'
          step='any'
          required
          aria-invalid={!!form.formState.errors[key]}
          {...form.register(key, { valueAsNumber: true })}
        />
      </label>
    )
  }
  function section(
    key: 'Days' | 'Seconds' | 'Tiers' | 'Burn',
    title: string,
    body: React.ReactNode
  ) {
    const enabled = !row || over.includes(key)
    return (
      <section className='space-y-3 border-t pt-3'>
        <div className='flex flex-wrap items-center justify-between gap-2'>
          <h3 className='font-medium'>{title}</h3>
          {row && (
            <label className='flex items-center gap-2 text-sm'>
              <Switch
                aria-label={`${title} · ${t('Use defaults')}`}
                checked={!enabled}
                onCheckedChange={(inherit) => {
                  if (inherit) {
                    const keys =
                      key === 'Burn'
                        ? ([
                            'Burn',
                            'Hours',
                            'UrgentHours',
                            'LongDays',
                            'UrgentDays',
                            'WarnRepeat',
                            'UrgentRepeat',
                          ] as const)
                        : ([key] as const)
                    for (const k of keys) {
                      form.setValue(k, props.defaults.Rules[k])
                    }
                    setOver(over.filter((x) => x !== key))
                  } else setOver([...over, key])
                }}
              />
              {t('Use defaults')}
            </label>
          )}
        </div>
        {enabled && body}
      </section>
    )
  }
  return (
    <Dialog
      open
      title={row?.Platform.Name ?? t('Inventory defaults')}
      onOpenChange={(open) => {
        if (!open && !save.isPending) props.close()
      }}
      description={
        row
          ? row.Platform.Origin
          : t('Changes apply to platforms using these defaults.')
      }
      footer={
        <div className='flex flex-wrap items-center gap-2'>
          {Object.keys(form.formState.errors).length > 0 && (
            <span role='alert' className='text-destructive text-sm'>
              {t('Check values, duplicate thresholds and urgency order.')}
            </span>
          )}
          <Button
            type='submit'
            form='inventory-settings'
            disabled={save.isPending}
          >
            {t('Save changes')}
          </Button>
        </div>
      }
    >
      <form
        className='space-y-4'
        id='inventory-settings'
        onSubmit={form.handleSubmit((rules) => save.mutate(rules))}
      >
        {row && field('Cap', t('Inventory cap (CNY)'))}
        {section(
          'Seconds',
          t('Balance checks'),
          field('Seconds', t('Interval (seconds)'))
        )}
        {section('Days', t('Replenishment'), field('Days', t('Target days')))}
        {section(
          'Tiers',
          t('Balance thresholds'),
          <>
            <p className='text-muted-foreground text-sm'>
              {t('Set repeat minutes to 0 to notify once.')}
            </p>
            {tiers.fields.map((item, i) => (
              <div
                key={item.id}
                className='grid grid-cols-[1fr_1fr_auto] items-end gap-2 text-sm'
              >
                <label>
                  {t('Threshold (%)')}
                  <Input
                    required
                    type='number'
                    step='any'
                    min={0}
                    max={100}
                    {...form.register(`Tiers.${i}.Percent`, {
                      valueAsNumber: true,
                    })}
                  />
                </label>
                <label>
                  {t('Repeat (min)')}
                  <Input
                    required
                    type='number'
                    min={0}
                    {...form.register(`Tiers.${i}.Repeat`, {
                      valueAsNumber: true,
                    })}
                  />
                </label>
                <Button
                  type='button'
                  variant='outline'
                  disabled={tiers.fields.length === 1}
                  onClick={() => tiers.remove(i)}
                >
                  {t('Remove')}
                </Button>
              </div>
            ))}
            <Button
              variant='outline'
              type='button'
              onClick={() => tiers.append({ Percent: 10, Repeat: 60 })}
            >
              {t('Add threshold')}
            </Button>
          </>
        )}
        {section(
          'Burn',
          t('Consumption alerts'),
          <>
            <label className='flex items-center gap-3 text-sm'>
              <Switch
                checked={form.watch('Burn')}
                onCheckedChange={(v) => form.setValue('Burn', v)}
              />
              {t('Enable consumption alerts')}
            </label>
            {form.watch('Burn') && (
              <div className='grid grid-cols-2 gap-3'>
                {field('Hours', t('Warning (hours)'))}
                {field('UrgentHours', t('Critical (hours)'))}
                {field('LongDays', t('Warning (days)'))}
                {field('UrgentDays', t('Critical (days)'))}
                {field('WarnRepeat', t('Warning repeat (min)'))}
                {field('UrgentRepeat', t('Critical repeat (min)'))}
              </div>
            )}
          </>
        )}
      </form>
    </Dialog>
  )
}
