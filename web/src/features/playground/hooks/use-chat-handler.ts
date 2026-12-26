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
import { useCallback, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { useAuthStore } from '@/stores/auth-store'

import { sendChatCompletion } from '../api'
import { ERROR_MESSAGES } from '../constants'
import {
  applyStreamingChunk,
  updateCurrentVersionContent,
  buildChatCompletionPayload,
  updateAssistantMessageWithError,
  updateLastAssistantMessage,
  parseRequestErrorDetails,
  applyChatCompletionResponse,
  completeAssistantMessage,
  hasChatCompletionChoice,
  isAssistantMessageFinal,
  isAssistantMessagePending,
} from '../lib'
import { imageHistory, readImage } from '../lib/storage/images'
import { requestImageTurn } from '../lib/streaming/image-response'
import { imageTurn } from '../lib/streaming/image-turn'
import type {
  ChatCompletionRequest,
  ImageSettings,
  Message,
  PlaygroundAttachment,
  PlaygroundConfig,
  ParameterEnabled,
} from '../types'
import { useStreamRequest } from './use-stream-request'

interface UseChatHandlerOptions {
  imageSettings: ImageSettings
  supportsImages?: boolean
  lineLabel?: string
  webSearch?: boolean
  config: PlaygroundConfig
  parameterEnabled: ParameterEnabled
  onMessageUpdate: (updater: (prev: Message[]) => Message[]) => void
}

const KNOWN_ERROR_MESSAGES = new Set<string>(Object.values(ERROR_MESSAGES))
const STREAM_UPDATE_FLUSH_MS = 50

type PendingStreamChunks = {
  generation: number
  content: string
  reasoning: string
}

function mergePendingStreamChunk(
  currentChunk: string,
  nextChunk: string
): string {
  if (!currentChunk || !nextChunk.startsWith(currentChunk)) {
    return currentChunk + nextChunk
  }

  return nextChunk
}

/**
 * Hook for handling chat message sending and receiving
 */
export function useChatHandler({
  config,
  lineLabel,
  supportsImages,
  imageSettings,
  webSearch,
  parameterEnabled,
  onMessageUpdate,
}: UseChatHandlerOptions) {
  const { t } = useTranslation()
  const { sendStreamRequest, stopStream, isStreaming } = useStreamRequest()
  const [isRequesting, setIsRequesting] = useState(false)
  const abortControllerRef = useRef<AbortController | null>(null)
  const firstChunkAt = useRef<number | undefined>(undefined)
  const requestGenerationRef = useRef(0)
  const pendingStreamChunksRef = useRef<PendingStreamChunks>({
    generation: 0,
    content: '',
    reasoning: '',
  })
  const streamFlushTimerRef = useRef<number | null>(null)

  const discardPendingStreamUpdates = useCallback((generation: number) => {
    if (streamFlushTimerRef.current !== null) {
      window.clearTimeout(streamFlushTimerRef.current)
      streamFlushTimerRef.current = null
    }
    pendingStreamChunksRef.current = {
      generation,
      content: '',
      reasoning: '',
    }
  }, [])

  const flushStreamUpdates = useCallback(
    (generation: number) => {
      if (generation !== requestGenerationRef.current) return
      if (streamFlushTimerRef.current !== null) {
        window.clearTimeout(streamFlushTimerRef.current)
        streamFlushTimerRef.current = null
      }

      const pendingChunks = pendingStreamChunksRef.current
      if (pendingChunks.generation !== generation) return
      if (!pendingChunks.reasoning && !pendingChunks.content) {
        return
      }

      pendingStreamChunksRef.current = {
        generation,
        content: '',
        reasoning: '',
      }
      onMessageUpdate((prev) => {
        if (generation !== requestGenerationRef.current) return prev
        return updateLastAssistantMessage(prev, (message) => {
          let updatedMessage = message

          if (pendingChunks.reasoning) {
            updatedMessage = applyStreamingChunk(
              updatedMessage,
              'reasoning',
              pendingChunks.reasoning
            )
          }

          if (pendingChunks.content) {
            updatedMessage = applyStreamingChunk(
              updatedMessage,
              'content',
              pendingChunks.content
            )
          }

          return updatedMessage
        })
      })
    },
    [onMessageUpdate]
  )

  const scheduleStreamFlush = useCallback(
    (generation: number) => {
      if (generation !== requestGenerationRef.current) return
      if (streamFlushTimerRef.current !== null) {
        return
      }

      streamFlushTimerRef.current = window.setTimeout(() => {
        flushStreamUpdates(generation)
      }, STREAM_UPDATE_FLUSH_MS)
    },
    [flushStreamUpdates]
  )

  useEffect(
    () => () => {
      requestGenerationRef.current += 1
      if (streamFlushTimerRef.current !== null) {
        window.clearTimeout(streamFlushTimerRef.current)
      }
      abortControllerRef.current?.abort()
      abortControllerRef.current = null
    },
    []
  )

  const getDisplayError = useCallback(
    (error: string) => {
      if (KNOWN_ERROR_MESSAGES.has(error)) {
        return t(error)
      }

      const connectionClosedSuffix = `: ${ERROR_MESSAGES.CONNECTION_CLOSED}`
      if (error.endsWith(connectionClosedSuffix)) {
        return `${error.slice(0, -ERROR_MESSAGES.CONNECTION_CLOSED.length)}${t(
          ERROR_MESSAGES.CONNECTION_CLOSED
        )}`
      }

      return error
    },
    [t]
  )

  // Handle stream update
  const handleStreamUpdate = useCallback(
    (generation: number, type: 'reasoning' | 'content', chunk: string) => {
      if (generation !== requestGenerationRef.current) return
      if (pendingStreamChunksRef.current.generation !== generation) return
      firstChunkAt.current ??= Date.now()
      pendingStreamChunksRef.current[type] = mergePendingStreamChunk(
        pendingStreamChunksRef.current[type],
        chunk
      )
      scheduleStreamFlush(generation)
    },
    [scheduleStreamFlush]
  )

  // Handle stream complete
  const handleStreamComplete = useCallback(
    (
      generation: number,
      sources?: Message['sources'],
      tokens?: number,
      requestId?: string
    ) => {
      if (generation !== requestGenerationRef.current) return
      const first = firstChunkAt.current
      flushStreamUpdates(generation)
      setIsRequesting(false)
      onMessageUpdate((prev) => {
        if (generation !== requestGenerationRef.current) return prev
        return updateLastAssistantMessage(prev, (message) =>
          isAssistantMessageFinal(message)
            ? message
            : completeAssistantMessage({
                ...message,
                sources,
                testInfo: message.testInfo && {
                  ...message.testInfo,
                  tokens,
                  requestId,
                  firstMs:
                    first && message.startedAt
                      ? Math.max(0, first - message.startedAt)
                      : undefined,
                },
              })
        )
      })
    },
    [flushStreamUpdates, onMessageUpdate]
  )

  // Handle stream error
  const handleStreamError = useCallback(
    (generation: number, error: string, errorCode?: string) => {
      if (generation !== requestGenerationRef.current) return
      flushStreamUpdates(generation)
      setIsRequesting(false)
      const displayError = getDisplayError(error)

      const errorTitle = t(ERROR_MESSAGES.API_REQUEST_ERROR)
      onMessageUpdate((prev) => {
        if (generation !== requestGenerationRef.current) return prev
        return updateAssistantMessageWithError(
          prev,
          displayError,
          errorCode,
          errorTitle
        )
      })
    },
    [flushStreamUpdates, getDisplayError, onMessageUpdate, t]
  )

  // Send streaming chat request
  const sendStreamingChat = useCallback(
    (payload: ChatCompletionRequest) => {
      const generation = requestGenerationRef.current + 1
      requestGenerationRef.current = generation
      abortControllerRef.current?.abort()
      abortControllerRef.current = null
      discardPendingStreamUpdates(generation)
      setIsRequesting(true)
      void sendStreamRequest(
        payload,
        (type, chunk) => handleStreamUpdate(generation, type, chunk),
        (sources, tokens, requestId) =>
          handleStreamComplete(generation, sources, tokens, requestId),
        (error, errorCode) => handleStreamError(generation, error, errorCode)
      )
    },
    [
      sendStreamRequest,
      discardPendingStreamUpdates,
      handleStreamUpdate,
      handleStreamComplete,
      handleStreamError,
    ]
  )

  // Responses and non-streaming chat share cancellation and message ownership.
  const sendBufferedOrResponsesChat = useCallback(
    async (
      payload: ChatCompletionRequest,
      turn?: ReturnType<typeof imageTurn>,
      attachment?: PlaygroundAttachment
    ) => {
      const generation = requestGenerationRef.current + 1
      const abortController = new AbortController()

      requestGenerationRef.current = generation
      stopStream()
      discardPendingStreamUpdates(generation)
      abortControllerRef.current?.abort()
      abortControllerRef.current = abortController

      try {
        setIsRequesting(true)
        if (turn) {
          const owner = useAuthStore.getState().auth.user?.id
          if (!owner) throw new Error('Missing image owner')
          const user = String(owner)
          const { prompt, history, reference } = turn
          let source: Blob | string | undefined =
            attachment?.kind === 'image' ? attachment.value : undefined
          if (reference?.imageId) {
            const original =
              reference.unsavedImage ??
              (await readImage(user, reference.imageId).catch(() => undefined))
            if (original?.user === user) source = original.blob
          }
          const { signal } = abortController
          if (
            signal.aborted ||
            owner !== useAuthStore.getState().auth.user?.id
          ) {
            return
          }
          const { text, blob, tokens, requestId, sources } =
            await requestImageTurn(
              {
                model: payload.model,
                group: payload.group ?? config.group,
                chat: true,
                prompt,
                history,
                ...imageSettings,
                upload: attachment?.kind === 'image',
                document:
                  attachment?.kind === 'text' ? attachment.value : undefined,
                search: !!payload.web_search_options,
                missingReference: !!reference && !source,
                maxOutputTokens: payload.max_tokens,
                temperature: payload.temperature,
                topP: payload.top_p,
              },
              source,
              signal,
              payload.stream
                ? (type, chunk) => handleStreamUpdate(generation, type, chunk)
                : undefined,
              (phase) => {
                onMessageUpdate((prev) => {
                  if (
                    signal.aborted ||
                    generation !== requestGenerationRef.current ||
                    owner !== useAuthStore.getState().auth.user?.id
                  ) {
                    return prev
                  }
                  return updateLastAssistantMessage(prev, (message) => ({
                    ...message,
                    imageProgress: {
                      phase,
                      size: imageSettings.size,
                      startedAt: message.startedAt ?? Date.now(),
                    },
                  }))
                })
              }
            )
          if (signal.aborted) return
          flushStreamUpdates(generation)
          const first = firstChunkAt.current
          let imageId: string | undefined
          let unsavedImage: Message['unsavedImage']
          if (blob) {
            const bitmap = await createImageBitmap(blob)
            bitmap.close()
            const image = {
              user,
              id: crypto.randomUUID(),
              created: Date.now(),
              blob,
            }
            imageId = image.id
            try {
              await imageHistory(user, image)
            } catch {
              unsavedImage = image
            }
          }
          onMessageUpdate((prev) => {
            if (
              generation !== requestGenerationRef.current ||
              owner !== useAuthStore.getState().auth.user?.id
            ) {
              return prev
            }
            return updateLastAssistantMessage(prev, (message) =>
              completeAssistantMessage({
                ...updateCurrentVersionContent(message, text),
                imageId,
                sources,
                unsavedImage,
                testInfo: message.testInfo && {
                  ...message.testInfo,
                  tokens,
                  firstMs:
                    first && message.startedAt
                      ? Math.max(0, first - message.startedAt)
                      : undefined,
                  requestId,
                },
              })
            )
          })
          return
        }
        const response = await sendChatCompletion(
          payload,
          abortController.signal
        )
        if (
          abortController.signal.aborted ||
          requestGenerationRef.current !== generation
        ) {
          return
        }

        if (!hasChatCompletionChoice(response)) {
          handleStreamError(generation, ERROR_MESSAGES.API_REQUEST_ERROR)
          return
        }

        onMessageUpdate((prev) => {
          if (requestGenerationRef.current !== generation) return prev
          return updateLastAssistantMessage(prev, (message) => {
            const updatedMessage = applyChatCompletionResponse(
              message,
              response
            )

            return {
              ...(updatedMessage ?? message),
              testInfo: message.testInfo && {
                ...message.testInfo,
                tokens: Number.isSafeInteger(response.usage?.total_tokens)
                  ? response.usage?.total_tokens
                  : undefined,
                requestId: response.requestId,
              },
            }
          })
        })
      } catch (error: unknown) {
        if (
          abortController.signal.aborted ||
          requestGenerationRef.current !== generation
        ) {
          return
        }

        const { errorCode, errorMessage } = parseRequestErrorDetails(error)
        handleStreamError(
          generation,
          turn &&
            error instanceof Error &&
            error.message === 'No completed image'
            ? t('No image received. Check usage before retrying.')
            : errorMessage,
          errorCode
        )
      } finally {
        if (requestGenerationRef.current === generation) {
          abortControllerRef.current = null
          setIsRequesting(false)
        }
      }
    },
    [
      stopStream,
      config.group,
      imageSettings,
      flushStreamUpdates,
      handleStreamUpdate,
      t,
      discardPendingStreamUpdates,
      onMessageUpdate,
      handleStreamError,
    ]
  )

  // Send chat request (stream or non-stream based on config)
  const sendChat = useCallback(
    (messages: Message[], attachment?: PlaygroundAttachment) => {
      firstChunkAt.current = undefined
      onMessageUpdate((prev) =>
        updateLastAssistantMessage(prev, (message) => ({
          ...message,
          testInfo: { model: config.model, line: lineLabel || config.group },
        }))
      )
      const payload = buildChatCompletionPayload(
        messages,
        config,
        parameterEnabled,
        attachment,
        webSearch
      )
      const turn = supportsImages ? imageTurn(messages, attachment) : undefined
      if (turn) {
        void sendBufferedOrResponsesChat(payload, turn, attachment)
      } else if (config.stream) {
        sendStreamingChat(payload)
      } else {
        sendBufferedOrResponsesChat(payload)
      }
    },
    [
      config,
      lineLabel,
      supportsImages,
      onMessageUpdate,
      parameterEnabled,
      webSearch,
      sendStreamingChat,
      sendBufferedOrResponsesChat,
    ]
  )

  // Stop generation
  const stopGeneration = useCallback(() => {
    const stoppedGeneration = requestGenerationRef.current
    flushStreamUpdates(stoppedGeneration)
    const idleGeneration = stoppedGeneration + 1
    requestGenerationRef.current = idleGeneration
    discardPendingStreamUpdates(idleGeneration)
    stopStream()
    abortControllerRef.current?.abort()
    abortControllerRef.current = null
    setIsRequesting(false)
    onMessageUpdate((prev) => {
      if (requestGenerationRef.current !== idleGeneration) return prev
      return updateLastAssistantMessage(prev, (message) =>
        isAssistantMessagePending(message)
          ? completeAssistantMessage(message)
          : message
      )
    })
  }, [
    stopStream,
    flushStreamUpdates,
    discardPendingStreamUpdates,
    onMessageUpdate,
  ])

  return {
    sendChat,
    stopGeneration,
    isGenerating: isStreaming || isRequesting,
  }
}
