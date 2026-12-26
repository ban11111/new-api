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
import type { TFunction } from 'i18next'

// Coordinates are percentages of the uncropped image. A replacement covers
// the entire example value, including any request preview printed by the app.
export type Mark = [
  label: string,
  left: number,
  top: number,
  width: number,
  height: number,
  replacement?: 'url' | 'quoted' | 'json' | 'model' | 'chat' | 'messages',
]

export type Screenshot = { width: number; height: number; marks: Mark[] }

export function getScreenshots(t: TFunction) {
  const key = t('API Key')
  const base = t('Base URL')
  const name = t('Name')
  const model = t('Model')
  const effort = t('Reasoning Effort')
  const codex: Mark[] = [
    [model, 18, 5, 61, 8.6, 'model'],
    [effort, 8, 23, 42, 9],
    [base, 22, 58.4, 75, 8.8, 'quoted'],
  ]
  const gemini: Mark[] = [
    [model, 13, 11, 41, 42],
    [effort, 54, 11, 38, 84],
  ]
  const imports: Mark[] = [
    [t('App'), 5, 21, 56, 9],
    [name, 5, 38, 90, 10],
    [model, 5, 58, 90, 12],
    [t('Open CC Switch'), 66, 84, 29, 9],
  ]
  const gateway: Mark[] = [
    [key, 10, 52, 87, 5.5],
    [base, 10, 65, 87, 5.6, 'url'],
  ]
  return {
    'kelivo-import': {
      width: 660,
      height: 166,
      marks: [[t('Import provider'), 83, 13, 7, 31]],
    },
    'kelivo-models': {
      width: 660,
      height: 330,
      marks: [[t('Fetch Models'), 77.5, 66, 20, 21]],
    },
    'kelivo-test': {
      width: 660,
      height: 320,
      marks: [
        [t('Test Model'), 4, 49, 92, 20],
        [t('Test'), 79, 23, 16, 20],
      ],
    },
    'kelivo-chat': {
      width: 330,
      height: 212,
      marks: [
        [model, 7.5, 59, 12.4, 20],
        [t('Web Search'), 25.5, 59, 13, 20],
        [t('Tools'), 62.8, 59, 13, 20],
      ],
    },
    'kelivo-search': {
      width: 660,
      height: 350,
      marks: [
        [t('Web Search'), 83, 24, 13, 16],
        ['Bing (Local)', 4, 54, 92, 19],
      ],
    },
    'kelivo-tools': {
      width: 660,
      height: 620,
      marks: [
        [t('Local tools'), 4, 9, 28, 9],
        [t('Calculator'), 83, 88, 13, 10],
      ],
    },
    'chatbox-key': {
      width: 716,
      height: 408,
      marks: [
        [key, 1, 62, 98, 31],
        [t('Create API Key'), 63, 34, 36, 19],
      ],
    },
    'chatbox-import': {
      width: 716,
      height: 932,
      marks: [[t('Import to Chatbox'), 3.5, 58, 78, 9.5]],
    },
    'chatbox-save': {
      width: 780,
      height: 1250,
      marks: [
        [model, 3, 60, 94, 25],
        [t('Save'), 3, 90, 94, 6],
      ],
    },
    'chatbox-model': {
      width: 780,
      height: 784,
      marks: [[t('Select Model'), 2, 51, 96, 44]],
    },
    'claude-routing': {
      width: 1540,
      height: 345,
      marks: [
        [t('Route'), 15, 37, 12.5, 18.5],
        [t('Start routing'), 86, 68.5, 10.8, 19.5],
      ],
    },
    'create-key': {
      width: 620,
      height: 1030,
      marks: [
        [name, 4, 17, 92, 3.2],
        [t('Group'), 4, 23.8, 92, 7.7],
        [t('Expiration Time'), 4, 35.2, 49, 3.2],
        [t('Quota'), 4, 59.5, 92, 3.3],
        [t('Save changes'), 83.5, 95.3, 12.5, 3.2],
      ],
    },
    'import-codex': { width: 717, height: 566, marks: imports },
    'import-gemini': { width: 717, height: 566, marks: imports },
    'import-claude': {
      width: 717,
      height: 637,
      marks: [
        [t('App'), 5, 19, 56, 8],
        [name, 5, 34, 90, 9],
        [model, 5, 51, 90, 11],
        [t('Open CC Switch'), 66, 85, 29, 9],
      ],
    },
    'import-copilot': {
      width: 717,
      height: 1018,
      marks: [
        [t('Select models'), 5, 24, 90, 7],
        [t('Select an API format'), 5, 49, 90, 8],
        [t('Copy'), 74, 89, 22, 8],
      ],
    },
    'codex-terminal': {
      width: 1734,
      height: 324,
      marks: [
        [t('Command'), 5.6, 13, 84, 21],
        [t('Password prompt'), 2, 39, 36, 22],
      ],
    },
    'codex-keychain': {
      width: 1734,
      height: 786,
      marks: [
        [model, 16.5, 4.7, 56, 5.8, 'model'],
        [base, 20, 37.1, 76, 5.8, 'quoted'],
        [t('Authentication'), 6.9, 56, 89, 32],
      ],
    },
    'codex-toml': { width: 1570, height: 582, marks: codex },
    'codex-file': { width: 1570, height: 582, marks: codex },
    'codex-effort': {
      width: 1898,
      height: 632,
      marks: [[effort, 2, 45, 96, 10]],
    },
    'codex-models': {
      width: 1898,
      height: 888,
      marks: [[model, 2, 21, 96, 7]],
    },
    'codex-switch': {
      width: 1836,
      height: 949,
      marks: [
        [name, 6, 37, 43, 7],
        [key, 2, 72, 94, 7],
        [base, 2, 89, 94, 8, 'url'],
      ],
    },
    'claude-app': {
      width: 859,
      height: 762,
      marks: [
        [model, 68, 89, 30, 8],
        [effort, 2, 55, 94, 10],
      ],
    },
    'claude-desktop': {
      width: 2000,
      height: 1302,
      marks: [...gateway, [t('Direct'), 81, 80, 16, 6]],
    },
    'claude-effort': {
      width: 1898,
      height: 416,
      marks: [[effort, 26, 28, 48, 40]],
    },
    'gemini-model': {
      width: 1898,
      height: 1092,
      marks: [
        ['/model', 3, 6, 19, 9],
        [model, 4, 54, 86, 11],
      ],
    },
    antigravity: {
      width: 1380,
      height: 290,
      marks: [['Gemini API Key', 61, 55, 34, 24]],
    },
    'antigravity-model': {
      width: 2000,
      height: 1302,
      marks: [...gateway, ['genai', 10, 77, 87, 6]],
    },
    'agy-effort': { width: 837, height: 275, marks: gemini },
    'cc-menu': {
      width: 868,
      height: 360,
      marks: [
        [model, 13, 28, 44, 32],
        [effort, 57, 32, 37, 65],
      ],
    },
    'agy-config': {
      width: 888,
      height: 648,
      marks: [
        [base, 30.5, 16.7, 67, 5.3, 'json'],
        [model, 20, 44.5, 62, 5.6],
      ],
    },
    'agy-effort-cli': {
      width: 1898,
      height: 378,
      marks: [
        ['--effort high', 35, 63, 16, 14],
        [effort, 2, 89, 11, 10],
      ],
    },
    'cc-flash': {
      width: 1580,
      height: 716,
      marks: [
        [base, 2, 13, 95, 9.7, 'url'],
        [t('Add model'), 84, 51, 13, 9],
        [t('Models'), 7, 62, 77, 32],
      ],
    },
    'work-preset': {
      width: 2000,
      height: 1302,
      marks: [[t('Custom'), 28, 17, 34, 9]],
    },
    'work-form': {
      width: 2000,
      height: 1302,
      marks: [
        [t('Provider ID'), 10, 27, 87, 6],
        [key, 10, 68, 87, 6],
        [t('Endpoint'), 10, 85, 87, 6, 'url'],
      ],
    },
    buddy: {
      width: 1800,
      height: 1360,
      marks: [
        [base, 17, 37.5, 65, 5.2, 'url'],
        [key, 17, 49, 55, 5.5],
        [model, 17, 62, 65, 6],
        [t('Test'), 73, 49, 9, 5.5],
      ],
    },
    cherry: {
      width: 2720,
      height: 1708,
      marks: [[t('Add Provider'), 34, 54, 32, 6]],
    },
    'cherry-model': {
      width: 2720,
      height: 1708,
      marks: [
        [key, 30.5, 43.5, 39, 5],
        ['OpenAI', 30.5, 57, 39, 8, 'chat'],
        ['Anthropic', 30.5, 70, 39, 8, 'messages'],
        [t('Add'), 65.5, 88, 4, 4],
      ],
    },
    cline: {
      width: 2400,
      height: 1600,
      marks: [
        [key, 5, 52, 23, 10],
        [t('Continue'), 5.5, 81.5, 22, 4.7],
      ],
    },
    'cline-provider': {
      width: 2400,
      height: 1600,
      marks: [
        [t('OpenAI Compatible'), 6.5, 25, 19, 4],
        [base, 6.5, 40, 19, 4.5, 'url'],
        [key, 6.5, 48, 19, 4],
        [model, 6.5, 62, 19, 4],
      ],
    },
    'cline-effort': {
      width: 1898,
      height: 428,
      marks: [[effort, 14, 77, 18, 15]],
    },
    copilot: {
      width: 2400,
      height: 1600,
      marks: [
        [t('Add model'), 68.5, 17.5, 8, 5],
        [t('Custom Endpoint'), 69, 51.5, 26, 4.5],
      ],
    },
    'copilot-cli': {
      width: 2000,
      height: 1302,
      marks: [
        [t('Provider ID'), 10, 42, 87, 6],
        [name, 14, 59, 39, 6],
        ['Chat Completions', 10, 85, 87, 6],
      ],
    },
    'copilot-effort': {
      width: 1898,
      height: 632,
      marks: [[effort, 27, 19, 15, 12]],
    },
    'copilot-json': {
      width: 1570,
      height: 1448,
      marks: [
        [t('Endpoint'), 26.7, 34, 72, 3.6, 'json'],
        [effort, 18, 59, 60, 21],
      ],
    },
    'dsh-desktop': {
      width: 1200,
      height: 1400,
      marks: [[t('Set up later'), 29, 82, 42, 7]],
    },
    harness: {
      width: 800,
      height: 724,
      marks: [
        [t('Models'), 1.5, 15, 21, 6],
        [t('Add Provider'), 26, 53, 71, 7],
      ],
    },
    'harness-provider': {
      width: 800,
      height: 724,
      marks: [
        [t('Custom model API'), 46, 11, 18, 6],
        [t('Provider ID'), 28, 27, 67, 6],
        [name, 28, 41, 67, 6],
        [base, 28, 51, 67, 5.5, 'url'],
      ],
    },
    'dsh-desktop-model': {
      width: 2560,
      height: 1640,
      marks: [
        ['Chat Completions', 37.5, 66.5, 20, 5],
        [base, 58.3, 66.5, 20.5, 5, 'url'],
        [key, 37.5, 75, 41, 5],
        [t('Create Provider'), 68.5, 82.5, 10.5, 5],
      ],
    },
    'dsh-form': {
      width: 2000,
      height: 1302,
      marks: [
        ['Chat Completions', 10, 21, 87, 6],
        [key, 10, 34, 87, 6],
        [base, 10, 47, 87, 5.5, 'url'],
        [t('Models'), 74.5, 84, 22.5, 6],
      ],
    },
    'dsh-effort': {
      width: 992,
      height: 528,
      marks: [
        [effort, 83, 26, 7.5, 9],
        ['high', 11, 42, 73, 11],
        [t('Save'), 82, 80, 9, 13],
      ],
    },
    'dsh-yaml': {
      width: 1570,
      height: 1040,
      marks: [
        [base, 30, 32.5, 68, 5, 'quoted'],
        ['reasoningEfforts', 23, 57, 34, 10],
        ['reasoningEffort', 13, 86, 34, 6],
      ],
    },
  } satisfies Record<string, Screenshot>
}

export type ScreenshotId = keyof ReturnType<typeof getScreenshots>
