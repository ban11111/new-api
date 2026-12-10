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
import {
  AlertTriangle,
  ChevronDown,
  Search,
  X,
  Palette,
  Save,
  Check,
  Plus,
  Trash2,
} from 'lucide-react'
import { Reorder } from 'motion/react'
import {
  useState,
  useMemo,
  useRef,
  useEffect,
  useCallback,
  memo,
  type ReactNode,
} from 'react'
import { useTranslation } from 'react-i18next'

import { AutoGroupOrderItem } from '@/components/auto-group-order-item'
import { StaticDataTable } from '@/components/data-table/static/static-data-table'
import { StaticRowActions } from '@/components/data-table/static/static-row-actions'
import { Dialog } from '@/components/dialog'
import {
  sideDrawerContentClassName,
  sideDrawerFormClassName,
  sideDrawerFooterClassName,
  sideDrawerHeaderClassName,
} from '@/components/drawer-layout'
import { EmptyState } from '@/components/empty-state'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from '@/components/ui/card'
import { Checkbox } from '@/components/ui/checkbox'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { Input } from '@/components/ui/input'
import {
  InputGroup,
  InputGroupAddon,
  InputGroupButton,
  InputGroupInput,
} from '@/components/ui/input-group'
import { Label } from '@/components/ui/label'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Separator } from '@/components/ui/separator'
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetFooter,
  SheetTitle,
} from '@/components/ui/sheet'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { useMediaQuery } from '@/hooks'
import { toIntlLocale } from '@/i18n/languages'
import { colorToBgClass } from '@/lib/colors'
import { formatNumber } from '@/lib/format'
import { GROUP_COLORS, isGroupColor, type GroupColor } from '@/lib/group-colors'

import type { GroupSettingsRow, GroupSettingsChange } from '../api'
import { safeJsonParse } from '../utils/json-parser'
import { GroupDefaultModelField } from './group-default-model-field'
import { conflictingGroupLabels } from './group-row'
import {
  GroupNameSelect,
  GroupSpecialUsableRulesEditor,
} from './group-special-usable-editor'

export type GroupSettingsSection =
  | 'pricing'
  | 'overrides'
  | 'visibility'
  | 'auto'

type GroupRowSave = {
  savedName?: string
  persistedRows: Map<string, GroupSettingsRow>
  origins: Map<string, GroupSettingsRow | null>
  isSaving: boolean
  submit: (change: GroupSettingsChange) => Promise<string | undefined>
}

type GroupDetailSave = {
  isDirty: boolean
  isSaving: boolean
  disabled: boolean
  submit: () => Promise<string | undefined>
}

type GroupRatioVisualEditorProps = {
  detailSave?: GroupRowSave
  section: GroupSettingsSection
  onSectionChange: (section: GroupSettingsSection) => void
  defaultUseAutoGroupField: ReactNode
  groupRatio: string
  groupDisplayNames: string
  groupColors: string
  groupDefaultModels: string
  topupGroupRatio: string
  userUsableGroups: string
  groupGroupRatio: string
  autoGroups: string
  maxTokenAutoGroupsField: ReactNode
  groupSpecialUsableGroup: string
  onChange: (field: string, value: string) => void
}

type GroupPricingRow = {
  _id: string
  name: string
  ratio: string
  displayName?: string
  color?: GroupColor
  defaultModel?: string
  topupRatio: string
  selectable: boolean
  description: string
}

type RegistryEntry = {
  name: string
  ratio: number
}

const sectionCardClassName = 'min-w-0 shadow-none'
const sectionHeaderClassName = 'gap-2 border-b'

let groupPricingIdCounter = 0
function createGroupPricingId() {
  groupPricingIdCounter += 1
  return `gpr_${groupPricingIdCounter}`
}

function normalizeRatio(value: unknown): number {
  const parsed = Number(value)
  return Number.isFinite(parsed) ? parsed : 1
}

function parseRatioMap(value: string): Record<string, number> {
  return safeJsonParse<Record<string, number>>(value, {
    fallback: {},
    silent: true,
  })
}

function parseUsableMap(value: string): Record<string, string> {
  return safeJsonParse<Record<string, string>>(value, {
    fallback: {},
    silent: true,
  })
}

function parseNestedRatioMap(
  value: string
): Record<string, Record<string, number>> {
  return safeJsonParse<Record<string, Record<string, number>>>(value, {
    fallback: {},
    silent: true,
  })
}

function buildGroupPricingRows(
  groupRatio: string,
  userUsableGroups: string,
  topupGroupRatio: string,
  groupDisplayNames: string,
  groupColors: string,
  groupDefaultModels: string
): GroupPricingRow[] {
  const displayNames = parseUsableMap(groupDisplayNames) ?? {}
  const colors = parseUsableMap(groupColors) ?? {}
  const defaultModels = parseUsableMap(groupDefaultModels) ?? {}
  const ratioMap = parseRatioMap(groupRatio)
  const usableMap = parseUsableMap(userUsableGroups)
  const topupMap = parseRatioMap(topupGroupRatio)
  const names = new Set([
    ...Object.keys(ratioMap),
    ...Object.keys(usableMap),
    ...Object.keys(topupMap),
  ])

  return [...names].map((name) => ({
    _id: createGroupPricingId(),
    name,
    displayName:
      typeof displayNames[name] === 'string' ? displayNames[name] : undefined,
    ratio: String(normalizeRatio(ratioMap[name])),
    color: isGroupColor(colors[name]) ? colors[name] : undefined,
    defaultModel:
      typeof defaultModels[name] === 'string' ? defaultModels[name] : undefined,
    topupRatio: Object.hasOwn(topupMap, name) ? String(topupMap[name]) : '',
    selectable: Object.hasOwn(usableMap, name),
    description: String(usableMap[name] ?? ''),
  }))
}

function serializeGroupPricingRows(rows: GroupPricingRow[]) {
  const groupRatio: Record<string, number> = Object.create(null)
  const displayNames: Record<string, string> = Object.create(null)
  const colors: Record<string, GroupColor> = Object.create(null)
  const defaultModels: Record<string, string> = Object.create(null)
  const userUsableGroups: Record<string, string> = Object.create(null)
  const topupGroupRatio: Record<string, number> = Object.create(null)

  for (const row of rows) {
    const name = row.name.trim()
    if (!name) continue
    groupRatio[name] = normalizeRatio(row.ratio)
    const label = row.displayName?.trim()
    if (label && label !== name) displayNames[name] = label
    if (row.color) colors[name] = row.color
    if (row.defaultModel) defaultModels[name] = row.defaultModel
    if (row.selectable) {
      userUsableGroups[name] = row.description
    }
    const topup = row.topupRatio.trim()
    if (topup !== '' && Number.isFinite(Number(topup))) {
      topupGroupRatio[name] = Number(topup)
    }
  }

  return {
    GroupRatio: JSON.stringify(groupRatio, null, 2),
    GroupDisplayNames: JSON.stringify(displayNames, null, 2),
    GroupColors: JSON.stringify(colors, null, 2),
    GroupDefaultModels: JSON.stringify(defaultModels, null, 2),
    UserUsableGroups: JSON.stringify(userUsableGroups, null, 2),
    TopupGroupRatio: JSON.stringify(topupGroupRatio, null, 2),
  }
}

