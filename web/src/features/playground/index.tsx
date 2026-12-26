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
import { Link } from '@tanstack/react-router'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { pricingQueryOptions } from '@/features/pricing/api'
import { isSidebarModuleEnabled } from '@/lib/nav-modules'

import { PlaygroundChat } from './components/chat/playground-chat'
import { PlaygroundImages } from './components/images/playground-images'
import { PlaygroundInput } from './components/input/playground-input'
import { defaultImageSettings } from './constants'
import {
  useChatHandler,
  usePlaygroundConversation,
  usePlaygroundOptions,
  usePlaygroundState,
} from './hooks'

export function Playground({
  initial,
}: { initial?: { model?: string; line?: string } } = {}) {
  const { t } = useTranslation()
  const [imageSettings, setImageSettings] = useState(defaultImageSettings)
  const [draft, setDraft] = useState('')
  const [requireMatch, setRequireMatch] = useState(!!initial?.model)
  const {
    config,
    parameterEnabled,
    messages,
    isLoadingMessages,
    models,
    groups,
    updateMessages,
    setModels,
    setGroups,
    updateConfig,
    updateParameterEnabled,
    clearMessages,
    searchEnabled,
    setSearchEnabled,
  } = usePlaygroundState(initial)

  const [panelOpen, setPanelOpen] = useState(false)
  const catalog = useQuery({
    ...pricingQueryOptions,
    enabled: panelOpen,
    retry: false,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    refetchInterval: false,
    meta: { errorToast: false },
  })
  const available = useMemo(
    () =>
      catalog.isSuccess &&
      Array.isArray(catalog.data?.data) &&
      catalog.data.data.some(
        (model) =>
          model?.model_name === config.model &&
          Array.isArray(model.capabilities) &&
          model.capabilities.includes('web_search')
      ),
    [catalog.isSuccess, catalog.data, config.model]
  )
  const webSearch = available && searchEnabled
  if (!available && searchEnabled) setSearchEnabled(false)

  const supportsImages = models.some(
    (m) => m.value === config.model && m.images
  )
  const { sendChat, stopGeneration, isGenerating } = useChatHandler({
    config,
    supportsImages,
    imageSettings,
    lineLabel: groups.find((g) => g.value === config.group)?.label,
    parameterEnabled,
    webSearch,
    onMessageUpdate: updateMessages,
  })

  const {
    editingMessageKey,
    handleSendMessage,
    handleRegenerateMessage,
    handleEditMessage,
    handleEditOpenChange,
    applyEdit,
    handleDeleteMessage,
  } = usePlaygroundConversation({
    messages,
    updateMessages,
    sendChat,
  })

  const handleClearMessages = () => {
    handleEditOpenChange(false)
    clearMessages()
  }

  const options = usePlaygroundOptions({
    requireMatch,
    currentGroup: config.group,
    currentModel: config.model,
    setGroups,
    setModels,
    updateConfig,
  })

  let notice = ''
  if (options.failed) notice = options.failureTitle
  else if (options.noGroups) notice = t('No line found.')
  else if (options.noModels) notice = t('No models on this line. Switch lines.')
  else if (options.modelUnavailable) {
    notice = t('Choose another model. {{model}} is unavailable on this line.', {
      model: config.model,
    })
  }
  return (
    <div className='relative flex size-full min-h-0 flex-col overflow-hidden'>
      {/* Full-width scroll container: scrolling works even over side whitespace */}
      <div className='flex min-h-0 flex-1 flex-col overflow-hidden'>
        <PlaygroundChat
          messages={messages}
          isLoadingMessages={isLoadingMessages}
          onRegenerateMessage={
            options.ready ? handleRegenerateMessage : undefined
          }
          onEditMessage={handleEditMessage}
          onDeleteMessage={handleDeleteMessage}
          onSelectPrompt={(prompt) =>
            setDraft((prev) => (prev.trim() ? `${prev}\n${prompt}` : prompt))
          }
          isGenerating={isGenerating}
          editingKey={editingMessageKey}
          onCancelEdit={handleEditOpenChange}
          onSaveEdit={(newContent) => applyEdit(newContent, false)}
          onSaveEditAndSubmit={
            options.ready
              ? (newContent) => applyEdit(newContent, true)
              : undefined
          }
        />
      </div>

      {/* Input area: center content and constrain to the same container width */}
      <div className='mx-auto w-full max-w-4xl'>
        <div className='flex items-center justify-between gap-2 px-2 text-sm'>
          <PlaygroundImages
            settings={imageSettings}
            onSettingsChange={setImageSettings}
            model={config.model}
            group={config.group}
            enabled={options.ready && supportsImages}
            generating={isGenerating}
          />
          {notice && (
            <Collapsible
              className='flex min-h-10 min-w-0 flex-wrap items-center gap-1 py-1'
              role='status'
            >
              <span
                className='max-h-20 overflow-y-auto wrap-anywhere'
                title={notice}
              >
                {notice}
              </span>
              {(options.failed || options.noGroups) && (
                <Button variant='outline' onClick={options.retry}>
                  {t('Retry')}
                </Button>
              )}
              {options.failed &&
                options.loadError &&
                options.loadError !== notice && (
                  <>
                    <CollapsibleTrigger
                      render={<Button variant='link' className='px-1' />}
                    >
                      {t('Failure reason')}
                    </CollapsibleTrigger>
                    <CollapsibleContent className='max-h-20 basis-full overflow-y-auto wrap-anywhere'>
                      {options.loadError}
                    </CollapsibleContent>
                  </>
                )}
            </Collapsible>
          )}
          {!notice && isSidebarModuleEnabled('console', 'token') && (
            <Link
              className='text-primary ml-auto inline-flex min-h-10 min-w-0 items-center text-end hover:underline'
              to='/keys'
              search={{
                model: config.model || undefined,
                line: config.group || undefined,
              }}
            >
              {t('Verify an API key')}
            </Link>
          )}
        </div>
        <PlaygroundInput
          draft={draft}
          onDraftChange={setDraft}
          search={{
            available,
            enabled: webSearch,
            onChange: setSearchEnabled,
            onPanelOpenChange: setPanelOpen,
          }}
          config={config}
          disabled={isGenerating}
          groups={groups}
          groupValue={config.group}
          isGenerating={isGenerating}
          isModelLoading={options.isLoadingModels}
          modelValue={options.ready ? config.model : ''}
          models={models}
          onGroupChange={(value) => {
            if (value !== config.group) {
              setRequireMatch(true)
              updateConfig('group', value)
            }
          }}
          onConfigChange={updateConfig}
          onClearMessages={handleClearMessages}
          onModelChange={(value) => {
            if (value !== config.model) updateConfig('model', value)
          }}
          onParameterEnabledChange={updateParameterEnabled}
          onStop={stopGeneration}
          onSubmit={handleSendMessage}
          parameterEnabled={parameterEnabled}
          hasMessages={messages.length > 0}
        />
      </div>
    </div>
  )
}
