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
import { GlobeIcon, XIcon } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import {
  PromptInput,
  PromptInputFooter,
  PromptInputHeader,
  PromptInputAttachment,
  PromptInputAttachments,
  type AttachmentsContext,
  PromptInputTextarea,
  type PromptInputMessage,
} from '@/components/ai-elements/prompt-input'
import { Button } from '@/components/ui/button'

import { AttachmentError, prepareAttachment } from '../../lib'
import type {
  ModelOption,
  PlaygroundAttachment,
  GroupOption,
  ParameterEnabled,
  PlaygroundSearch,
  PlaygroundConfig,
} from '../../types'
import { PlaygroundInputControls } from './playground-input-controls'
import { PlaygroundInputTools } from './playground-input-tools'

interface PlaygroundInputProps {
  draft?: string
  onDraftChange?: (value: string) => void
  search?: PlaygroundSearch
  config: PlaygroundConfig
  onSubmit: (text: string, attachment?: PlaygroundAttachment) => void
  onStop?: () => void
  disabled?: boolean
  isGenerating?: boolean
  models: ModelOption[]
  modelValue: string
  onModelChange: (value: string) => void
  isModelLoading?: boolean
  groups: GroupOption[]
  groupValue: string
  onGroupChange: (value: string) => void
  hasMessages?: boolean
  onConfigChange: <K extends keyof PlaygroundConfig>(
    key: K,
    value: PlaygroundConfig[K]
  ) => void
  onClearMessages?: () => void
  onParameterEnabledChange: (
    key: keyof ParameterEnabled,
    value: boolean
  ) => void
  parameterEnabled: ParameterEnabled
}

export function PlaygroundInput({
  config,
  draft,
  onDraftChange,
  search,
  onSubmit,
  onStop,
  disabled,
  isGenerating,
  models,
  modelValue,
  onModelChange,
  isModelLoading = false,
  groups,
  groupValue,
  onGroupChange,
  hasMessages = false,
  onConfigChange,
  onClearMessages,
  onParameterEnabledChange,
  parameterEnabled,
}: PlaygroundInputProps) {
  const { t } = useTranslation()
  const [localText, setLocalText] = useState('')
  const text = draft ?? localText
  const setText = onDraftChange ?? setLocalText
  const [attachment, setAttachment] = useState<PlaygroundAttachment>()
  const [processing, setProcessing] = useState(false)
  const controller = useRef<AbortController | null>(null)
  useEffect(() => () => controller.current?.abort(), [])

  const add = async (files: FileList | File[]) => {
    if (disabled || controller.current || !files.length) return
    if (attachment || files.length !== 1) {
      toast.error(t('Attach one file at a time.'))
      return
    }
    controller.current = new AbortController()
    const { signal } = controller.current
    setProcessing(true)
    try {
      setAttachment(await prepareAttachment(files[0], signal))
    } catch (error) {
      if (signal.aborted) return
      toast.error(
        error instanceof AttachmentError
          ? error.message
          : t('Could not read this file.')
      )
    } finally {
      controller.current = null
      setProcessing(false)
    }
  }

  const files: AttachmentsContext['files'] = []
  if (attachment) {
    const image = attachment.kind === 'image'
    files.push({
      type: 'file',
      id: 'draft',
      filename: attachment.name,
      mediaType: image
        ? attachment.value.slice(5, attachment.value.indexOf(';'))
        : 'text/plain',
      url: image ? attachment.value : '',
    })
  }
  const remove = () => setAttachment(undefined)
  const handleSubmit = (message: PromptInputMessage): void | false => {
    if (
      disabled ||
      controller.current ||
      isModelLoading ||
      !models.some((m) => m.value === modelValue) ||
      (!message.text?.trim() && !attachment)
    ) {
      return false
    }
    onSubmit(message.text?.trim() ? message.text : '', attachment)
    setText('')
  }

  return (
    <div className='min-w-0 px-1 pb-[env(safe-area-inset-bottom)] md:pb-[max(1rem,env(safe-area-inset-bottom))]'>
      <PromptInput
        attachments={{ files, add, remove, clear: remove }}
        className='relative min-w-0'
        groupClassName='has-disabled:opacity-100 bg-background/95 dark:bg-background/80 border-border/70 shadow-[0_18px_60px_-32px_rgba(0,0,0,0.65)] ring-1 ring-foreground/5 rounded-xl overflow-hidden transition-all duration-200 focus-within:border-primary/45 focus-within:ring-primary/15 focus-within:shadow-[0_22px_70px_-34px_rgba(0,0,0,0.75)]'
        onSubmit={handleSubmit}
      >
        {(processing || files.length > 0 || search?.enabled) && (
          <PromptInputHeader
            className='min-w-0 gap-1 px-3 pt-2 pb-0 sm:flex-nowrap sm:gap-2'
            role='status'
          >
            {search?.enabled && (
              <Button
                type='button'
                variant='secondary'
                aria-pressed='true'
                className='text-primary h-10 shrink-0 rounded-full px-3'
                onClick={() => search.onChange(false)}
              >
                <GlobeIcon />
                {t('Web search')}
                <XIcon />
              </Button>
            )}
            {processing && t('Processing...')}
            {attachment && (
              <div className='flex w-full min-w-0 items-center gap-2 sm:w-auto'>
                <PromptInputAttachments>
                  {(file) => (
                    <PromptInputAttachment
                      data={file}
                      previewText={
                        attachment?.kind === 'text'
                          ? attachment.value
                          : undefined
                      }
                    />
                  )}
                </PromptInputAttachments>
                <span className='max-w-[45%] shrink-0 text-xs'>
                  {t('This message only')}
                </span>
              </div>
            )}
          </PromptInputHeader>
        )}
        <PromptInputTextarea
          autoComplete='off'
          autoCorrect='off'
          autoCapitalize='off'
          spellCheck={false}
          className='max-h-[min(12rem,25dvh)] min-h-16 px-4 py-3 text-base leading-7 md:min-h-24 [@media(max-height:500px)]:min-h-11 [@media(max-height:500px)]:py-2'
          disabled={disabled}
          onChange={(event) => setText(event.target.value)}
          placeholder={
            !search?.enabled &&
            models.some((m) => m.value === modelValue && m.images)
              ? t('Ask or create an image (images billed separately)')
              : t('Ask anything')
          }
          value={text}
        />

        <PromptInputFooter className='border-border/60 bg-muted/20 dark:bg-muted/10 border-t px-3 py-2.5 backdrop-blur'>
          <PlaygroundInputControls
            disabled={disabled || processing}
            groups={groups}
            groupValue={groupValue}
            isGenerating={isGenerating}
            isModelLoading={isModelLoading}
            models={models}
            modelValue={modelValue}
            onGroupChange={onGroupChange}
            onModelChange={onModelChange}
            onStop={onStop}
            text={text}
            tools={
              <PlaygroundInputTools
                config={config}
                search={search}
                disabled={disabled || processing}
                hasMessages={hasMessages}
                onConfigChange={onConfigChange}
                onClearMessages={() => {
                  remove()
                  onClearMessages?.()
                }}
                onParameterEnabledChange={onParameterEnabledChange}
                parameterEnabled={parameterEnabled}
              />
            }
          />
        </PromptInputFooter>
      </PromptInput>
    </div>
  )
}