function groupPricingSignature(rows: GroupPricingRow[]): string {
  const serialized = serializeGroupPricingRows(rows)
  return sourceGroupPricingSignature(
    serialized.GroupRatio,
    serialized.UserUsableGroups,
    serialized.TopupGroupRatio,
    serialized.GroupDisplayNames,
    serialized.GroupColors,
    serialized.GroupDefaultModels
  )
}

function sourceGroupPricingSignature(
  groupRatio: string,
  userUsableGroups: string,
  topupGroupRatio: string,
  groupDisplayNames: string,
  groupColors: string,
  groupDefaultModels: string
): string {
  const ratios = parseRatioMap(groupRatio)
  const selectable = parseUsableMap(userUsableGroups)
  const topups = parseRatioMap(topupGroupRatio)
  const names = [
    ...new Set([
      ...Object.keys(ratios),
      ...Object.keys(selectable),
      ...Object.keys(topups),
    ]),
  ]
  const displayNames = parseUsableMap(groupDisplayNames) ?? {}
  const colors = parseUsableMap(groupColors) ?? {}
  const defaults = parseUsableMap(groupDefaultModels) ?? {}
  return JSON.stringify({
    ratios,
    selectable,
    topups,
    displayNames: names.map((name) => displayNames[name]),
    colors: names.map((name) => colors[name]),
    defaults: names.map((name) => defaults[name]),
  })
}

function UnknownGroupBadge() {
  const { t } = useTranslation()
  return (
    <StatusBadge variant='danger' copyable={false}>
      <AlertTriangle className='mr-1 h-3 w-3' />
      {t('Not in pricing table')}
    </StatusBadge>
  )
}

export const GroupRatioVisualEditor = memo(function GroupRatioVisualEditor({
  detailSave,
  section,
  onSectionChange,
  defaultUseAutoGroupField,
  groupRatio,
  groupDisplayNames,
  groupColors,
  groupDefaultModels,
  topupGroupRatio,
  userUsableGroups,
  groupGroupRatio,
  autoGroups,
  maxTokenAutoGroupsField,
  groupSpecialUsableGroup,
  onChange,
}: GroupRatioVisualEditorProps) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)

  const registry = useMemo<RegistryEntry[]>(() => {
    const ratioMap = parseRatioMap(groupRatio)
    const usableMap = parseUsableMap(userUsableGroups)
    const topupMap = parseRatioMap(topupGroupRatio)
    const names = new Set([
      ...Object.keys(ratioMap),
      ...Object.keys(usableMap),
      ...Object.keys(topupMap),
    ])
    return [...names].map((name) => ({
      name,
      ratio: normalizeRatio(ratioMap[name]),
    }))
  }, [groupRatio, userUsableGroups, topupGroupRatio])

  const registryNames = useMemo(
    () => registry.map((entry) => entry.name),
    [registry]
  )

  const displayNames = useMemo(
    () => new Map(Object.entries(parseUsableMap(groupDisplayNames) ?? {})),
    [groupDisplayNames]
  )
  const duplicateLabels = useMemo(
    () => conflictingGroupLabels(registryNames, displayNames),
    [registryNames, displayNames]
  )
  const groupLabel = useCallback(
    (id: string) => {
      const label = displayNames.get(id) || id
      return duplicateLabels.has(label) && label !== id
        ? `${label} (${id})`
        : label
    },
    [displayNames, duplicateLabels]
  )

  // Auto groups
  const autoGroupsList = useMemo(() => {
    return safeJsonParse<string[]>(autoGroups, {
      fallback: [],
      context: 'auto groups',
    })
  }, [autoGroups])

  const handleAutoGroupAdd = useCallback(
    (name: string) => {
      if (autoGroupsList.includes(name)) return
      onChange('AutoGroups', JSON.stringify([...autoGroupsList, name], null, 2))
    },
    [autoGroupsList, onChange]
  )

  const handleAutoGroupDelete = useCallback(
    (index: number) => {
      const list = autoGroupsList.filter((_, i) => i !== index)
      onChange('AutoGroups', JSON.stringify(list, null, 2))
    },
    [autoGroupsList, onChange]
  )

  const handleAutoGroupMove = useCallback(
    (index: number, direction: 'up' | 'down') => {
      const list = [...autoGroupsList]
      const newIndex = direction === 'up' ? index - 1 : index + 1
      if (newIndex < 0 || newIndex >= list.length) return
      ;[list[index], list[newIndex]] = [list[newIndex], list[index]]
      onChange('AutoGroups', JSON.stringify(list, null, 2))
    },
    [autoGroupsList, onChange]
  )

  const autoGroupCandidates = useMemo(
    () => registryNames.filter((name) => !autoGroupsList.includes(name)),
    [registryNames, autoGroupsList]
  )

  return (
    <Tabs
      value={section}
      onValueChange={(value) => onSectionChange(value as GroupSettingsSection)}
      className='min-w-0 gap-3 sm:gap-5 [@media(max-height:500px)]:gap-2'
    >
      <div className='min-w-0 overflow-x-auto pb-1'>
        <TabsList aria-label={t('Group settings')} className='w-full min-w-max'>
          <TabsTrigger value='pricing' className='px-3'>
            {t('Pricing groups')}
          </TabsTrigger>
          <TabsTrigger value='overrides' className='px-3'>
            {t('Special ratio rules')}
          </TabsTrigger>
          <TabsTrigger value='visibility' className='px-3'>
            {t('Group visibility')}
          </TabsTrigger>
          <TabsTrigger value='auto' className='px-3'>
            {t('Auto group order')}
          </TabsTrigger>
        </TabsList>
      </div>
      <TabsContent value='pricing' keepMounted>
        <GroupPricingTable
          duplicateLabels={duplicateLabels}
          detailSave={detailSave}
          groupRatio={groupRatio}
          userUsableGroups={userUsableGroups}
          topupGroupRatio={topupGroupRatio}
          onChange={onChange}
          groupDisplayNames={groupDisplayNames}
          groupColors={groupColors}
          groupDefaultModels={groupDefaultModels}
          detailSettings={{
            groupLabel,
            registry,
            groupGroupRatio,
            autoGroups: autoGroupsList,
            groupSpecialUsableGroup,
          }}
        />
      </TabsContent>
      <TabsContent value='overrides' keepMounted>
        <GroupOverrideRules
          groupLabel={groupLabel}
          registry={registry}
          groupGroupRatio={groupGroupRatio}
          onChange={onChange}
        />
      </TabsContent>
      <TabsContent value='visibility' keepMounted>
        <GroupSpecialUsableRulesEditor
          groupLabel={groupLabel}
          value={groupSpecialUsableGroup}
          groupOptions={registryNames}
          onChange={(value) => onChange('GroupSpecialUsableGroup', value)}
        />
      </TabsContent>
      <TabsContent value='auto' keepMounted>
        <Card className={sectionCardClassName}>
          <CardHeader className={sectionHeaderClassName}>
            <CardTitle>{t('Auto group order')}</CardTitle>
            <CardDescription>
              {t(
                'Priority order for tokens in the auto group. The system tries groups from top to bottom.'
              )}
            </CardDescription>
          </CardHeader>
          <CardContent className='grid gap-6 lg:grid-cols-[minmax(0,1fr)_minmax(16rem,0.7fr)]'>
            <div className='flex min-w-0 flex-col gap-3'>
              <GroupNameSelect
                groupLabel={groupLabel}
                options={autoGroupCandidates}
                value={null}
                className='w-full'
                placeholder={t('Add group')}
                onValueChange={handleAutoGroupAdd}
              />
              {autoGroupsList.length === 0 ? (
                <EmptyState
                  className='min-h-40'
                  title={t('No auto groups configured')}
                  description={t(
                    'Add groups in the order they should be tried.'
                  )}
                />
              ) : (
                <Reorder.Group
                  as='ol'
                  axis='y'
                  values={autoGroupsList}
                  onReorder={(groups) =>
                    onChange('AutoGroups', JSON.stringify(groups, null, 2))
                  }
                  aria-label={t('Auto group order')}
                  className='flex flex-col gap-2'
                >
                  {autoGroupsList.map((group, index) => (
                    <AutoGroupOrderItem
                      key={group}
                      group={groupLabel(group)}
                      value={group}
                      index={index}
                      count={autoGroupsList.length}
                      onMove={handleAutoGroupMove}
                      onRemove={() => handleAutoGroupDelete(index)}
                      leading={
                        <span className='text-muted-foreground w-5 shrink-0 text-center text-sm tabular-nums'>
                          {formatNumber(index + 1, locale)}
                        </span>
                      }
                    >
                      {!registryNames.includes(group) && <UnknownGroupBadge />}
                    </AutoGroupOrderItem>
                  ))}
                </Reorder.Group>
              )}
            </div>
            <div className='bg-muted/20 flex min-w-0 flex-col gap-4 self-start rounded-lg border p-4'>
              {defaultUseAutoGroupField}
              <Separator />
              {maxTokenAutoGroupsField}
            </div>
          </CardContent>
        </Card>
      </TabsContent>
    </Tabs>
  )
})

