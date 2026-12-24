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
import { useQuery } from '@tanstack/react-query'
import { ChevronDown, Settings2 } from 'lucide-react'
import { useEffect, useMemo, useRef, useState } from 'react'
import { useForm, type SubmitErrorHandler } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { DateTimePicker } from '@/components/datetime-picker'
import {
  SideDrawerSection,
  SideDrawerSectionHeader,
  sideDrawerContentClassName,
  sideDrawerFooterClassName,
  sideDrawerFormClassName,
  sideDrawerHeaderClassName,
  sideDrawerSwitchItemClassName,
} from '@/components/drawer-layout'
import { MultiSelect } from '@/components/multi-select'
import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import {
  Form,
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import {
  Sheet,
  SheetClose,
  SheetContent,
  SheetDescription,
  SheetFooter,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'
import { RelatedPolicyLink } from '@/features/system-settings/request-policies/related-policy-link'
import { useStatus } from '@/hooks/use-status'
import { toIntlLocale } from '@/i18n/languages'
import { getUserModels, getUserGroups } from '@/lib/api'
import { getCurrencyDisplay, getCurrencyLabel } from '@/lib/currency'
import { formatNumber } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { compareModelVersions } from '@/lib/model-version'
import { getModuleAccessFromStatus } from '@/lib/nav-modules'
import {
  requireServerSuccess,
  translateServerText,
} from '@/lib/server-error-message'
import { cn } from '@/lib/utils'

import {
  apiKeyPricingQuery,
  createApiKey,
  updateApiKey,
  getApiKey,
  getTokenAutoGroups,
} from '../api'
import { ERROR_MESSAGES, SUCCESS_MESSAGES } from '../constants'
import {
  getApiKeyFormSchema,
  type ApiKeyFormValues,
  getApiKeyFormDefaultValues,
  transformFormDataToPayload,
  transformApiKeyToFormDefaults,
} from '../lib'
import { validKeyNameLength } from '../lib/api-key-form'
import { keyGroupChoices } from '../lib/mobile-setup'
import { useApiKeyName } from '../lib/use-api-key-name'
import type { ApiKey, ConnectionKey } from '../types'
import {
  ApiKeyGroupCombobox,
  type ApiKeyGroupOption,
} from './api-key-group-combobox'
import { ApiKeyLinePrice } from './api-key-line-price'
import { useApiKeys } from './api-keys-provider'
import { AutoGroupOrderEditor } from './auto-group-order-editor'
import { KeyGroupPicker } from './key-group-picker'

type ApiKeyMutateDrawerProps = {
  open: boolean
  onOpenChange: (open: boolean) => void
  preferredLine?: string
  preferredModel?: string
  currentRow?: ApiKey
}

export function ApiKeysMutateDrawer({
  open,
  onOpenChange,
  currentRow,
  preferredLine,
  preferredModel,
}: ApiKeyMutateDrawerProps) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const isUpdate = !!currentRow
  const currentRowId = currentRow?.id
  const suggestion = useApiKeyName(open && !isUpdate)
  const nameEdited = useRef(false)
  const { triggerRefresh, openConnection } = useApiKeys()
  const pendingSubmit = useRef<AbortController | null>(null)
  useEffect(() => () => pendingSubmit.current?.abort(), [open, currentRowId])
  const { status } = useStatus()
  const [isSubmitting, setIsSubmitting] = useState(false)
  const [manualRouting, setManualRouting] = useState(false)
  const [advancedOpen, setAdvancedOpen] = useState(false)
  const [initializedTarget, setInitializedTarget] = useState<string | null>(
    null
  )

  // Fetch models
  const { data: modelsData } = useQuery({
    queryKey: ['user-models'],
    queryFn: async () => requireServerSuccess(await getUserModels()),
    enabled: open,
    staleTime: 0,
  })

  // Fetch groups
  const {
    data: groupsData,
    isFetched: groupsFetched,
    refetch: reloadGroups,
    isFetching: groupsFetching,
  } = useQuery({
    queryKey: ['user-groups'],
    queryFn: async () => requireServerSuccess(await getUserGroups()),
    refetchOnWindowFocus: 'always',
    enabled: open,
    staleTime: 0,
  })

  const {
    data: apiKeyData,
    isFetched: apiKeyFetched,
    isFetching: apiKeyFetching,
  } = useQuery({
    queryKey: ['api-key', currentRowId],
    queryFn: async () =>
      requireServerSuccess(await getApiKey(currentRowId ?? 0)),
    enabled: open && isUpdate && currentRowId !== undefined,
    staleTime: 0,
  })

  const {
    data: autoGroupsData,
    isFetched: autoGroupsFetched,
    isFetching: autoGroupsFetching,
  } = useQuery({
    queryKey: ['token-auto-groups'],
    queryFn: async () => requireServerSuccess(await getTokenAutoGroups()),
    enabled: open,
    staleTime: 0,
  })

  const models = useMemo(
    () => [...(modelsData?.data ?? [])].sort(compareModelVersions),
    [modelsData?.data]
  )
  const { data: catalog } = useQuery({
    ...apiKeyPricingQuery,
    enabled: open && getModuleAccessFromStatus(status, 'pricing').enabled,
  })

  const pricing = catalog?.lines
  const groups = useMemo<ApiKeyGroupOption[]>(
    () =>
      Object.entries(groupsData?.data || {})
        .filter(([key]) => key.trim())
        .map(([key, info]) => ({
          value: key,
          label: info.display_name || key,
          desc: info.desc ? translateServerText(t, info.desc) : undefined,
          ratio:
            info.custom_line || pricing?.get(key)?.multipliers.size
              ? undefined
              : info.ratio,
          color: info.color,
        })),
    [groupsData, pricing, t]
  )
  const gptGroup = groups.find(
    (g) => g.value !== 'auto' && /^(gpt|openai)$/i.test(g.label.trim())
  )?.value
  const availableAutoGroupNames = useMemo(
    () => groups.filter((group) => group.value !== 'auto').map((g) => g.value),
    [groups]
  )
  const globalAutoGroups = useMemo(() => {
    const available = new Set(availableAutoGroupNames)
    return (autoGroupsData?.data?.groups || []).filter((group) =>
      available.has(group)
    )
  }, [autoGroupsData, availableAutoGroupNames])
  const globalAutoGroupOptions = useMemo(() => {
    const groupsByValue = new Map(groups.map((group) => [group.value, group]))
    return globalAutoGroups.flatMap((group) => {
      const option = groupsByValue.get(group)
      return option ? [option] : []
    })
  }, [globalAutoGroups, groups])
  const maxAutoGroups =
    Number.isInteger(autoGroupsData?.data?.max_count) &&
    Number(autoGroupsData?.data?.max_count) > 0
      ? Number(autoGroupsData?.data?.max_count)
      : 5
  const inherited =
    isUpdate &&
    apiKeyData?.success === true &&
    !!apiKeyData.data &&
    !apiKeyData.data.group
  const schema = useMemo(
    () => getApiKeyFormSchema(t, maxAutoGroups, inherited),
    [t, maxAutoGroups, inherited]
  )

  const form = useForm<ApiKeyFormValues>({
    resolver: zodResolver(schema),
    defaultValues: getApiKeyFormDefaultValues(),
  })

  // Load existing data when updating
  useEffect(() => {
    if (!open) {
      nameEdited.current = false
      form.reset(getApiKeyFormDefaultValues())
      setManualRouting(false)
      setAdvancedOpen(false)
      setInitializedTarget(null)
      return
    }
    if (
      !groupsFetched ||
      groupsFetching ||
      !autoGroupsFetched ||
      autoGroupsFetching
    ) {
      return
    }
    if (isUpdate && (!apiKeyFetched || apiKeyFetching)) return

    const target = isUpdate && currentRow ? `update:${currentRow.id}` : 'create'
    if (initializedTarget === target) return
    if (isUpdate && currentRow) {
      if (apiKeyData?.success && apiKeyData.data) {
        form.reset(
          transformApiKeyToFormDefaults(
            apiKeyData.data,
            availableAutoGroupNames,
            maxAutoGroups
          )
        )
        setInitializedTarget(target)
      }
    } else {
      if (initializedTarget !== null) form.reset(getApiKeyFormDefaultValues())
      if (
        preferredLine &&
        groups.some((g) => g.value === preferredLine) &&
        !form.getValues('group')
      ) {
        form.setValue('group', preferredLine)
        form.setValue('cross_group_retry', preferredLine === 'auto')
      } else if (!preferredLine && !preferredModel && gptGroup) {
        form.setValue('group', gptGroup)
      }
      setManualRouting(!!preferredLine || !!preferredModel || !gptGroup)
      setInitializedTarget(target)
    }
  }, [
    preferredModel,
    gptGroup,
    preferredLine,
    groups,
    open,
    isUpdate,
    currentRow,
    form,
    groupsFetched,
    groupsFetching,
    autoGroupsFetched,
    autoGroupsFetching,
    apiKeyData,
    apiKeyFetched,
    apiKeyFetching,
    availableAutoGroupNames,
    maxAutoGroups,
    initializedTarget,
  ])

  const formTarget =
    isUpdate && currentRow ? `update:${currentRow.id}` : 'create'
  const isFormInitialized = initializedTarget === formTarget
  useEffect(() => {
    if (
      open &&
      !isUpdate &&
      isFormInitialized &&
      suggestion.name &&
      !nameEdited.current
    ) {
      form.setValue('name', suggestion.name)
    }
  }, [form, open, isUpdate, isFormInitialized, suggestion.name])
  const selectedGroup = form.watch('group')
  const groupAvailable = groups.some((g) => g.value === selectedGroup)
  const keepExisting =
    isUpdate && selectedGroup === (apiKeyData?.data?.group ?? '')
  const validSelection = groupAvailable || keepExisting
  const selectedModels = form.watch('model_limits')
  let description = t('After creation, copy the key to your client.')
  if (isUpdate) {
    description = t('Update the API key by providing necessary info.')
  } else if (preferredModel) {
    const matches = groups.filter((group) =>
      pricing?.get(group.value)?.models.has(preferredModel)
    )
    description = t('Choose a line that supports {{model}}.', {
      model: preferredModel,
    })
    if (matches.length && matches.length <= 3) {
      description = t('Lines for {{model}}: {{lines}}', {
        model: preferredModel,
        lines: matches.map((group) => group.label).join(' / '),
      })
    }
  }

  const onSubmit = async (data: ApiKeyFormValues) => {
    if (!isFormInitialized) return
    if (!validSelection) {
      form.setError('group', { message: t('Select a line') })
      return
    }
    if (pendingSubmit.current && !pendingSubmit.current.signal.aborted) return
    const submission = new AbortController()
    pendingSubmit.current = submission
    setIsSubmitting(true)
    let createdCount = 0
    const createdKeys: ConnectionKey[] = []
    try {
      const basePayload = transformFormDataToPayload(data)

      if (isUpdate && currentRow) {
        const result = await updateApiKey({
          ...basePayload,
          id: currentRow.id,
        })
        if (result.success) {
          toast.success(t(SUCCESS_MESSAGES.API_KEY_UPDATED))
          if (!submission.signal.aborted) onOpenChange(false)
          triggerRefresh()
        } else {
          handleServerError(result, t(ERROR_MESSAGES.UPDATE_FAILED))
        }
      } else {
        // Create mode - handle batch creation
        const count = data.tokenCount || 1
        for (let i = 0; i < count && !submission.signal.aborted; i++) {
          let name = data.name
          if (i > 0) {
            name =
              data.name === suggestion.name
                ? suggestion.nameAt(i)
                : `${data.name}-${Math.random().toString(36).slice(2, 8)}`
          }
          const result = await createApiKey({
            ...basePayload,
            name,
            return_summary: true,
            default_name:
              data.name === suggestion.name ? suggestion.base : undefined,
          })
          if (!result.success) {
            handleServerError(result, t(ERROR_MESSAGES.CREATE_FAILED))
            break
          }
          createdCount++
          const id = result.data?.id
          if (id !== undefined && Number.isSafeInteger(id) && id > 0) {
            createdKeys.push({
              id,
              name: result.data?.name ?? name,
              group: data.group,
              created: true,
            })
          }
        }
      }
    } catch (error) {
      handleServerError(error, t(ERROR_MESSAGES.UNEXPECTED))
    } finally {
      if (createdCount > 0) {
        if (
          createdCount !== 1 ||
          !createdKeys.length ||
          submission.signal.aborted
        ) {
          toast.success(
            t('Successfully created {{count}} API Key(s)', {
              count: createdCount,
            })
          )
        }
        triggerRefresh()
        if (!submission.signal.aborted) {
          if (createdKeys.length > 0) {
            openConnection(createdKeys)
          } else {
            onOpenChange(false)
            toast.info(t("Open the connection guide from the key's row."))
          }
        }
      }
      if (pendingSubmit.current === submission) {
        pendingSubmit.current = null
        setIsSubmitting(false)
      }
    }
  }

  const onInvalid: SubmitErrorHandler<ApiKeyFormValues> = () => {
    toast.error(t('Please fix the highlighted fields before saving'))
  }

  const handleSetExpiry = (months: number, days: number, hours: number) => {
    if (months === 0 && days === 0 && hours === 0) {
      form.setValue('expired_time', null)
      return
    }

    const now = new Date()
    now.setMonth(now.getMonth() + months)
    now.setDate(now.getDate() + days)
    now.setHours(now.getHours() + hours)

    form.setValue('expired_time', now)
  }

  const { meta: currencyMeta } = getCurrencyDisplay()
  const currencyLabel = getCurrencyLabel()
  const tokensOnly = currencyMeta.kind === 'tokens'
  const quotaLabel = t('Quota ({{currency}})', { currency: currencyLabel })
  const quotaPlaceholder = tokensOnly
    ? t('Enter quota in tokens')
    : t('Enter quota in {{currency}}', { currency: currencyLabel })
  const autoGroupsMode = form.watch('auto_groups_mode')
  const retryEnabled = form.watch('cross_group_retry')
  const customGroups = form.watch('auto_groups')
  const canPick =
    !isUpdate &&
    isFormInitialized &&
    availableAutoGroupNames.length > 1 &&
    groups.some((g) => g.value === 'auto') &&
    !!autoGroupsData?.success &&
    maxAutoGroups > 1
  const quickPick = canPick && !manualRouting
  const groupChoices = quickPick ? keyGroupChoices(groups) : []
  const picks =
    selectedGroup === 'auto' ? customGroups : [selectedGroup].filter(Boolean)
  const keyName = form.watch('name')
  const tooLong = !validKeyNameLength(keyName)
  const submitLabel = isUpdate ? t('Save changes') : t('Create API Key')
  const expiry = form.watch('expired_time')
  const unlimitedQuota = form.watch('unlimited_quota')

  return (
    <Sheet
      open={open}
      onOpenChange={(nextOpen) => {
        if (!nextOpen) {
          pendingSubmit.current?.abort()
          setIsSubmitting(false)
        }
        onOpenChange(nextOpen)
      }}
    >
      <SheetContent
        className={sideDrawerContentClassName(
          'max-w-none sm:!max-w-[620px] [@media(max-height:500px)]:sm:!max-w-4xl',
          {
            safeArea: true,
          }
        )}
      >
        <SheetHeader
          className={sideDrawerHeaderClassName(
            'pr-12 sm:pr-14 sm:[@media(max-height:500px)]:py-1'
          )}
        >
          <SheetTitle>
            {isUpdate ? t('Update API Key') : t('Create API Key')}
          </SheetTitle>
          <SheetDescription className='wrap-anywhere [@media(max-height:600px)]:sr-only'>
            {description}
          </SheetDescription>
        </SheetHeader>
        <Form {...form}>
          <form
            id='api-key-form'
            onSubmit={form.handleSubmit(onSubmit, onInvalid)}
            aria-busy={!isFormInitialized}
            inert={
              (isUpdate && !isFormInitialized) || isSubmitting
                ? true
                : undefined
            }
            className={sideDrawerFormClassName(
              'gap-2 py-2 sm:py-3 sm:[@media(max-height:500px)]:grid sm:[@media(max-height:500px)]:grid-cols-2 sm:[@media(max-height:500px)]:content-start sm:[@media(max-height:500px)]:gap-x-5 sm:[@media(max-height:500px)]:py-1'
            )}
          >
            <SideDrawerSection className='gap-2 border-0 pb-2'>
              <FormField
                control={form.control}
                name='name'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Key name')}</FormLabel>
                    <FormControl>
                      <Input
                        {...field}
                        onChange={(event) => {
                          nameEdited.current = true
                          field.onChange(event)
                        }}
                        placeholder={
                          suggestion.loading
                            ? t('Loading...')
                            : t('Enter a name')
                        }
                      />
                    </FormControl>
                    {tooLong ? (
                      <p className='text-destructive text-sm' role='alert'>
                        {t(
                          'Use up to 50 bytes for the key name (about 16 Chinese characters).'
                        )}
                      </p>
                    ) : (
                      <FormMessage />
                    )}
                    {suggestion.failed && !keyName && (
                      <p role='status' className='text-sm'>
                        {t('Could not suggest a name. Enter one or retry.')}{' '}
                        <Button
                          type='button'
                          variant='link'
                          onClick={() => void suggestion.retry()}
                        >
                          {t('Retry')}
                        </Button>
                      </p>
                    )}
                  </FormItem>
                )}
              />

              <FormField
                control={form.control}
                name='group'
                render={({ field }) => (
                  <FormItem className='grid-cols-1'>
                    <div className='flex min-h-7 flex-wrap items-center justify-between gap-x-2 gap-y-1'>
                      {quickPick ? (
                        <span className='text-sm font-medium'>
                          {t('Group')}
                        </span>
                      ) : (
                        <FormLabel>{t('Group')}</FormLabel>
                      )}
                      {canPick && (
                        <Button
                          type='button'
                          variant='link'
                          className='ml-auto h-8 px-1'
                          onClick={() => {
                            if (
                              manualRouting &&
                              selectedGroup === 'auto' &&
                              (autoGroupsMode !== 'custom' ||
                                !customGroups.length)
                            ) {
                              field.onChange(
                                gptGroup ?? availableAutoGroupNames[0]
                              )
                              form.setValue('cross_group_retry', false)
                            }
                            setManualRouting(!manualRouting)
                          }}
                        >
                          {quickPick ? t('Advanced') : t('Select groups')}
                        </Button>
                      )}
                      {isFormInitialized && groupAvailable && selectedGroup && (
                        <ApiKeyLinePrice
                          group={selectedGroup}
                          info={groupsData?.data?.[selectedGroup]}
                          catalog={catalog}
                          autoGroups={
                            autoGroupsMode === 'custom'
                              ? customGroups
                              : undefined
                          }
                          models={selectedModels}
                          inForm
                        />
                      )}
                    </div>
                    {quickPick ? (
                      <KeyGroupPicker
                        options={groupChoices}
                        value={picks}
                        maxGroups={maxAutoGroups}
                        onChange={(next) => {
                          const multiple = next.length > 1
                          form.setValue(
                            'auto_groups_mode',
                            multiple ? 'custom' : 'inherit',
                            { shouldDirty: true }
                          )
                          form.setValue('auto_groups', multiple ? next : [], {
                            shouldDirty: true,
                            shouldValidate: true,
                          })
                          if (!multiple || selectedGroup !== 'auto') {
                            form.setValue('cross_group_retry', false)
                          }
                          field.onChange(multiple ? 'auto' : next[0])
                        }}
                      />
                    ) : (
                      <FormControl>
                        <ApiKeyGroupCombobox
                          modelIndex={pricing}
                          options={groups}
                          aria-required={!inherited}
                          disabled={!isFormInitialized}
                          value={field.value}
                          onValueChange={(group) => {
                            field.onChange(group)
                            if (group === 'auto') {
                              form.setValue('cross_group_retry', true, {
                                shouldDirty: true,
                              })
                              return
                            }
                            form.setValue('cross_group_retry', false, {
                              shouldDirty: true,
                            })
                          }}
                          placeholder={
                            keepExisting
                              ? selectedGroup || t('Default line')
                              : t('Select a line that supports your model')
                          }
                        />
                      </FormControl>
                    )}
                    {isFormInitialized && !groups.length && (
                      <Button
                        variant='outline'
                        type='button'
                        disabled={groupsFetching}
                        onClick={() => void reloadGroups()}
                      >
                        {t('Retry')}
                      </Button>
                    )}
                    <FormMessage />
                  </FormItem>
                )}
              />

              {!quickPick && selectedGroup === 'auto' && isFormInitialized && (
                <FormField
                  control={form.control}
                  name='auto_groups'
                  render={({ field }) => (
                    <FormItem className='grid-cols-1'>
                      <FormLabel>{t('Automatic line order')}</FormLabel>
                      <FormDescription>
                        {t(
                          'Choose and order the groups this API key will try.'
                        )}
                      </FormDescription>
                      <FormControl>
                        <AutoGroupOrderEditor
                          value={field.value}
                          mode={autoGroupsMode}
                          options={groups}
                          globalOptions={globalAutoGroupOptions}
                          maxCount={maxAutoGroups}
                          onChange={(value) => {
                            form.setValue('auto_groups_mode', value.mode, {
                              shouldDirty: true,
                              shouldValidate: false,
                            })
                            form.setValue(
                              'auto_groups',
                              value.groups.slice(0, maxAutoGroups),
                              {
                                shouldDirty: true,
                                shouldValidate: true,
                              }
                            )
                          }}
                        />
                      </FormControl>
                      <FormMessage />
                    </FormItem>
                  )}
                />
              )}

              {(!quickPick || retryEnabled) &&
                selectedGroup === 'auto' &&
                isFormInitialized && (
                  <FormField
                    control={form.control}
                    name='cross_group_retry'
                    render={({ field }) => (
                      <FormItem className={sideDrawerSwitchItemClassName()}>
                        <div className='flex flex-col gap-0.5'>
                          <FormLabel className='text-sm'>
                            {t('Cross-line retry')}
                          </FormLabel>
                          <FormDescription className='line-clamp-2 text-xs sm:line-clamp-none'>
                            {t(
                              'When enabled, if channels in the current group fail, it will try channels in the next group in order.'
                            )}
                            <RelatedPolicyLink section='routing' />
                          </FormDescription>
                        </div>
                        <FormControl>
                          <Switch
                            checked={!!field.value}
                            onCheckedChange={field.onChange}
                          />
                        </FormControl>
                      </FormItem>
                    )}
                  />
                )}
            </SideDrawerSection>

            <SideDrawerSection className='gap-2 border-0 pb-2'>
              <FormField
                control={form.control}
                name='expired_time'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Expiration Time')}</FormLabel>
                    <div className='grid gap-2 sm:items-center sm:[@media(min-height:501px)]:grid-cols-[minmax(0,1fr)_auto]'>
                      <FormControl>
                        <DateTimePicker
                          value={field.value ?? undefined}
                          onChange={(date) => field.onChange(date ?? null)}
                          placeholder={t('Never expires')}
                          className='min-w-0 [&_input[type=time]]:w-24 sm:[&_input[type=time]]:w-32'
                        />
                      </FormControl>
                      <div className='grid grid-cols-4 gap-2 sm:flex'>
                        <Button
                          type='button'
                          variant='outline'
                          size='sm'
                          className='min-h-9 px-2 text-xs sm:px-3 sm:text-sm'
                          onClick={() => handleSetExpiry(0, 0, 0)}
                        >
                          {t('Never')}
                        </Button>
                        <Button
                          type='button'
                          variant='outline'
                          size='sm'
                          className='min-h-9 px-2 text-xs sm:px-3 sm:text-sm'
                          onClick={() => handleSetExpiry(1, 0, 0)}
                        >
                          {t('1 Month')}
                        </Button>
                        <Button
                          type='button'
                          variant='outline'
                          size='sm'
                          className='min-h-9 px-2 text-xs sm:px-3 sm:text-sm'
                          onClick={() => handleSetExpiry(0, 1, 0)}
                        >
                          {t('1 Day')}
                        </Button>
                        <Button
                          type='button'
                          variant='outline'
                          size='sm'
                          className='min-h-9 px-2 text-xs sm:px-3 sm:text-sm'
                          onClick={() => handleSetExpiry(0, 0, 1)}
                        >
                          {t('1 Hour')}
                        </Button>
                      </div>
                    </div>
                    <FormMessage />
                  </FormItem>
                )}
              />

              {!unlimitedQuota && (
                <FormField
                  control={form.control}
                  name='remain_quota_dollars'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{quotaLabel}</FormLabel>
                      <FormControl>
                        <Input
                          {...field}
                          type='number'
                          step={tokensOnly ? 1 : 0.01}
                          placeholder={quotaPlaceholder}
                          onChange={(e) =>
                            field.onChange(
                              Number.parseFloat(e.target.value) || 0
                            )
                          }
                        />
                      </FormControl>
                      <FormDescription>
                        {tokensOnly
                          ? t('Enter the quota amount in tokens')
                          : t('Enter the quota amount in {{currency}}', {
                              currency: currencyLabel,
                            })}
                      </FormDescription>
                      <FormMessage />
                    </FormItem>
                  )}
                />
              )}

              <FormField
                control={form.control}
                name='unlimited_quota'
                render={({ field }) => (
                  <FormItem
                    className={sideDrawerSwitchItemClassName('py-1 min-h-12')}
                  >
                    <div className='flex flex-col gap-0.5'>
                      <FormLabel className='text-sm'>
                        {t('No per-key limit')}
                      </FormLabel>
                      <FormDescription className='text-xs'>
                        {t('Account limits still apply.')}
                      </FormDescription>
                    </div>
                    <FormControl>
                      <Switch
                        checked={field.value}
                        onCheckedChange={field.onChange}
                      />
                    </FormControl>
                  </FormItem>
                )}
              />
            </SideDrawerSection>

            <Collapsible
              className='col-span-full'
              open={advancedOpen}
              onOpenChange={setAdvancedOpen}
            >
              <SideDrawerSection className='gap-2 border-0 pb-2'>
                <CollapsibleTrigger
                  render={
                    <button
                      type='button'
                      className='hover:bg-muted/40 flex w-full items-center gap-3 rounded-md py-1.5 text-left transition-colors'
                    />
                  }
                >
                  <SideDrawerSectionHeader
                    className='flex-1'
                    title={t('Advanced Settings')}
                    icon={<Settings2 className='size-4' />}
                  />
                  <ChevronDown
                    className={cn(
                      'text-muted-foreground size-4 shrink-0 transition-transform',
                      advancedOpen && 'rotate-180'
                    )}
                  />
                </CollapsibleTrigger>
                <CollapsibleContent>
                  <div className='flex flex-col gap-4 pt-2'>
                    {' '}
                    {!isUpdate && (
                      <FormField
                        control={form.control}
                        name='tokenCount'
                        render={({ field }) => (
                          <FormItem>
                            <FormLabel>{t('Keys to create')}</FormLabel>
                            <FormControl>
                              <Input
                                {...field}
                                type='number'
                                min='1'
                                placeholder={t('Number of keys to create')}
                                onChange={(e) =>
                                  field.onChange(
                                    Number.parseInt(e.target.value, 10) || 1
                                  )
                                }
                              />
                            </FormControl>
                            <FormDescription>
                              {t(
                                'Create multiple API keys at once (random suffix will be added to names)'
                              )}
                            </FormDescription>
                            <FormMessage />
                          </FormItem>
                        )}
                      />
                    )}
                    <FormField
                      control={form.control}
                      name='model_limits'
                      render={({ field }) => (
                        <FormItem>
                          <FormLabel>{t('Model Limits')}</FormLabel>
                          <FormControl>
                            <MultiSelect
                              options={models.map((m) => ({
                                label: m,
                                value: m,
                              }))}
                              selected={field.value}
                              onChange={field.onChange}
                              placeholder={t(
                                'Select models (empty for allow all)'
                              )}
                            />
                          </FormControl>
                          <FormDescription>
                            {t('Limit which models can be used with this key')}
                          </FormDescription>
                          <FormMessage />
                        </FormItem>
                      )}
                    />
                    <FormField
                      control={form.control}
                      name='allow_ips'
                      render={({ field }) => (
                        <FormItem>
                          <FormLabel>
                            {t('IP Whitelist (supports CIDR)')}
                          </FormLabel>
                          <FormControl>
                            <Textarea
                              {...field}
                              className='min-h-20 resize-none'
                              placeholder={t(
                                'One IP per line (empty for no restriction)'
                              )}
                              rows={3}
                            />
                          </FormControl>
                          <FormDescription>
                            {t(
                              'Do not over-trust this feature. IP may be spoofed. Please use with nginx, CDN and other gateways.'
                            )}
                          </FormDescription>
                          <FormMessage />
                        </FormItem>
                      )}
                    />
                    <FormField
                      control={form.control}
                      name='allow_user_quota_query'
                      render={({ field }) => (
                        <FormItem className={sideDrawerSwitchItemClassName()}>
                          <div className='flex flex-col gap-0.5'>
                            <FormLabel className='text-sm'>
                              {t('Allow querying user quota')}
                            </FormLabel>
                            <FormDescription className='text-xs'>
                              {t(
                                "When enabled, this API key can be used to check your account's remaining and used quota."
                              )}
                            </FormDescription>
                          </div>
                          <FormControl>
                            <Switch
                              checked={field.value}
                              onCheckedChange={field.onChange}
                            />
                          </FormControl>
                        </FormItem>
                      )}
                    />
                  </div>
                </CollapsibleContent>
              </SideDrawerSection>
            </Collapsible>
          </form>
        </Form>
        <SheetFooter
          className={sideDrawerFooterClassName(
            'items-center py-2 sm:py-2 sm:[@media(max-height:500px)]:py-1'
          )}
        >
          <span className='text-muted-foreground col-span-2 mr-auto text-sm wrap-anywhere'>
            {expiry
              ? expiry.toLocaleString(locale, {
                  dateStyle: 'short',
                  timeStyle: 'short',
                })
              : t('Never expires')}{' '}
            ·{' '}
            {unlimitedQuota
              ? t('No per-key limit')
              : `${quotaLabel} ${formatNumber(form.watch('remain_quota_dollars'), locale)}`}
          </span>
          <SheetClose
            render={
              <Button
                variant='outline'
                className='h-auto min-h-10 w-full whitespace-normal sm:w-auto'
              />
            }
          >
            {t('Cancel')}
          </SheetClose>
          <Button
            type='button'
            onClick={form.handleSubmit(onSubmit, onInvalid)}
            disabled={
              !isFormInitialized || isSubmitting || !validSelection || tooLong
            }
            className='h-auto min-h-10 w-full whitespace-normal sm:w-auto'
          >
            {isSubmitting ? t('Saving...') : submitLabel}
          </Button>
        </SheetFooter>
      </SheetContent>
    </Sheet>
  )
}
