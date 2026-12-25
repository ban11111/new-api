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
import chatbox from '@/assets/brand-icons/chatbox.png'
import kelivo from '@/assets/brand-icons/kelivo.png'
import rikkahub from '@/assets/brand-icons/rikkahub.png'
import { getPublicApiBaseUrl } from '@/lib/api-endpoint'

export const mobileIcons = { kelivo, chatbox, rikkahub }

export const mobileNames = {
  kelivo: 'Kelivo',
  chatbox: 'Chatbox',
  rikkahub: 'RikkaHub',
} as const

export type MobileClient = keyof typeof mobileNames

export function mobileModels(
  selected: string | undefined,
  available: string[]
) {
  return [
    ...new Set(
      selected && available.includes(selected)
        ? [selected, ...available]
        : available
    ),
  ]
}

export function mobileConfig(
  client: MobileClient,
  baseUrl: string,
  name: string,
  apiKey: string,
  models: string[],
  family?: string,
  toolModels?: ReadonlySet<string>,
  imageModels: string[] = []
) {
  const root = getPublicApiBaseUrl(baseUrl)
  if (!root.startsWith('https://') || !apiKey || !models.length) return null
  // Kelivo imports provider credentials only. Models are added in the app.
  const provider = { type: 'openai', name, apiKey, baseUrl: `${root}/v1` }
  const images = [...new Set(imageModels)].filter((id) => !models.includes(id))
  const config =
    client === 'chatbox'
      ? {
          id:
            encodeURIComponent(root.slice(8)) +
            (family ? `-${family.replaceAll(' + ', '-')}` : ''),
          name,
          type: 'openai',
          isCustom: true,
          urls: { website: new URL(root).origin },
          settings: {
            // Chatbox appends /images/generations directly to apiHost.
            apiHost: `${root}/v1`,
            apiPath: '/chat/completions',
            apiKey,
            models: [
              ...models.map((modelId) =>
                toolModels?.has(modelId)
                  ? { modelId, capabilities: ['tool_use'] }
                  : { modelId }
              ),
              ...images.map((modelId) => ({ modelId, type: 'image' })),
            ],
          },
        }
      : {
          ...provider,
          ...(client === 'rikkahub' && {
            customHeaders: [{ name: 'X-Starlace-Models', value: 'chat' }],
            models: [
              ...models.map((modelId) => ({
                modelId,
                displayName: modelId,
                ...(toolModels?.has(modelId) && { abilities: ['TOOL'] }),
              })),
              ...images.map((modelId) => ({
                modelId,
                displayName: modelId,
                type: 'IMAGE',
                outputModalities: ['IMAGE'],
              })),
            ],
          }),
        }
  const json = JSON.stringify(config)
  const bytes = new TextEncoder().encode(json)
  // Leave room for the prefix and Base64 within a level-M QR code.
  if (client !== 'chatbox' && bytes.length > 1700) return null
  if (client === 'chatbox' && bytes.length > 6000) return { json, value: '' }
  const encoded = btoa(String.fromCharCode(...bytes))
  if (client === 'chatbox') {
    return {
      json,
      value: `chatbox://provider/import?config=${encodeURIComponent(encoded)}`,
    }
  }
  return { json, value: `ai-provider:v1:${encoded}` }
}

export const appDownloads = {
  kelivo: 'https://kelivo.psycheas.top/downloads',
  chatbox: 'https://chatboxai.app/en/download',
  rikkahub: 'https://rikka-ai.com/download',
}