type GroupPricingTableProps = {
  duplicateLabels: Set<string>
  detailSave?: GroupRowSave
  groupRatio: string
  userUsableGroups: string
  topupGroupRatio: string
  onChange: (field: string, value: string) => void
  groupDisplayNames: string
  groupColors: string
  groupDefaultModels: string
  detailSettings: Pick<
    GroupDetailSheetProps,
    | 'registry'
    | 'groupLabel'
    | 'groupGroupRatio'
    | 'autoGroups'
    | 'groupSpecialUsableGroup'
  >
}

function GroupPricingTable({
  duplicateLabels,
  detailSave,
  groupRatio,
  userUsableGroups,
  topupGroupRatio,
  onChange,
  groupDisplayNames,
  groupColors,
  groupDefaultModels,
  detailSettings,
}: GroupPricingTableProps) {
  const { t } = useTranslation()
  const [search, setSearch] = useState('')
  const [editingSearchResult, setEditingSearchResult] = useState<string>()
  const focusedLabel = useRef('')
  const [detailName, setDetailName] = useState<string | null>(null)
  const [rowError, setRowError] = useState<{ name: string; message: string }>()
  const compactSave = useMediaQuery('(max-width: 1279px)')
  const [rows, setRows] = useState<GroupPricingRow[]>(() =>
    buildGroupPricingRows(
      groupRatio,
      userUsableGroups,
      topupGroupRatio,
      groupDisplayNames,
      groupColors,
      groupDefaultModels
    )
  )

  useEffect(() => {
    const incomingSignature = sourceGroupPricingSignature(
      groupRatio,
      userUsableGroups,
      topupGroupRatio,
      groupDisplayNames,
      groupColors,
      groupDefaultModels
    )
    setRows((currentRows) => {
      if (groupPricingSignature(currentRows) === incomingSignature) {
        return currentRows
      }
      return buildGroupPricingRows(
        groupRatio,
        userUsableGroups,
        topupGroupRatio,
        groupDisplayNames,
        groupColors,
        groupDefaultModels
      )
    })
  }, [
    groupRatio,
    userUsableGroups,
    topupGroupRatio,
    groupDisplayNames,
    groupColors,
    groupDefaultModels,
  ])

  const emitRows = useCallback(
    (nextRows: GroupPricingRow[]) => {
      setRows(nextRows)
      const serialized = serializeGroupPricingRows(nextRows)
      onChange('GroupRatio', serialized.GroupRatio)
      const previousNames = new Set(rows.map((row) => row.name.trim()))
      for (const [field, source] of [
        ['GroupDisplayNames', groupDisplayNames],
        ['GroupColors', groupColors],
        ['GroupDefaultModels', groupDefaultModels],
      ] as const) {
        // The JSON editor may also contain settings for groups outside this table.
        const saved = parseUsableMap(source) ?? {}
        const entries = Object.entries(saved).filter(
          ([name]) => !previousNames.has(name)
        )
        const updated = {
          ...Object.fromEntries(entries),
          ...parseUsableMap(serialized[field]),
        }
        if (JSON.stringify(updated) !== JSON.stringify(saved)) {
          onChange(field, JSON.stringify(updated, null, 2))
        }
      }
      onChange('UserUsableGroups', serialized.UserUsableGroups)
      onChange('TopupGroupRatio', serialized.TopupGroupRatio)
    },
    [onChange, groupDisplayNames, groupColors, groupDefaultModels, rows]
  )

  const updateRow = useCallback(
    (
      id: string,
      field:
        | 'displayName'
        | 'ratio'
        | 'topupRatio'
        | 'selectable'
        | 'description',
      value: string | number | boolean
    ) => {
      const row = rows.find((item) => item._id === id)
      if (!row) return
      const name = row.name
      if (detailSave && !detailSave.origins.has(name)) {
        detailSave.origins.set(name, detailSave.persistedRows.get(name) ?? null)
      }
      if (field === 'displayName') {
        setEditingSearchResult(name)
        const displayName = String(value)
        const names = new Map(
          Object.entries(parseUsableMap(groupDisplayNames) ?? {})
        )
        const label = displayName.trim()
        if (label && label !== name) {
          names.set(name, label)
        } else {
          names.delete(name)
        }
        setRows(
          rows.map((item) => (item === row ? { ...item, displayName } : item))
        )
        onChange(
          'GroupDisplayNames',
          JSON.stringify(Object.fromEntries(names), null, 2)
        )
        return
      }
      emitRows(
        rows.map((item) => (item === row ? { ...item, [field]: value } : item))
      )
    },
    [detailSave, emitRows, rows, groupDisplayNames, onChange]
  )

  const addRow = useCallback(() => {
    setSearch('')
    const existingNames = new Set(
      rows.flatMap((row) => [row.name, row.displayName])
    )
    let index = 1
    let displayName = `group_${index}`
    while (existingNames.has(displayName)) {
      index += 1
      displayName = `group_${index}`
    }
    // Keep the routing key stable across row saves, bulk saves and unsaved rules.
    let name: string
    do {
      const bytes = crypto.getRandomValues(new Uint8Array(6))
      const suffix = Array.from(bytes, (byte) =>
        byte.toString(16).padStart(2, '0')
      ).join('')
      name = `grp_${suffix}`
    } while (existingNames.has(name))
    detailSave?.origins.set(name, null)
    emitRows([
      {
        _id: createGroupPricingId(),
        displayName,
        name,
        ratio: '1',
        topupRatio: '',
        selectable: true,
        description: '',
      },
      ...rows,
    ])
  }, [detailSave, emitRows, rows])

  const removeRow = useCallback(
    (id: string) => {
      emitRows(rows.filter((row) => row._id !== id))
    },
    [emitRows, rows]
  )

  const query = search.trim().toLowerCase()
  const visibleRows = rows.filter(
    (row) =>
      !query ||
      row.name === editingSearchResult ||
      row.name.toLowerCase().includes(query) ||
      row.displayName?.toLowerCase().includes(query) ||
      row.description.toLowerCase().includes(query)
  )

  const detailRow = rows.find((row) => row.name.trim() === detailName)

  function saveAction(row: GroupPricingRow): GroupDetailSave | undefined {
    if (!detailSave) return
    const name = row.name.trim()
    const before = detailSave.origins.has(name)
      ? (detailSave.origins.get(name) ?? null)
      : (detailSave.persistedRows.get(name) ?? null)
    const ratio = Number(row.ratio)
    const topup = row.topupRatio.trim() ? Number(row.topupRatio) : null
    const after: GroupSettingsRow = {
      name,
      display_name:
        row.displayName?.trim() === name
          ? null
          : row.displayName?.trim() || null,
      ratio: before?.ratio === null && ratio === 1 ? null : ratio,
      topup_ratio: topup,
      description: row.selectable ? row.description : null,
      color: row.color ?? null,
      default_model: row.defaultModel ?? null,
    }
    const changed =
      !before ||
      (Object.keys(after) as Array<keyof GroupSettingsRow>).some(
        (field) => before[field] !== after[field]
      )
    const invalid =
      !name ||
      duplicateLabels.has(row.displayName?.trim() ?? '') ||
      row.ratio.trim() === '' ||
      !Number.isFinite(ratio) ||
      ratio < 0 ||
      (topup !== null && (!Number.isFinite(topup) || topup < 0))
    return {
      isDirty: changed,
      isSaving: detailSave.isSaving,
      disabled: invalid || !changed || detailSave.isSaving,
      submit: () => detailSave.submit({ before, after }),
    }
  }

  function rowSaveButton(row: GroupPricingRow) {
    const action = saveAction(row)
    if (!action) return null
    const saved = detailSave?.savedName === row.name.trim() && !action.isDirty
    return (
      <div
        className='flex max-w-48 flex-col items-start gap-1'
        aria-live='polite'
      >
        <Button
          type='button'
          size='sm'
          variant='outline'
          aria-label={saved ? t('Setting saved') : t('Save this group')}
          title={saved ? t('Setting saved') : t('Save this group')}
          disabled={action.disabled}
          onClick={async () => {
            setRowError(undefined)
            const message = await action.submit()
            if (message) setRowError({ name: row.name, message })
          }}
        >
          {saved ? <Check aria-hidden='true' /> : <Save aria-hidden='true' />}
          {saved ? t('Done') : t('Save')}
        </Button>
        {rowError?.name === row.name && (
          <span
            role='alert'
            className='text-destructive text-xs whitespace-normal'
          >
            {rowError.message}
          </span>
        )}
      </div>
    )
  }

  function updateGroupDetail(
    field: 'color' | 'defaultModel',
    value: string | undefined
  ) {
    if (!detailRow) return
    const isColor = field === 'color'
    const setting = isColor ? groupColors : groupDefaultModels
    const entries = new Map(Object.entries(parseUsableMap(setting) ?? {}))
    const name = detailRow.name.trim()
    if (detailSave && !detailSave.origins.has(name)) {
      detailSave.origins.set(name, detailSave.persistedRows.get(name) ?? null)
    }
    if (value) entries.set(name, value)
    else entries.delete(name)
    setRows(
      rows.map((row) => (row === detailRow ? { ...row, [field]: value } : row))
    )
    onChange(
      isColor ? 'GroupColors' : 'GroupDefaultModels',
      JSON.stringify(Object.fromEntries(entries), null, 2)
    )
  }

  return (
    <Card className='min-w-0 gap-3 py-3 shadow-none sm:gap-5 sm:py-5 [@media(max-height:500px)]:gap-2 [@media(max-height:500px)]:py-2'>
      <CardHeader className='gap-2 border-b pb-3 sm:pb-4 [@media(max-height:500px)]:pb-2'>
        <div className='grid grid-cols-[minmax(0,1fr)_auto] items-center gap-3 sm:items-start [@media(min-width:640px)_and_(max-height:500px)]:grid-cols-[minmax(0,1fr)_minmax(6rem,1.3fr)_auto] [@media(min-width:640px)_and_(max-height:500px)]:items-center'>
          <div>
            <CardTitle>{t('Pricing groups')}</CardTitle>
            <CardDescription className='hidden sm:block [@media(max-height:500px)]:hidden'>
              {t(
                'All group names live here. Ratio applies when calls are billed as this group; top-up ratio applies to users whose account is in this group.'
              )}
            </CardDescription>
          </div>
          <Button
            onClick={addRow}
            size='sm'
            className='shrink-0 sm:self-start [@media(min-width:640px)_and_(max-height:500px)]:col-start-3'
          >
            <Plus className='mr-2 h-4 w-4' />
            {t('Add group')}
          </Button>
          <InputGroup className='col-span-full max-w-sm [@media(min-width:640px)_and_(max-height:500px)]:col-span-1 [@media(min-width:640px)_and_(max-height:500px)]:col-start-2 [@media(min-width:640px)_and_(max-height:500px)]:row-start-1'>
            <InputGroupAddon>
              <Search aria-hidden='true' />
            </InputGroupAddon>
            <InputGroupInput
              value={search}
              onChange={(event) => {
                setEditingSearchResult(undefined)
                setSearch(event.target.value)
              }}
              aria-label={t('Search groups by name or description')}
              placeholder={t('Search groups by name or description')}
            />
            {search && (
              <InputGroupAddon align='inline-end'>
                <InputGroupButton
                  size='icon-xs'
                  aria-label={t('Clear search')}
                  onClick={() => setSearch('')}
                >
                  <X aria-hidden='true' />
                </InputGroupButton>
              </InputGroupAddon>
            )}
          </InputGroup>
        </div>
      </CardHeader>
      <CardContent inert={detailSave?.isSaving}>
        <div className='flex min-w-0 flex-col gap-4'>
          <StaticDataTable
            tableClassName='min-w-[760px]'
            tableProps={{ 'aria-label': t('Pricing groups') }}
            data={visibleRows}
            getRowKey={(row) => row._id}
            emptyClassName='text-muted-foreground h-20 text-sm'
            emptyContent={
              <EmptyState
                className='min-h-40'
                title={
                  query
                    ? t('No results found')
                    : t('No groups yet. Add a group to get started.')
                }
                action={
                  query ? (
                    <Button
                      variant='outline'
                      size='sm'
                      onClick={() => setSearch('')}
                    >
                      {t('Clear search')}
                    </Button>
                  ) : undefined
                }
              />
            }
            columns={[
              {
                id: 'group',
                header: t('Group name'),
                className: 'w-36 min-w-36 sm:w-auto sm:min-w-56',
                cell: (row) => (
                  <div className='grid justify-items-start gap-1.5 sm:flex sm:items-center'>
                    <div className='w-full min-w-0'>
                      <Input
                        value={row.displayName ?? row.name}
                        aria-label={t('Group name')}
                        onChange={(event) =>
                          updateRow(row._id, 'displayName', event.target.value)
                        }
                        onFocus={() => {
                          focusedLabel.current = row.displayName || row.name
                        }}
                        onBlur={() => {
                          if (row.displayName === undefined) return
                          const trimmed = row.displayName.trim()
                          const keepCaption =
                            /^grp_[0-9a-f]{12}$/.test(row.name) &&
                            (!trimmed || trimmed === row.name)
                          const label = keepCaption
                            ? focusedLabel.current || row.name
                            : trimmed || row.name
                          if (label !== row.displayName) {
                            updateRow(row._id, 'displayName', label)
                          }
                        }}
                        aria-invalid={duplicateLabels.has(
                          row.displayName?.trim() ?? ''
                        )}
                      />
                      {row.displayName && row.displayName !== row.name && (
                        <span
                          className='text-muted-foreground block truncate text-xs'
                          title={row.name}
                        >
                          {t('ID')} · {row.name}
                        </span>
                      )}
                    </div>
                    <div className='flex flex-wrap items-center gap-1.5'>
                      {compactSave && rowSaveButton(row)}
                      <Button
                        type='button'
                        variant='outline'
                        onClick={() => setDetailName(row.name.trim())}
                        disabled={!row.name.trim()}
                        aria-haspopup='dialog'
                        aria-label={t('Group color and details for {{group}}', {
                          group: row.displayName?.trim() || row.name,
                        })}
                        title={t('Group color and details for {{group}}', {
                          group: row.displayName?.trim() || row.name,
                        })}
                      >
                        {row.color ? (
                          <span
                            aria-hidden='true'
                            className={`size-3 rounded-full ${colorToBgClass[row.color]}`}
                          />
                        ) : (
                          <Palette aria-hidden='true' />
                        )}
                        {t('Color')}
                      </Button>
                    </div>
                  </div>
                ),
              },
              {
                id: 'ratio',
                header: t('Ratio'),
                className: 'w-28 min-w-24',
                cell: (row) => (
                  <Input
                    type='number'
                    min={0}
                    step={0.0001}
                    value={row.ratio}
                    aria-label={t('Ratio')}
                    onChange={(event) =>
                      updateRow(row._id, 'ratio', event.target.value)
                    }
                  />
                ),
              },
              {
                id: 'topup-ratio',
                header: t('Top-up ratio'),
                className: 'w-28',
                cell: (row) => (
                  <Input
                    type='number'
                    min={0}
                    step={0.0001}
                    value={row.topupRatio}
                    aria-label={t('Top-up ratio')}
                    placeholder={t('Not set')}
                    onChange={(event) =>
                      updateRow(row._id, 'topupRatio', event.target.value)
                    }
                  />
                ),
              },
              {
                id: 'selectable',
                header: t('User selectable'),
                className: 'w-28 text-center',
                cell: (row) => (
                  <div className='flex justify-center'>
                    <Checkbox
                      checked={row.selectable}
                      onCheckedChange={(checked) =>
                        updateRow(row._id, 'selectable', checked === true)
                      }
                      aria-label={t('User selectable')}
                    />
                  </div>
                ),
              },
              {
                id: 'description',
                header: t('Description'),
                className: 'min-w-56',
                cell: (row) =>
                  row.selectable ? (
                    <Input
                      value={row.description}
                      aria-label={t('Group description')}
                      placeholder={t('Group description')}
                      onChange={(event) =>
                        updateRow(row._id, 'description', event.target.value)
                      }
                    />
                  ) : (
                    <span className='text-muted-foreground px-3 text-sm'>
                      -
                    </span>
                  ),
              },
              {
                id: 'actions',
                header: t('Actions'),
                className: 'text-right',
                cellClassName: 'text-right',
                cell: (row) => (
                  <div className='flex justify-end gap-1'>
                    {!compactSave && rowSaveButton(row)}
                    <Button
                      variant='ghost'
                      size='sm'
                      onClick={() => removeRow(row._id)}
                      aria-label={t('Delete')}
                    >
                      <Trash2 className='h-4 w-4' />
                    </Button>
                  </div>
                ),
              },
            ]}
          />

          {duplicateLabels.size > 0 && (
            <p className='text-destructive text-sm'>
              {t('Duplicate group names: {{names}}', {
                names: [...duplicateLabels].join(', '),
              })}
            </p>
          )}
        </div>
      </CardContent>
      <GroupDetailSheet
        key={detailName}
        save={detailRow ? saveAction(detailRow) : undefined}
        {...detailSettings}
        topupGroupRatio={topupGroupRatio}
        userUsableGroups={userUsableGroups}
        groupName={detailRow?.name.trim() ?? null}
        displayName={detailRow?.displayName?.trim()}
        color={detailRow?.color}
        onOpenChange={(open) => {
          if (!open) setDetailName(null)
        }}
        onColorChange={(color) => updateGroupDetail('color', color)}
        defaultModel={detailRow?.defaultModel}
        onDefaultModelChange={(model) =>
          updateGroupDetail('defaultModel', model)
        }
      />
    </Card>
  )
}

type GroupOverride = {
  targetGroup: string
  ratio: number
}

type GroupOverrideRulesProps = {
  groupLabel: (id: string) => string
  registry: RegistryEntry[]
  groupGroupRatio: string
  onChange: (field: string, value: string) => void
}

function GroupOverrideRules({
  groupLabel,
  registry,
  groupGroupRatio,
  onChange,
}: GroupOverrideRulesProps) {
  const { t } = useTranslation()
  const [userGroupDialogOpen, setUserGroupDialogOpen] = useState(false)
  const [userGroupInput, setUserGroupInput] = useState<string | null>(null)
  const [overrideDialogOpen, setOverrideDialogOpen] = useState(false)
  const [overrideUserGroup, setOverrideUserGroup] = useState<string | null>(
    null
  )
  const [overrideEditData, setOverrideEditData] =
    useState<GroupOverride | null>(null)

  const registryNames = useMemo(
    () => registry.map((entry) => entry.name),
    [registry]
  )

  const baseRatioByName = useMemo(() => {
    const map = new Map<string, number>()
    for (const entry of registry) map.set(entry.name, entry.ratio)
    return map
  }, [registry])

  const groupGroupRatioList = useMemo(() => {
    const map = parseNestedRatioMap(groupGroupRatio)
    return Object.entries(map).map(([userGroup, overrides]) => ({
      userGroup,
      overrides: Object.entries(overrides).map(([targetGroup, ratio]) => ({
        targetGroup,
        ratio,
      })),
    }))
  }, [groupGroupRatio])

  const emitMap = useCallback(
    (map: Record<string, Record<string, number>>) => {
      onChange('GroupGroupRatio', JSON.stringify(map, null, 2))
    },
    [onChange]
  )

  const handleUserGroupSave = useCallback(() => {
    if (!userGroupInput) return
    const map = parseNestedRatioMap(groupGroupRatio)
    if (!map[userGroupInput]) {
      map[userGroupInput] = {}
    }
    emitMap(map)
    setUserGroupDialogOpen(false)
    setUserGroupInput(null)
  }, [userGroupInput, groupGroupRatio, emitMap])

  const handleUserGroupDelete = useCallback(
    (userGroup: string) => {
      const map = parseNestedRatioMap(groupGroupRatio)
      delete map[userGroup]
      emitMap(map)
    },
    [groupGroupRatio, emitMap]
  )

  const handleOverrideAdd = useCallback((userGroup: string) => {
    setOverrideUserGroup(userGroup)
    setOverrideEditData(null)
    setOverrideDialogOpen(true)
  }, [])

  const handleOverrideEdit = useCallback(
    (userGroup: string, override: GroupOverride) => {
      setOverrideUserGroup(userGroup)
      setOverrideEditData(override)
      setOverrideDialogOpen(true)
    },
    []
  )

  const handleOverrideSave = useCallback(
    (targetGroup: string, ratio: number, oldTargetGroup?: string) => {
      if (!overrideUserGroup) return
      const map = parseNestedRatioMap(groupGroupRatio)
      if (!map[overrideUserGroup]) {
        map[overrideUserGroup] = {}
      }
      if (oldTargetGroup && oldTargetGroup !== targetGroup) {
        delete map[overrideUserGroup][oldTargetGroup]
      }
      map[overrideUserGroup][targetGroup] = ratio
      emitMap(map)
      setOverrideDialogOpen(false)
    },
    [overrideUserGroup, groupGroupRatio, emitMap]
  )

  const handleOverrideDelete = useCallback(
    (userGroup: string, targetGroup: string) => {
      const map = parseNestedRatioMap(groupGroupRatio)
      if (map[userGroup]) {
        delete map[userGroup][targetGroup]
        if (Object.keys(map[userGroup]).length === 0) {
          delete map[userGroup]
        }
      }
      emitMap(map)
    },
    [groupGroupRatio, emitMap]
  )

  return (
    <Card className={sectionCardClassName}>
      <CardHeader className={sectionHeaderClassName}>
        <CardTitle>{t('Special ratio rules')}</CardTitle>
        <CardDescription>
          {t(
            'Each rule reads as a sentence: users of one group pay a special ratio when billed as another group. Without a rule, the billing group base ratio applies.'
          )}
        </CardDescription>
      </CardHeader>
      <CardContent>
        <div className='space-y-4'>
          <Button
            onClick={() => {
              setUserGroupInput(null)
              setUserGroupDialogOpen(true)
            }}
            size='sm'
          >
            <Plus className='mr-2 h-4 w-4' />
            {t('Add user group')}
          </Button>
          {groupGroupRatioList.length === 0 && (
            <EmptyState
              className='min-h-40'
              title={t('No special ratios configured')}
              description={t(
                'Base group ratios apply until you add an override.'
              )}
            />
          )}
          {groupGroupRatioList.length > 0 && (
            <div className='space-y-3'>
              {groupGroupRatioList.map((userGroupData) => (
                <Collapsible key={userGroupData.userGroup}>
                  <div className='rounded-lg border'>
                    <div className='flex items-center justify-between gap-2 p-3'>
                      <CollapsibleTrigger
                        render={
                          <Button
                            variant='ghost'
                            className='h-auto min-w-0 justify-start whitespace-normal'
                          />
                        }
                        aria-label={t('Rules for {{group}}', {
                          group: groupLabel(userGroupData.userGroup),
                        })}
                      >
                        <ChevronDown
                          className='size-4 shrink-0'
                          aria-hidden='true'
                        />
                        <span className='min-w-0 truncate font-semibold'>
                          {groupLabel(userGroupData.userGroup)}
                        </span>
                        {!registryNames.includes(userGroupData.userGroup) && (
                          <AlertTriangle
                            className='text-destructive h-4 w-4'
                            aria-label={t('Not in pricing table')}
                          />
                        )}
                        <span className='text-muted-foreground text-sm'>
                          {t('{{count}} override', {
                            count: userGroupData.overrides.length,
                          })}
                        </span>
                      </CollapsibleTrigger>
                      <div className='flex shrink-0 gap-1'>
                        <Button
                          variant='ghost'
                          size='sm'
                          aria-label={t('Add ratio override')}
                          onClick={() =>
                            handleOverrideAdd(userGroupData.userGroup)
                          }
                        >
                          <Plus className='h-4 w-4' />
                        </Button>
                        <Button
                          variant='ghost'
                          size='sm'
                          aria-label={t('Remove {{group}}', {
                            group: groupLabel(userGroupData.userGroup),
                          })}
                          onClick={() =>
                            handleUserGroupDelete(userGroupData.userGroup)
                          }
                        >
                          <Trash2 className='h-4 w-4' />
                        </Button>
                      </div>
                    </div>
                    <CollapsibleContent>
                      {userGroupData.overrides.length > 0 && (
                        <div className='border-t'>
                          <StaticDataTable
                            className='rounded-none border-0'
                            data={userGroupData.overrides}
                            getRowKey={(override) => override.targetGroup}
                            columns={[
                              {
                                id: 'target-group',
                                header: t('Billing group'),
                                cellClassName: 'font-medium',
                                cell: (override) => (
                                  <span className='inline-flex max-w-48 items-center gap-1.5'>
                                    <span
                                      className='truncate'
                                      title={groupLabel(override.targetGroup)}
                                    >
                                      {groupLabel(override.targetGroup)}
                                    </span>
                                    {!registryNames.includes(
                                      override.targetGroup
                                    ) && (
                                      <AlertTriangle
                                        className='text-destructive h-3.5 w-3.5'
                                        aria-label={t('Not in pricing table')}
                                      />
                                    )}
                                  </span>
                                ),
                              },
                              {
                                id: 'ratio',
                                header: t('Ratio'),
                                cell: (override) => {
                                  const baseRatio = baseRatioByName.get(
                                    override.targetGroup
                                  )
                                  return (
                                    <span className='inline-flex items-center gap-1.5'>
                                      {override.ratio}
                                      {baseRatio !== undefined &&
                                        baseRatio !== override.ratio && (
                                          <span className='text-muted-foreground text-xs'>
                                            {t('(instead of {{ratio}})', {
                                              ratio: baseRatio,
                                            })}
                                          </span>
                                        )}
                                    </span>
                                  )
                                },
                              },
                              {
                                id: 'actions',
                                header: t('Actions'),
                                className: 'text-right',
                                cellClassName: 'text-right',
                                cell: (override) => (
                                  <StaticRowActions
                                    editLabel={t('Edit')}
                                    deleteLabel={t('Delete')}
                                    menuLabel={t('Open menu')}
                                    onEdit={() =>
                                      handleOverrideEdit(
                                        userGroupData.userGroup,
                                        override
                                      )
                                    }
                                    onDelete={() =>
                                      handleOverrideDelete(
                                        userGroupData.userGroup,
                                        override.targetGroup
                                      )
                                    }
                                  />
                                ),
                              },
                            ]}
                          />
                        </div>
                      )}
                    </CollapsibleContent>
                  </div>
                </Collapsible>
              ))}
            </div>
          )}
        </div>
      </CardContent>

      {/* Add user group dialog */}
      <Dialog
        open={userGroupDialogOpen}
        onOpenChange={setUserGroupDialogOpen}
        title={t('Add user group')}
        description={t(
          'Create a new user group to configure ratio overrides for.'
        )}
        contentHeight='auto'
        bodyClassName='space-y-4'
        footer={
          <>
            <Button
              variant='outline'
              onClick={() => setUserGroupDialogOpen(false)}
            >
              {t('Cancel')}
            </Button>
            <Button onClick={handleUserGroupSave} disabled={!userGroupInput}>
              {t('Add')}
            </Button>
          </>
        }
      >
        <div className='space-y-4 py-4'>
          <div className='space-y-2'>
            <Label>{t('User group name')}</Label>
            <GroupNameSelect
              groupLabel={groupLabel}
              className='w-full'
              options={registryNames}
              value={userGroupInput}
              placeholder={t('Select a group')}
              onValueChange={setUserGroupInput}
            />
          </div>
        </div>
      </Dialog>

      <GroupOverrideDialog
        groupLabel={groupLabel}
        open={overrideDialogOpen}
        onOpenChange={setOverrideDialogOpen}
        onSave={handleOverrideSave}
        editData={overrideEditData}
        userGroup={overrideUserGroup}
        groupOptions={registryNames}
        baseRatioByName={baseRatioByName}
      />
    </Card>
  )
}

type GroupOverrideDialogProps = {
  groupLabel: (id: string) => string
  open: boolean
  onOpenChange: (open: boolean) => void
  onSave: (targetGroup: string, ratio: number, oldTargetGroup?: string) => void
  editData: GroupOverride | null
  userGroup: string | null
  groupOptions: string[]
  baseRatioByName: Map<string, number>
}

function GroupOverrideDialog({
  groupLabel,
  open,
  onOpenChange,
  onSave,
  editData,
  userGroup,
  groupOptions,
  baseRatioByName,
}: GroupOverrideDialogProps) {
  const { t } = useTranslation()
  const [targetGroup, setTargetGroup] = useState<string | null>(null)
  const [ratio, setRatio] = useState('')

  useEffect(() => {
    if (!open) {
      setTargetGroup(null)
      setRatio('')
      return
    }

    setTargetGroup(editData?.targetGroup ?? null)
    setRatio(editData ? String(editData.ratio) : '')
  }, [editData, open])

  const baseRatio = targetGroup ? baseRatioByName.get(targetGroup) : undefined

  const handleSave = () => {
    if (!targetGroup || !ratio.trim()) return
    const parsedRatio = Number.parseFloat(ratio)
    if (Number.isNaN(parsedRatio)) return

    onSave(targetGroup, parsedRatio, editData?.targetGroup)
    setTargetGroup(null)
    setRatio('')
  }

  return (
    <Dialog
      open={open}
      onOpenChange={onOpenChange}
      title={editData ? t('Edit ratio override') : t('Add ratio override')}
      description={
        userGroup
          ? t(
              'Configure a custom ratio for "{{userGroup}}" users when using a specific token group.',
              { userGroup: groupLabel(userGroup) }
            )
          : t(
              'Configure a custom ratio for when users use a specific token group.'
            )
      }
      contentHeight='auto'
      bodyClassName='space-y-4'
      footer={
        <>
          <Button variant='outline' onClick={() => onOpenChange(false)}>
            {t('Cancel')}
          </Button>
          <Button onClick={handleSave}>
            {editData ? t('Update') : t('Add')}
          </Button>
        </>
      }
    >
      <div className='space-y-4 py-4'>
        <div className='space-y-2'>
          <Label>{t('Billing group')}</Label>
          <GroupNameSelect
            groupLabel={groupLabel}
            className='w-full'
            options={groupOptions}
            value={targetGroup}
            placeholder={t('Select a group')}
            onValueChange={setTargetGroup}
          />
          <p className='text-muted-foreground text-xs'>
            {t('The token group that will have a custom ratio')}
          </p>
        </div>
        <div className='space-y-2'>
          <Label>{t('Ratio')}</Label>
          <Input
            value={ratio}
            onChange={(e) => {
              const val = e.target.value
              if (val === '' || !Number.isNaN(Number.parseFloat(val))) {
                setRatio(val)
              }
            }}
            placeholder={baseRatio === undefined ? '0.9' : String(baseRatio)}
          />
          <p className='text-muted-foreground text-xs'>
            {baseRatio !== undefined
              ? t('(instead of {{ratio}})', { ratio: baseRatio })
              : t(
                  'Multiplier applied when {{userGroup}} uses {{targetGroup}}',
                  {
                    userGroup: userGroup
                      ? groupLabel(userGroup)
                      : t('this user group'),
                    targetGroup: targetGroup
                      ? groupLabel(targetGroup)
                      : t('this token group'),
                  }
                )}
          </p>
        </div>
      </div>
    </Dialog>
  )
}

type GroupDetailSheetProps = {
  groupLabel: (id: string) => string
  displayName?: string
  save?: GroupDetailSave
  defaultModel?: string
  onDefaultModelChange: (model: string | undefined) => void
  color?: GroupColor
  onColorChange: (color: GroupColor | undefined) => void
  groupName: string | null
  onOpenChange: (open: boolean) => void
  registry: RegistryEntry[]
  topupGroupRatio: string
  userUsableGroups: string
  groupGroupRatio: string
  autoGroups: string[]
  groupSpecialUsableGroup: string
}

type VisibilityRule = {
  userGroup: string
  visible: boolean
  description: string
}

function parseSpecialGroupKey(rawKey: string): {
  visible: boolean
  groupName: string
} {
  if (rawKey.startsWith('-:')) {
    return { visible: false, groupName: rawKey.slice(2) }
  }
  if (rawKey.startsWith('+:')) {
    return { visible: true, groupName: rawKey.slice(2) }
  }
  return { visible: true, groupName: rawKey }
}

function GroupDetailSheet(props: GroupDetailSheetProps) {
  const { t } = useTranslation()
  const name = props.groupName
  const [saveError, setSaveError] = useState<string>()

  const colorLabels: Record<GroupColor, string> = {
    blue: t('Blue'),
    teal: t('Teal'),
    green: t('Green'),
    amber: t('Amber'),
    red: t('Red'),
    purple: t('Purple'),
    pink: t('Pink'),
    grey: t('Grey'),
  }
  const colorOptions = [
    { value: 'auto', label: t('Auto') },
    ...GROUP_COLORS.map((color) => ({
      value: color,
      label: (
        <span className='inline-flex items-center gap-2'>
          <span
            aria-hidden='true'
            className={`size-3 rounded-full ${colorToBgClass[color]}`}
          />
          {colorLabels[color]}
        </span>
      ),
    })),
  ]

  const detail = useMemo(() => {
    if (!name) return null

    const entry = props.registry.find((item) => item.name === name)
    const topupMap = parseRatioMap(props.topupGroupRatio)
    const usableMap = parseUsableMap(props.userUsableGroups)
    const overrideMap = parseNestedRatioMap(props.groupGroupRatio)
    const specialMap = safeJsonParse<Record<string, Record<string, string>>>(
      props.groupSpecialUsableGroup,
      { fallback: {}, silent: true }
    )

    // Overrides that apply when other user groups bill as this group
    const incomingOverrides: { userGroup: string; ratio: number }[] = []
    for (const [userGroup, overrides] of Object.entries(overrideMap)) {
      if (Object.hasOwn(overrides, name)) {
        incomingOverrides.push({ userGroup, ratio: overrides[name] })
      }
    }

    // Overrides that apply when users of this group bill as other groups
    const outgoingOverrides = Object.entries(overrideMap[name] ?? {}).map(
      ([targetGroup, ratio]) => ({ targetGroup, ratio })
    )

    // Visibility rules targeting this group
    const visibilityRules: VisibilityRule[] = []
    for (const [userGroup, inner] of Object.entries(specialMap)) {
      if (typeof inner !== 'object' || inner === null) continue
      for (const [rawKey, desc] of Object.entries(inner)) {
        const parsed = parseSpecialGroupKey(rawKey)
        if (parsed.groupName !== name) continue
        visibilityRules.push({
          userGroup,
          visible: parsed.visible,
          description: typeof desc === 'string' ? desc : '',
        })
      }
    }

    const autoIndex = props.autoGroups.indexOf(name)

    return {
      ratio: entry?.ratio,
      topupRatio: Object.hasOwn(topupMap, name) ? String(topupMap[name]) : null,
      selectable: Object.hasOwn(usableMap, name),
      description: String(usableMap[name] ?? ''),
      incomingOverrides,
      outgoingOverrides,
      visibilityRules,
      autoIndex,
    }
  }, [
    name,
    props.registry,
    props.topupGroupRatio,
    props.userUsableGroups,
    props.groupGroupRatio,
    props.autoGroups,
    props.groupSpecialUsableGroup,
  ])

  return (
    <Sheet
      open={name !== null}
      onOpenChange={(open) => {
        if (!props.save?.isSaving) props.onOpenChange(open)
      }}
    >
      <SheetContent
        side='right'
        className={sideDrawerContentClassName(
          'pt-[env(safe-area-inset-top,0px)] pr-[env(safe-area-inset-right,0px)] pb-[env(safe-area-inset-bottom,0px)] pl-[env(safe-area-inset-left,0px)] sm:max-w-lg [&>[data-slot=sheet-close]]:top-[calc(env(safe-area-inset-top,0px)+0.75rem)] [&>[data-slot=sheet-close]]:right-[calc(env(safe-area-inset-right,0px)+0.75rem)]'
        )}
      >
        <SheetHeader className={sideDrawerHeaderClassName('pr-14 sm:pr-16')}>
          <SheetTitle
            className='line-clamp-2 break-all'
            title={props.displayName || name || undefined}
          >
            {t('Group details')}
            {name ? `: ${props.displayName || name}` : ''}
          </SheetTitle>
          <SheetDescription>
            {props.displayName && props.displayName !== name
              ? `${t('Group identifier')} · ${name}`
              : t('Everything configured for this group, in one place.')}
          </SheetDescription>
        </SheetHeader>

        {detail && (
          <div
            className={sideDrawerFormClassName('gap-5')}
            inert={props.save?.isSaving}
          >
            <div className='flex flex-wrap items-center justify-between gap-2'>
              <Label htmlFor='group-detail-color'>{t('Group color')}</Label>
              <Select
                value={props.color ?? 'auto'}
                items={colorOptions}
                onValueChange={(value) => {
                  if (value === 'auto' || isGroupColor(value)) {
                    props.onColorChange(value === 'auto' ? undefined : value)
                  }
                }}
              >
                <SelectTrigger id='group-detail-color' className='min-w-32'>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent alignItemWithTrigger={false}>
                  {colorOptions.map((option) => (
                    <SelectItem key={option.value} value={option.value}>
                      {option.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
            {name && (
              <GroupDefaultModelField
                group={name}
                value={props.defaultModel}
                onChange={props.onDefaultModelChange}
              />
            )}
            <section className='space-y-2'>
              <h3 className='text-sm font-semibold'>{t('Overview')}</h3>
              <dl className='space-y-1.5 text-sm'>
                <div className='flex justify-between'>
                  <dt className='text-muted-foreground'>{t('Ratio')}</dt>
                  <dd className='font-medium'>{detail.ratio ?? '-'}</dd>
                </div>
                <div className='flex justify-between'>
                  <dt className='text-muted-foreground'>{t('Top-up ratio')}</dt>
                  <dd className='font-medium'>
                    {detail.topupRatio ?? t('Not set')}
                  </dd>
                </div>
                <div className='flex justify-between'>
                  <dt className='text-muted-foreground'>
                    {t('User selectable')}
                  </dt>
                  <dd className='font-medium'>
                    {detail.selectable ? t('Yes') : t('No')}
                  </dd>
                </div>
                {detail.selectable && detail.description && (
                  <div className='flex justify-between gap-4'>
                    <dt className='text-muted-foreground'>
                      {t('Description')}
                    </dt>
                    <dd className='text-right font-medium'>
                      {detail.description}
                    </dd>
                  </div>
                )}
                <div className='flex justify-between'>
                  <dt className='text-muted-foreground'>
                    {t('Auto group order')}
                  </dt>
                  <dd className='font-medium'>
                    {detail.autoIndex >= 0
                      ? t('Position {{position}}', {
                          position: detail.autoIndex + 1,
                        })
                      : t('Not included')}
                  </dd>
                </div>
              </dl>
            </section>

            <section className='space-y-2'>
              <h3 className='text-sm font-semibold'>
                {t('Ratio overrides when billed as this group')}
              </h3>
              {detail.incomingOverrides.length === 0 ? (
                <p className='text-muted-foreground text-sm'>{t('None')}</p>
              ) : (
                <ul className='space-y-1 text-sm'>
                  {detail.incomingOverrides.map((item) => (
                    <li
                      key={item.userGroup}
                      className='flex justify-between rounded-md border px-3 py-1.5'
                    >
                      <span>
                        {t('Users in {{group}}', {
                          group: props.groupLabel(item.userGroup),
                        })}
                      </span>
                      <span className='font-medium'>{item.ratio}</span>
                    </li>
                  ))}
                </ul>
              )}
            </section>

            <section className='space-y-2'>
              <h3 className='text-sm font-semibold'>
                {t('Ratio overrides for users of this group')}
              </h3>
              {detail.outgoingOverrides.length === 0 ? (
                <p className='text-muted-foreground text-sm'>{t('None')}</p>
              ) : (
                <ul className='space-y-1 text-sm'>
                  {detail.outgoingOverrides.map((item) => (
                    <li
                      key={item.targetGroup}
                      className='flex justify-between rounded-md border px-3 py-1.5'
                    >
                      <span>
                        {t('When billed as {{group}}', {
                          group: props.groupLabel(item.targetGroup),
                        })}
                      </span>
                      <span className='font-medium'>{item.ratio}</span>
                    </li>
                  ))}
                </ul>
              )}
            </section>

            <section className='space-y-2'>
              <h3 className='text-sm font-semibold'>
                {t('Special visibility rules')}
              </h3>
              {detail.visibilityRules.length === 0 ? (
                <p className='text-muted-foreground text-sm'>{t('None')}</p>
              ) : (
                <ul className='space-y-1 text-sm'>
                  {detail.visibilityRules.map((rule) => (
                    <li
                      key={`${rule.userGroup}-${rule.visible}`}
                      className='flex items-center justify-between rounded-md border px-3 py-1.5'
                    >
                      <span>
                        {rule.visible
                          ? t('Extra visible to {{group}}', {
                              group: props.groupLabel(rule.userGroup),
                            })
                          : t('Hidden from {{group}}', {
                              group: props.groupLabel(rule.userGroup),
                            })}
                      </span>
                      <StatusBadge
                        variant={rule.visible ? 'info' : 'danger'}
                        copyable={false}
                      >
                        {rule.visible ? t('Visible') : t('Hidden')}
                      </StatusBadge>
                    </li>
                  ))}
                </ul>
              )}
            </section>
          </div>
        )}
        {detail && props.save && (
          <SheetFooter
            className={sideDrawerFooterClassName(
              'flex shrink-0 flex-row flex-wrap items-center justify-between sm:justify-between'
            )}
          >
            <div className='min-w-0 text-sm' aria-live='polite'>
              {saveError && (
                <span role='alert' className='text-destructive'>
                  {saveError}
                </span>
              )}
              {!saveError && props.save.isDirty && (
                <span className='text-muted-foreground'>
                  {t('Unsaved changes')}
                </span>
              )}
            </div>
            <Button
              type='button'
              className='ms-auto h-auto min-h-9 max-w-full text-center whitespace-normal'
              disabled={props.save.disabled}
              onClick={async () => {
                setSaveError(undefined)
                const error = await props.save?.submit()
                if (error) setSaveError(error)
                else props.onOpenChange(false)
              }}
            >
              {props.save.isSaving ? t('Saving...') : t('Save this group')}
            </Button>
          </SheetFooter>
        )}
      </SheetContent>
    </Sheet>
  )
}
