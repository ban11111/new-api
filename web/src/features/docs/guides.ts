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
  Antigravity,
  CherryStudio,
  Claude,
  ClaudeCode,
  Cline,
  Codex,
  GeminiCLI,
  GithubCopilot,
} from '@lobehub/icons'
import type { TFunction } from 'i18next'
import { Braces, FileQuestion, Globe, KeyRound } from 'lucide-react'
import type { ComponentType } from 'react'

import ccSwitchIcon from '@/assets/brand-icons/cc-switch.png'
import harnessIcon from '@/assets/brand-icons/deepseek-harness.svg'
import workBuddyIcon from '@/assets/brand-icons/workbuddy.svg'
import { appDownloads, mobileIcons } from '@/features/keys/lib/mobile-import'
import { buildCopilotModelEntry, copilotProtocols } from '@/lib/copilot-config'

import { getIntegrations } from './integrations'
import type { ScreenshotId } from './screenshot-marks'

export type GuideConfig = {
  title: string
  code: string
  migration?: { defaults: string; provider: string }
}

export type GuideCommands = {
  keyEnv: string
  base?: string
  launch: string
}

type Instructions = {
  steps: (
    | string
    | {
        text: string
        example?: GuideConfig & { instructions?: string[] }
        keyLink?: boolean
        image?: ScreenshotId
        imageDescription?: string
        commands?: GuideCommands
        alternative?: string
        config?: GuideConfig
      }
  )[]
  note?: string
  fullEndpoint?: boolean
  endpoint?: string
  config?: GuideConfig
}

export type Guide = Instructions & {
  id: string
  title: string
  icon: ComponentType<{ className?: string }> | string
  url?: string
  install?: string
  download?: string
  related?: string
  integration?: boolean
  singleTask?: boolean
  tips?: { title: string; text: string; detail: string; image?: ScreenshotId }[]
  diagnosis?: string
  effort?: {
    text: string
    image?: ScreenshotId
    imageDescription?: string
    config?: GuideConfig
    example?: {
      shared?: boolean
      description: string
      config?: GuideConfig
      fields?: [string, string][]
      commands?: GuideCommands
    }
    setup?: {
      manual: string
      ccSwitch: string
      levels: string
    }
  }
  ccSwitch?: Instructions
}

export type CodexKeyStorage = 'keychain' | 'env' | 'file'

export const codexModels = ['gpt-6.3-astra', 'gpt-6.2-sol', 'gpt-6.2-astra']

export function getGuides(
  t: TFunction,
  root: string,
  openAI: string,
  site: string,
  codex: { model: string; storage: CodexKeyStorage }
): { label: string; items: Guide[] }[] {
  const model = t(
    'Paste your API key and add an exact model ID from the list available to this key.'
  )
  const harnessLaunch = t(
    'Web · Instead of installing the desktop app, use Node.js 24.9+ and run npx @deepseek-ai/dsh web. Choose Configure later.'
  )
  const fetchModels = t(
    'Click Fetch available models and select a DeepSeek model allowed by your key. If the list is empty, add the exact ID manually, for example deepseek-flash.'
  )
  const workCheck = t(
    'For Chat Completions, leave OpenAI Responses API off. Enable tools, images or thinking only if your model supports them. Test the connection before saving.'
  )
  const importKey = t(
    'Choose CC Switch next to your key and enter a provider name.'
  )
  const confirmImport = t(
    'Click Open CC Switch and verify the address. Turn off immediate switching to keep your current provider. Then confirm the import.'
  )
  const workBuddyModel = t(
    'Save, reopen WorkBuddy and select the model under Custom models in the chat picker.'
  )
  const harnessModel = t(
    'Select OpenAI Chat Completions, paste the base URL ending in /v1 and enter your API key. Leave the official DeepSeek key field empty.'
  )
  const customProvider = (app: string) =>
    t('In CC Switch, select {{app}} → Add provider → Custom configuration.', {
      app,
    })
  const desktopLaunch: Instructions['steps'][number] = {
    image: 'dsh-desktop',
    alternative: harnessLaunch,
    text: t(
      'Desktop · Install DeepSeek Harness. Choose Add API Key → Set up later. Skip this step if you already see the main window.'
    ),
  }
  const harnessCard: Instructions['steps'] = [
    customProvider('DeepSeek Harness'),
    { image: 'dsh-form', text: harnessModel },
    fetchModels,
  ]
  const initHeadless = t(
    'Use Node.js 24.9+ and run dsh headless --help in an empty folder to initialize the headless profile.'
  )
  const runHeadless = t(
    'Run dsh headless "Reply OK" in that folder. The command prints the answer and exits.'
  )
  const headlessDefault = `- id: agent-default-model
  config:
    provider: xingzhi
    model: MODEL_ID`
  const agyBase = root.replace(/\/v1beta$/, '')
  const agyConfig = {
    title: 'config.json',
    code: JSON.stringify(
      {
        gateway: {
          enabled: true,
          url: agyBase,
          apiKey: 'API_KEY',
          wireProtocol: 'genai',
        },
        models: {
          defaultModelId: 'gemini-3.8-flash',
          list: [
            { modelId: 'gemini-3.8-flash' },
            { modelId: 'gemini-3.8-flash-low' },
            { modelId: 'gemini-3.8-flash-high' },
          ],
        },
      },
      null,
      2
    ),
  }
  const copilotConfig = (effort = false) => ({
    title: 'providers.json',
    code: JSON.stringify(
      {
        providers: [
          {
            name: 'xingzhi',
            type: 'openai',
            baseUrl: openAI,
            apiKey: 'API_KEY',
          },
        ],
        models: [
          {
            id: 'MODEL_ID',
            provider: 'xingzhi',
            ...(effort && {
              capabilities: {
                supports: { reasoning_effort: ['low', 'medium', 'high'] },
              },
            }),
          },
        ],
      },
      null,
      2
    ),
  })
  const headlessConfig = (effort = false) => ({
    title: 'cordis.patch.yml',
    code: `- id: llm-pi-ai
  config:
    providers:
      xingzhi:
        apiKeyEnv: XINGZHI_API_KEY
        api: openai-completions
        baseURL: ${JSON.stringify(openAI)}
        models:
          - id: MODEL_ID${
            effort
              ? `
            compat:
              thinkingFormat: deepseek
            reasoningEfforts:
              high: high`
              : ''
          }
${headlessDefault}${effort ? '\n    reasoningEffort: high' : ''}`,
  })

  const formExample = (
    provider: string,
    url: string,
    extra: [string, string][] = []
  ) => ({
    description: t(
      'Use your own API key and replace MODEL_ID with a model that supports high.'
    ),
    fields: [
      [t('Provider'), provider],
      [t('Base URL'), url],
      [t('API Key'), 'API_KEY'],
      [t('Model'), 'MODEL_ID'],
      ...extra,
      [t('Reasoning Effort'), 'high'],
    ] satisfies [string, string][],
  })
  const claudeCommands = {
    keyEnv: 'ANTHROPIC_AUTH_TOKEN',
    launch: 'claude --model MODEL_ID',
    base: 'ANTHROPIC_BASE_URL',
  }
  const agyCommands = {
    keyEnv: 'GEMINI_API_KEY',
    base: 'GOOGLE_GEMINI_BASE_URL',
    launch: 'agy --model MODEL_ID',
  }
  const agyHigh = `${agyCommands.launch} --effort high`
  const claudeHigh = `${claudeCommands.launch} --effort high`
  const agyCLISettings = {
    title: 'settings.json',
    code: '{ "modelProvider": "gemini" }',
  }
  const agySettings: Instructions['steps'][number] = {
    image: 'antigravity',
    text: t(
      'Leave the Google AI Studio field in Settings → Models empty. Use a gateway for a custom URL.'
    ),
  }
  const agyEffort = t(
    'Save and restart Antigravity. In a local chat, click the model below the prompt. Highlight Gemini 3.8 Flash and press → to open Thinking effort. Choose Low, Medium or High for the next message in the same chat.'
  )
  const agyCard: Instructions['steps'] = [
    customProvider('Antigravity'),
    {
      image: 'antigravity-model',
      text: t(
        'Choose Gemini native (genai). Enter the root URL without /v1beta, your key and a generateContent model ID. Save and switch.'
      ),
    },
    t(
      'CC Switch writes the gateway to ~/.gemini/config/config.json. Restart Antigravity and open a new terminal for agy. This affects both clients.'
    ),
  ]
  const keychain = codex.storage === 'keychain'
  const codexScreenshots: Record<CodexKeyStorage, ScreenshotId | undefined> = {
    keychain: undefined,
    file: 'codex-file',
    env: 'codex-toml',
  }
  const codexAuth = {
    keychain: `
[model_providers.gateway.auth]
command = "/usr/bin/security"
args = ["find-generic-password", "-s", "Starlace AI", "-a", "codex", "-w"]
timeout_ms = 30000
refresh_interval_ms = 0`,
    env: 'env_key = "XINGZHI_API_KEY"',
    file: 'experimental_bearer_token = "API_KEY"',
  }
  const codexConfig = (effort = ''): GuideConfig => {
    const defaults = `model = ${JSON.stringify(codex.model)}
model_provider = "gateway"${effort}`
    const provider = `[model_providers.gateway]
name = ${JSON.stringify(site)}
base_url = ${JSON.stringify(openAI)}
wire_api = "responses"
${codexAuth[codex.storage]}`
    return {
      title: 'config.toml',
      code: `${defaults}\n\n${provider}`,
      migration: { defaults, provider },
    }
  }
  const codexKeyHelp = {
    keychain: t('Keychain supplies the key. Never paste it into config.toml.'),
    env: t(
      'Keep env_key. Remove experimental_bearer_token and any [model_providers.gateway.auth] section.'
    ),
    file: t(
      'Replace API_KEY locally, keeping the quotes. Remove env_key and any [model_providers.gateway.auth] section.'
    ),
  }[codex.storage]
  const saveInKeychain = {
    text: t('Run the Terminal command'),
    image: 'codex-terminal' as const,
    example: {
      title: 'macOS · Terminal',
      instructions: [
        t(
          'Press ⌘ Space and open Terminal. Copy and run this command first. Wait for “password data for new item” before copying your API key in step 2.'
        ),
        t(
          'At the password prompt, copy your API key, paste it in Terminal and press Return. Input is hidden. Repeat if asked.'
        ),
        t(
          'To change the key, repeat steps 1 and 2, then fully quit and restart Codex. To remove it, delete the Starlace AI entry for codex in Keychain Access.'
        ),
        t(
          'Only use this on a trusted Mac. Programs running as you may access the key through the security tool.'
        ),
      ],
      code: "/usr/bin/security add-generic-password -U -s 'Starlace AI' -a codex -w",
    },
  }
  const highEffort = 'model_reasoning_effort = "high"'
  const codexEffort = {
    config: { title: 'config.toml', code: highEffort },
    setup: {
      manual: t(
        'Set this line at the top of ~/.codex/config.toml. If it already exists, update it. Save and restart Codex.'
      ),
      ccSwitch: t(
        'In CC Switch, edit your Codex provider. Add or update this line at the top of config.toml, save and restart Codex.'
      ),
      levels: t(
        'Try low for speed, medium for everyday tasks or high for complex work. Some models also offer xhigh.'
      ),
    },
    example: {
      description: codexKeyHelp,
      config: codexConfig(`\n${highEffort}`),
    },
  }
  const mergeCodex = {
    text: t(
      'Open ~/.codex/config.toml ({{windows}} on Windows). Create it if needed. Put model and model_provider before all sections. {{keyHelp}}',
      { windows: '%USERPROFILE%\\.codex\\config.toml', keyHelp: codexKeyHelp }
    ),
    config: codexConfig(),
  }
  const keychainSetup = [
    saveInKeychain,
    {
      text: t('At the prompt, open API Keys and copy your key'),
      keyLink: true,
    },
    {
      image: 'codex-keychain' as const,
      text: `${t('Edit')} · config.toml`,
      example: {
        ...mergeCodex.config,
        instructions: [
          t(
            'Open ~/.codex/config.toml or create it if missing. Keep your key in Keychain only.'
          ),
        ],
      },
    },
  ]
  const launchStep = (commands: GuideCommands) => ({
    text: t(
      'Run the command for your system to set {{key}} and launch the tool for this session.',
      { key: commands.keyEnv }
    ),
    commands,
  })
  const cliLaunch =
    codex.storage === 'file'
      ? t('Save config.toml and run codex in a new terminal.')
      : launchStep({
          keyEnv: 'XINGZHI_API_KEY',
          launch: `codex -m ${codex.model}`,
        })

  const claudePicker: Instructions['steps'][number] = {
    image: 'claude-app',
    text: t(
      'Restart Claude Desktop. Open the model menu next to the prompt and check the available models. The screenshot shows the menu location only.'
    ),
  }

  return [
    {
      label: t('Setup guide'),
      items: [
        {
          id: 'cc-switch',
          diagnosis: t(
            'Check GET /v1/models first. If the model is absent, check the key group and model restrictions. If it is listed, send a request with the matching protocol and check Usage Logs.'
          ),
          title: t('Quick start'),
          icon: ccSwitchIcon,
          steps: [
            t(
              'In {{site}}, create an API key for your model group. Copy the key and a model ID available to it.',
              { site }
            ),
            t(
              'Choose your tool in the guide menu. Follow Manual setup to enter the address, key and model directly in the client.'
            ),
          ],
          ccSwitch: {
            steps: [],
          },
        },
        {
          id: 'keys',
          title: t('Keys and models'),
          icon: KeyRound,
          steps: [
            t(
              'Open Models & pricing. Find a model and check its protocol and available lines. Copy the exact model ID.'
            ),
            {
              image: 'create-key',
              text: t(
                'In API Keys, click Create API Key and enter a name. Keep GPT or choose the groups you need. Multi-select requires access to automatic routing.'
              ),
            },
            t(
              'Set expiry and limits, then choose Create API Key and copy the key.'
            ),
            t(
              'Run GET /v1/models with that key. Find the ID in data, then test it with the matching protocol.'
            ),
          ],
        },
        { id: 'addresses', title: t('API Addresses'), icon: Globe, steps: [] },
        { id: 'api', title: t('Test a model'), icon: Braces, steps: [] },
      ],
    },
    {
      label: t('Mobile apps'),
      items: [
        {
          id: 'kelivo',
          title: 'Kelivo · iOS / Android',
          icon: mobileIcons.kelivo,
          download: appDownloads.kelivo,
          steps: [
            t(
              'Install Kelivo and tap Use AI on your phone. Choose an existing key or create one.'
            ),
            t(
              'On your phone, tap Import to Kelivo and copy the configuration. On a computer, select Show Kelivo QR code.'
            ),
            {
              image: 'kelivo-import',
              text: t(
                'In Kelivo, open Settings → Providers and tap the cloud icon. Paste or scan to import. Keep the key private and clear the clipboard.'
              ),
              imageDescription: t(
                'In the Kelivo sidebar, tap the gear → Providers → cloud with a down arrow. Paste the configuration and tap Import, or tap the camera to scan. Clear the clipboard if you copied the key.'
              ),
            },
            {
              image: 'kelivo-models',
              text: t(
                'Open the provider → Models → Fetch (bottom right). Tap a model to add it.'
              ),
              imageDescription: t(
                'Open the imported provider. Tap Models → Fetch at the bottom right. Search by name or API ID and tap a model to add it. A check mark means it is already added.'
              ),
            },
            {
              image: 'kelivo-test',
              text: t(
                'In Configuration, scroll to Connection Test. Select a model and tap Test. Charges may apply.'
              ),
              imageDescription: t(
                'Switch to Configuration and scroll to Connection Test. Choose a Test Model, then tap Test and check the result. This sends a small request that may incur a charge.'
              ),
            },
            {
              image: 'kelivo-chat',
              text: t(
                'In chat, tap the model icon at the bottom left. Filter by Tools for a model that supports tool calls.'
              ),
              imageDescription: t(
                'In a new chat, tap the leftmost icon in the message box to choose a model. For search or local tools, use the Tools filter to find a compatible model.'
              ),
            },
          ],
          tips: [
            {
              image: 'kelivo-search',
              title: t('Setting up Web Search'),
              text: t(
                'Tap the search icon beside the model icon in the message box. Turn on Web Search and select Bing (Local). A check mark shows the selected service.'
              ),
              detail: t(
                'Your phone sends queries to Bing. No search key is needed. Model usage is still billed.'
              ),
            },
            {
              image: 'kelivo-tools',
              title: t('Using local tools in chat'),
              text: t(
                'Tap the toolbox in the message box and expand Local Tools. Use the switches to enable just what you need, such as Calculator, Time, Weather or Calendar.'
              ),
              detail: t(
                'To check local weather, enable Current Location and Weather, then ask “Will it rain here today?” Allow location access only if you want to share it.'
              ),
            },
          ],
          diagnosis: t(
            'No models? Check that the provider is enabled or tap + on the Models tab to add an allowed model ID. If the test fails, check the key, model access and OpenAI base URL ending in /v1.'
          ),
        },
        {
          id: 'chatbox',
          title: 'Chatbox · iOS / Android',
          icon: mobileIcons.chatbox,
          download: appDownloads.chatbox,
          steps: [
            {
              image: 'chatbox-key',
              text: t(
                'Install and open Chatbox. On that phone, tap Use AI on your phone. Choose an existing key or create one for your groups.'
              ),
            },
            {
              image: 'chatbox-import',
              text: t('Tap Import to Chatbox and allow it to open.'),
            },
            {
              image: 'chatbox-save',
              text: t('Check the models and tap Save. Keep your key private.'),
            },
            {
              image: 'chatbox-model',
              text: t(
                'New chat → Select Model → {{site}}. Pick a model and send a message.',
                { site }
              ),
            },
          ],
          tips: [
            {
              title: t('Using Work Mode'),
              text: t(
                'Start a new chat and select a model that supports tools. Before sending anything, tap the robot by the input box and choose Work Mode. Keep Chatbox in the foreground. To switch modes, start another chat.'
              ),
              detail: t(
                'Still grayed out in a new chat? Reimport your key, save and select the updated model, or try another model.'
              ),
            },
            {
              title: t('Setting up Web Search'),
              text: t(
                'Tap the robot by the input box and turn on Web Search. Open Web Search Settings, choose a provider such as Bing Search if available, and follow its setup instructions. If you still see a setup warning, the switch alone is not enough.'
              ),
              detail: t(
                'Your model key does not set up search. Try asking for the latest local weather with a source link, then check the date on the page.'
              ),
            },
          ],
          diagnosis: `${t('Still seeing the old model? Tap its name below the chat box and select a model under {{site}}.', { site })} ${t(
            'If nothing happens, open Chatbox on your computer, wait for the main window, then try again.'
          )} ${t(
            'If the app does not open, use your system browser or copy the configuration. In Chatbox, open Settings → Model Provider → Add → Import from clipboard. Clear the clipboard afterwards.'
          )}`,
        },
        {
          id: 'rikkahub',
          title: 'RikkaHub · Android',
          icon: mobileIcons.rikkahub,
          download: appDownloads.rikkahub,
          steps: [
            t(
              'Install RikkaHub on Android. Tap Use AI on your phone above and sign in.'
            ),
            t(
              'Choose an existing key or create one with GPT and any other groups you need. Tap Show QR code. Keep it private.'
            ),
            t(
              'In RikkaHub, open Settings → Providers → Import. Scan the code or select a screenshot from your gallery, then delete the screenshot.'
            ),
            t(
              'If only some models were preloaded, open the provider → Models → package icon. Clear search and tap Select all. Check for an existing provider before scanning again.'
            ),
            t(
              'Start a new chat and choose a model under {{site}}. Send a short message to check the connection.',
              { site }
            ),
          ],
          diagnosis: t(
            'For manual setup, choose OpenAI, enter the API address ending in /v1 and paste your key. If the code was shared, disable the key immediately.'
          ),
        },
      ],
    },
    {
      label: t('Desktop apps'),
      items: [
        {
          id: 'deepseek',
          effort: {
            text: t(
              'Open Settings → Models → Edit → Custom settings → Model options. Enable Reasoning levels, set both the level and API value to high, then save. Select high in the chat model menu.'
            ),
            image: 'dsh-effort',
            example: formExample('OpenAI Chat Completions', openAI, [
              [t('Provider ID'), 'xingzhi'],
            ]),
          },
          title: 'DeepSeek Harness',
          related: 'deepseek-cli',
          icon: harnessIcon,
          url: 'https://deepseek-harness.github.io/deepseek-harness/guide/providers',
          download: 'https://www.deepseek.com/harness',
          diagnosis: t(
            'Desktop and Web have separate profiles. With manual setup, add the provider in each client you use. CC Switch updates both.'
          ),
          endpoint: openAI,
          ccSwitch: {
            endpoint: openAI,
            steps: [
              desktopLaunch,
              ...harnessCard,
              t(
                'Save the provider. Restart the desktop app or refresh the Web UI.'
              ),
              t(
                'Open a workspace in DeepSeek Harness and select the saved model in a new session.'
              ),
            ],
          },
          steps: [
            desktopLaunch,
            {
              image: 'harness',
              text: t(
                'In the account menu, open Settings → Models. Below the official card, click Add model provider.'
              ),
            },
            {
              image: 'harness-provider',
              text: t(
                'Choose Custom model API. Enter a permanent lowercase Provider ID such as xingzhi, then set a display name.'
              ),
            },
            { image: 'dsh-desktop-model', text: harnessModel },
            fetchModels,
            t(
              'Save the provider, open a workspace and select your model in a new session.'
            ),
          ],
        },
        {
          id: 'codex-app',
          effort: {
            ...codexEffort,
            image: codexScreenshots[codex.storage],
            imageDescription: '~/.codex/config.toml',
            text: t(
              'In a local chat, click the model below the prompt and choose an effort level. If you see the Power slider, open Advanced.'
            ),
          },
          title: `Codex · ${t('Desktop app')}`,
          related: 'codex',
          download: 'https://chatgpt.com/codex/download',
          icon: Codex.Color,
          url: 'https://developers.openai.com/codex/config-advanced/',
          endpoint: openAI,
          ccSwitch: {
            endpoint: openAI,
            steps: [
              importKey,
              t(
                'Codex can connect directly with Responses. For Chat Completions only, edit the provider, select Chat Completions and start routing.'
              ),
              confirmImport,
              {
                text: t(
                  'Check the Codex provider in CC Switch. The desktop app and CLI share ~/.codex/config.toml. Switching affects both.'
                ),
                image: 'codex-switch',
              },
              t(
                'Fully quit and reopen the app. Start a local chat and check the model picker next to the prompt.'
              ),
            ],
          },
          steps: [
            ...(keychain ? keychainSetup : [mergeCodex]),
            ...(codex.storage === 'env'
              ? [
                  t(
                    'Search Start for “Edit environment variables for your account”. Under User variables, click New or edit the existing XINGZHI_API_KEY entry.'
                  ),
                  t(
                    'Set the name to XINGZHI_API_KEY and paste the full API key as the value. Click OK in each window, then reopen the app from Start.'
                  ),
                ]
              : [
                  t(
                    'Save, quit Codex completely and reopen it. Check the model in a new chat.'
                  ),
                ]),
          ],
        },
        {
          id: 'claude-desktop',
          effort: {
            text: t(
              'Open the model menu next to Send. Choose Effort → High if the model offers it.'
            ),
            example: formExample('LLM gateway · Claude Messages', root),
          },
          title: 'Claude Desktop',
          related: 'claude-code',
          icon: Claude.Color,
          url: 'https://github.com/farion1231/cc-switch/blob/main/docs/user-manual/en/2-providers/2.6-claude-desktop.md',
          download: 'https://claude.com/download',
          endpoint: root,
          ccSwitch: {
            endpoint: root,
            steps: [
              importKey,
              t(
                'Choose Claude Desktop. The primary model may appear as Multimodal in CC Switch. Haiku, Sonnet and Opus can all use the same model.'
              ),
              confirmImport,
              {
                image: 'claude-routing',
                text: t(
                  'For non-Claude models like GPT, open Claude Desktop → Routing → Start routing. Choose the imported provider, confirm and keep CC Switch running.'
                ),
              },
              claudePicker,
            ],
          },
          steps: [
            t(
              'In Help → Troubleshooting, enable Developer Mode. Open Developer → Configure Third-Party Inference. If your organization manages this setting, contact your administrator.'
            ),
            t(
              'Choose an LLM gateway. Enter the root URL and API key, select a Claude Messages model and apply changes.'
            ),
            claudePicker,
          ],
        },
        {
          id: 'antigravity',
          effort: {
            text: t(
              'Set gemini-3.8-flash as the default and add gemini-3.8-flash-low and gemini-3.8-flash-high. Restart Antigravity. In the chat model menu, highlight Gemini 3.8 Flash, press → and choose High.'
            ),
            image: 'agy-effort',
            example: {
              description: t(
                'Merge gateway and models into the file. Use the HTTPS base URL above without /v1 or /v1beta. Replace API_KEY locally. Only you should have access to the plaintext key.'
              ),
              config: agyConfig,
            },
          },
          title: 'Antigravity',
          related: 'antigravity-cli',
          icon: Antigravity.Color,
          download: 'https://antigravity.google/download/',
          url: 'https://antigravity.google/docs/models/?app=antigravity',
          endpoint: agyBase,
          ccSwitch: {
            endpoint: agyBase,
            steps: [
              t(
                'In CC Switch, open Antigravity → Direct → Add provider → Custom configuration. Match the protocol to the service, not the model name. Use routing if marked Required.'
              ),
              {
                image: 'antigravity-model',
                text: t(
                  'Name the provider. Enter your API key and the base URL above without /v1 or /v1beta. Choose Gemini native (genai).'
                ),
              },
              {
                image: 'cc-flash',
                text: t(
                  'Under Model ID, click Add manually for each missing row. Set gemini-3.8-flash as the default, then add gemini-3.8-flash-low and gemini-3.8-flash-high. Your key only needs the base model.'
                ),
              },
              t(
                'Click Add or Save, then Switch if needed. Check that the provider is in use. CC Switch writes the shared desktop and agy configuration automatically.'
              ),
              { image: 'cc-menu', text: agyEffort },
            ],
          },
          steps: [
            agySettings,
            {
              image: 'agy-config',
              text: t(
                'Quit Antigravity. Back up ~/.gemini/config/config.json (Windows {{windows}}). Create the folders and file if missing.',
                { windows: '%USERPROFILE%\\.gemini\\config\\config.json' }
              ),
              config: agyConfig,
            },
            t(
              'Merge gateway and models into the file. Use the HTTPS base URL above without /v1 or /v1beta. Replace API_KEY locally. Only you should have access to the plaintext key.'
            ),
            t(
              'Only Medium? Keep gemini-3.8-flash as defaultModelId and all three entries in models.list. The -low and -high entries unlock the menu. Your key only needs access to gemini-3.8-flash.'
            ),
            {
              image: 'agy-effort',
              text: agyEffort,
              alternative: t(
                'For other models, start with the exact model ID in defaultModelId and a single matching entry in models.list. Available levels vary by model.'
              ),
            },
          ],
          diagnosis: t(
            'Only a title or a model error? Check that your model supports streamGenerateContent. The desktop app and agy share this file. CC Switch can overwrite it. Restore your backup to revert.'
          ),
        },
        {
          id: 'workbuddy',
          effort: {
            text: t(
              'Open the chat model menu and choose Thinking effort → High. If you see only a thinking switch, this model has no level selector.'
            ),
            example: formExample('Custom · Chat Completions', openAI, [
              ['Custom protocol', t('Disabled')],
              ['OpenAI Responses API', t('Disabled')],
            ]),
          },
          diagnosis: t(
            'A grey model usually lacks a URL or key. For a 404, check that the final URL contains /chat/completions exactly once. Each model ID can appear on only one card.'
          ),
          title: 'WorkBuddy',
          download: 'https://www.workbuddy.cn/',
          icon: workBuddyIcon,
          url: 'https://www.codebuddy.cn/docs/workbuddy/From-Beginner-to-Expert-Guide/Function-Description/Model',
          ccSwitch: {
            fullEndpoint: true,
            endpoint: `${openAI}/chat/completions`,
            steps: [
              {
                image: 'work-preset',
                text: customProvider('WorkBuddy'),
              },
              t(
                'Use a unique provider ID such as xingzhi and a display name. Enter your key in API Key.'
              ),
              {
                image: 'work-form',
                text: t(
                  'Enter the full request URL above, including /chat/completions.'
                ),
              },
              model,
              workBuddyModel,
            ],
          },
          endpoint: openAI,
          steps: [
            t(
              'In WorkBuddy, open Settings → Models → Add model. Under Custom API, choose Custom.'
            ),
            {
              image: 'buddy',
              text: t(
                'Keep Custom protocol off and paste the base URL above. WorkBuddy adds /chat/completions automatically.'
              ),
            },
            model,
            workCheck,
            workBuddyModel,
          ],
        },
        {
          id: 'cherry-studio',
          effort: {
            text: t(
              'Open Settings → Model services → Edit model. Set Default reasoning effort to High and save. The available controls depend on the model.'
            ),
            example: formExample('OpenAI', root, [[t('Name'), site]]),
          },
          diagnosis: t(
            'If only one protocol fails, check its separate address for an old override. Remove any extra /v1 or /v1beta, then test that model again.'
          ),
          title: 'Cherry Studio',
          icon: CherryStudio.Color,
          endpoint: root,
          url: 'https://docs.cherry-ai.com/',
          steps: [
            {
              image: 'cherry',
              text: t(
                'At first launch, choose Set up another provider. If you are already in the app, open Settings.'
              ),
            },
            {
              image: 'cherry-model',
              text: t(
                'Under Model services, click Add provider. Name it {{site}} and enter your API key. Paste the root address into OpenAI or Anthropic without /v1. Check the request path preview before adding it.',
                { site }
              ),
            },
            model,
            t(
              'Click Sync models or Add model manually. Select the matching protocol, then run Check with your model.'
            ),
            t('Enable the provider and choose the model in a new chat.'),
          ],
        },
      ],
    },
    {
      label: t('Editor extensions'),
      items: [
        {
          id: 'cline',
          effort: {
            text: t(
              'In Cline settings, choose OpenAI Compatible → Model options → Reasoning Effort → High. If Plan and Act use separate models, check both.'
            ),
            example: formExample('OpenAI Compatible', openAI),
          },
          diagnosis: t(
            'If chat works but tools fail, check tool support and the model selected for both Plan and Act. Try a read-only task in an empty folder first.'
          ),
          title: 'Cline · VS Code',
          related: 'cline-cli',
          icon: Cline,
          endpoint: openAI,
          url: 'https://docs.cline.bot/provider-config/openai-compatible',
          steps: [
            {
              image: 'cline',
              text: t(
                'In VS Code Extensions, install Cline. Open the Cline sidebar and choose Bring my own API key → Continue.'
              ),
            },
            {
              image: 'cline-provider',
              text: t(
                'Open Cline settings. Choose OpenAI Compatible as the API provider and paste the base URL above.'
              ),
            },
            model,
            t(
              'Save and start a task. For agent tasks, choose a model with tool calling support.'
            ),
          ],
        },
        {
          id: 'copilot',
          effort: {
            image: 'copilot-json',
            imageDescription: 'chatLanguageModels.json',
            text: t(
              'Add supportsReasoningEffort to the model in chatLanguageModels.json. Save, then open the chat model menu → Thinking Effort → High.'
            ),
            example: {
              description: t(
                'Keep the key reference created by VS Code. Replace MODEL_ID and adjust the levels, tool support and token limits to match your model.'
              ),
              config: {
                title: 'chatLanguageModels.json',
                code: JSON.stringify(
                  [
                    {
                      name: site,
                      vendor: 'customendpoint',
                      apiKey: '${input:myApiKey}',
                      models: [
                        {
                          ...buildCopilotModelEntry(
                            { model_name: 'MODEL_ID' },
                            copilotProtocols[0],
                            root,
                            { toolCalling: true }
                          ),
                          thinking: true,
                          supportsReasoningEffort: ['low', 'medium', 'high'],
                          reasoningEffortFormat: 'chat-completions',
                        },
                      ],
                    },
                  ],
                  null,
                  2
                ),
              },
            },
            config: {
              title: 'chatLanguageModels.json',
              code: '{ "supportsReasoningEffort": ["low", "medium", "high"] }',
            },
          },
          diagnosis: t(
            'If the model is missing in Agent mode, check toolCalling and the actual model capabilities. Store the key in the VS Code prompt, outside the models array.'
          ),
          title: 'Copilot · VS Code',
          related: 'copilot-cli',
          icon: GithubCopilot,
          url: 'https://code.visualstudio.com/docs/agent-customization/model-providers',
          steps: [
            {
              image: 'import-copilot',
              text: t(
                'Choose Setup details, then More clients and GitHub Copilot. Select models and copy the array.'
              ),
            },
            {
              image: 'copilot',
              text: t(
                'In VS Code, open Manage Language Models → Add Models → Custom Endpoint. Name the provider and enter your key when prompted.'
              ),
            },
            t(
              'In chatLanguageModels.json, replace the models array of your Custom Endpoint, including [ and ], with the copied array.'
            ),
            t('Save and select the model in Copilot Chat.'),
          ],
        },
      ],
    },
    {
      label: t('Command line'),
      items: [
        {
          id: 'deepseek-cli',
          effort: {
            image: 'dsh-yaml',
            imageDescription: '~/.dsh/profiles/headless/cordis.patch.yml',
            text: t(
              'In the headless cordis.patch.yml, add high to the model’s reasoningEfforts. Set reasoningEffort under agent-default-model → config, then run dsh headless again.'
            ),
            config: {
              title: 'agent-default-model → config',
              code: 'reasoningEffort: high',
            },
            example: {
              description: t(
                'Merge by id in ~/.dsh/profiles/headless/cordis.patch.yml. Use the same DeepSeek model for both MODEL_ID values. Keep apiKeyEnv unchanged and run the command under Manual setup.'
              ),
              config: headlessConfig(true),
            },
          },
          diagnosis: t(
            'Check the headless profile, not web or desktop. If DSH_HOME is set, use it instead of ~/.dsh.'
          ),
          title: 'DeepSeek Harness CLI',
          related: 'deepseek',
          icon: harnessIcon,
          install: 'npm install -g @deepseek-ai/dsh@latest',
          url: 'https://github.com/deepseek-ai/deepseek-harness/tree/master/apps/cli',
          endpoint: openAI,
          singleTask: true,
          ccSwitch: {
            endpoint: openAI,
            steps: [
              initHeadless,
              ...harnessCard,
              t(
                'Save the provider. CC Switch only updates existing headless profiles. In ~/.dsh/profiles/headless/cordis.patch.yml, match agent-default-model to the saved provider ID and model.'
              ),
              runHeadless,
            ],
            config: { title: 'agent-default-model', code: headlessDefault },
          },
          steps: [
            initHeadless,
            {
              text: t(
                'Open ~/.dsh/profiles/headless/cordis.patch.yml. Replace the initial [] or merge by id. Replace both MODEL_ID values with the same Chat Completions model.'
              ),
              config: headlessConfig(),
            },
            launchStep({
              keyEnv: 'XINGZHI_API_KEY',
              launch: 'dsh headless "Reply OK"',
            }),
            t(
              'The command runs one task in the current folder. Look for OK before the program exits.'
            ),
          ],
        },
        {
          id: 'codex',
          effort: {
            ...codexEffort,
            image: 'codex-effort',
            text: t(
              'Type /model, select your model and press Enter. Choose an effort level with ↑ or ↓ and follow the prompts to confirm.'
            ),
          },
          title: 'Codex CLI',
          related: 'codex-app',
          install: 'npm install -g @openai/codex@latest',
          diagnosis: t(
            'Start a new session. Check that model_provider matches the provider section and that your key allows the selected model.'
          ),
          icon: Codex.Color,
          url: 'https://developers.openai.com/codex/config-advanced/',
          ccSwitch: {
            steps: [
              importKey,
              t(
                'Codex can connect directly with Responses. For Chat Completions only, edit the provider, select Chat Completions and start routing.'
              ),
              confirmImport,
              t('Run codex, then /model to check the active model.'),
            ],
          },
          endpoint: openAI,
          steps: keychain
            ? [
                ...keychainSetup,
                t(
                  'Save the file, restart codex and run /model to verify the model.'
                ),
              ]
            : [
                mergeCodex,
                cliLaunch,
                t('Use /model to check the active model and reasoning effort.'),
              ],
        },
        {
          id: 'claude-code',
          effort: {
            text: t(
              'Type /effort, use ← or → to select High and press Enter. Press S to apply it only to this session.'
            ),
            image: 'claude-effort',
            config: {
              title: 'Claude Code',
              code: claudeHigh,
            },
            example: {
              description: t(
                'Replace MODEL_ID with a Messages model that supports high. Enter your key when prompted.'
              ),
              commands: {
                ...claudeCommands,
                launch: claudeHigh,
              },
            },
          },
          title: 'Claude Code CLI',
          related: 'claude-desktop',
          install: 'npm install -g @anthropic-ai/claude-code@latest',
          diagnosis: t(
            'Use /status to check the gateway. If a model alias fails, pass the full Messages model ID. Check for old ANTHROPIC_API_KEY or ANTHROPIC_AUTH_TOKEN settings.'
          ),
          icon: ClaudeCode.Color,
          url: 'https://code.claude.com/docs/en/llm-gateway',
          ccSwitch: {
            endpoint: root,
            steps: [
              customProvider('Claude Code'),
              t(
                'Enter the root URL, API key and a Messages model. Save and switch to this provider.'
              ),
              t(
                'Start a new terminal. Run claude, then /model to check the active model.'
              ),
            ],
          },
          endpoint: root,
          steps: [
            t(
              'Replace MODEL_ID in the command with a model that supports Messages.'
            ),
            launchStep(claudeCommands),
            t('Use /model to check the active model and reasoning effort.'),
          ],
        },
        {
          id: 'gemini-cli',
          effort: {
            text: t(
              'Merge the override into ~/.gemini/settings.json. Use the same MODEL_ID in the file and the command. Restart Gemini CLI and check the active model with /model.'
            ),
            image: 'gemini-model',
            config: { title: 'Gemini CLI', code: 'gemini -m MODEL_ID' },
            example: {
              shared: true,
              description: t(
                'Choose a Gemini model that supports thinkingLevel. Keep HIGH uppercase and preserve any other overrides.'
              ),
              config: {
                title: 'settings.json',
                code: `{
  "modelConfigs": {
    "customOverrides": [{
      "match": { "model": "MODEL_ID" },
      "modelConfig": {
        "generateContentConfig": {
          "thinkingConfig": { "thinkingLevel": "HIGH" }
        }
      }
    }]
  }
}`,
              },
            },
          },
          title: 'Gemini CLI',
          related: 'antigravity-cli',
          install: 'npm install -g @google/gemini-cli@latest',
          diagnosis: t(
            'If Gemini requests Google sign-in, open /auth and select Gemini API Key. A 404 often means /v1beta was added twice. Use the root address.'
          ),
          icon: GeminiCLI.Color,
          url: 'https://geminicli.com/docs/reference/configuration/',
          ccSwitch: {
            steps: [
              importKey,
              t('Select Gemini and a model that supports generateContent.'),
              confirmImport,
              t(
                'Restart Gemini CLI. Run /auth and choose Gemini API Key. Use /model to check the model.'
              ),
            ],
          },
          endpoint: root,
          steps: [
            t(
              'Replace MODEL_ID with a generateContent model. If prompted to sign in, open /auth and select Gemini API Key.'
            ),
            launchStep({
              keyEnv: 'GEMINI_API_KEY',
              launch: 'gemini -m MODEL_ID',
              base: 'GOOGLE_GEMINI_BASE_URL',
            }),
            t('Use /model to check the active model.'),
          ],
        },

        {
          id: 'antigravity-cli',
          effort: {
            text: t(
              'Run /effort to check the current level. Use /effort high to save High for future sessions on supported models.'
            ),
            image: 'agy-effort-cli',
            config: {
              title: 'Antigravity CLI',
              code: agyHigh,
            },
            example: {
              description: t(
                'In ~/.gemini/antigravity-cli/settings.json, set modelProvider to gemini. Keep other settings intact.'
              ),
              config: agyCLISettings,
              commands: {
                ...agyCommands,
                launch: agyHigh,
              },
            },
          },
          title: 'Antigravity CLI',
          related: 'antigravity',
          icon: Antigravity.Color,
          url: 'https://antigravity.google/docs/install/?tab=cli',
          endpoint: root,
          ccSwitch: {
            endpoint: root,
            steps: [
              t(
                'Install Antigravity CLI from the official guide and check agy --help.'
              ),
              ...agyCard,
              t(
                'Run agy models, then agy --model MODEL_ID with a listed model.'
              ),
            ],
          },
          steps: [
            t(
              'Install Antigravity CLI from the official guide and check agy --help.'
            ),
            {
              text: t(
                'In ~/.gemini/antigravity-cli/settings.json, set modelProvider to gemini. Keep other settings intact.'
              ),
              config: agyCLISettings,
            },
            t('Replace MODEL_ID with a generateContent model.'),
            launchStep(agyCommands),
          ],
        },
        {
          id: 'cline-cli',
          effort: {
            text: t(
              'Run cline auth and choose OpenAI Compatible. After setup, launch Cline with this command. Check for (high) next to the model name.'
            ),
            image: 'cline-effort',
            config: { title: 'Cline CLI', code: 'cline --thinking high' },
            example: formExample('OpenAI Compatible', openAI),
          },
          title: 'Cline CLI',
          related: 'cline',
          icon: Cline,
          endpoint: openAI,
          install: 'npm install -g cline@latest',
          url: 'https://github.com/cline/cline/blob/main/apps/cli/README.md',
          steps: [
            t(
              'Run cline auth. Choose your own API key and OpenAI Compatible. Paste the base URL ending in /v1.'
            ),
            model,
            t(
              'Run cline in an empty folder and check the active model before starting a task.'
            ),
          ],
        },
        {
          id: 'copilot-cli',
          effort: {
            text: t(
              'In ~/.copilot/providers.json, add the supported levels to your model. Run copilot --model xingzhi/MODEL_ID --effort=high or open /model and use ← or → to choose High.'
            ),
            image: 'copilot-effort',
            example: {
              description: t(
                'Merge the example into ~/.copilot/providers.json. Replace API_KEY and MODEL_ID locally. This file stores the key in plain text. Restrict access to your account.'
              ),
              config: copilotConfig(true),
            },
            config: {
              title: 'providers.json',
              code: '{ "capabilities": { "supports": { "reasoning_effort": ["low", "medium", "high"] } } }',
            },
          },
          title: 'GitHub Copilot CLI',
          related: 'copilot',
          icon: GithubCopilot,
          install: 'npm install -g @github/copilot@latest',
          url: 'https://docs.github.com/en/copilot/how-tos/copilot-cli/customize-copilot/add-llm-models',
          endpoint: openAI,
          ccSwitch: {
            endpoint: openAI,
            steps: [
              customProvider('Copilot CLI'),
              {
                image: 'copilot-cli',
                text: t(
                  'Set the provider ID to xingzhi. Choose OpenAI Chat Completions and enter the base URL ending in /v1.'
                ),
              },
              model,
              t(
                'Save the provider. Restart copilot and choose xingzhi/MODEL_ID with /model.'
              ),
            ],
          },
          steps: [
            t(
              'Merge the example into ~/.copilot/providers.json. Replace API_KEY and MODEL_ID locally. This file stores the key in plain text. Restrict access to your account.'
            ),
            t(
              'Save the provider. Restart copilot and choose xingzhi/MODEL_ID with /model.'
            ),
          ],
          config: copilotConfig(),
        },
      ],
    },
    {
      label: t('Integrations'),
      items: getIntegrations(t, openAI, site).map((item) => ({
        ...item,
        integration: true,
      })),
    },
    {
      label: t('Help'),
      items: [
        {
          id: 'troubleshooting',
          title: t('Troubleshooting'),
          icon: FileQuestion,
          steps: [
            t(
              '401 / 403 — Check the key, its expiry, allowed IPs and model permissions.'
            ),
            t(
              '404 — Check the protocol, model ID and URL. Remove duplicate /v1 or /chat/completions paths.'
            ),
            t(
              '429 — Reduce concurrency and wait before retrying. Check your group limits and remaining quota.'
            ),
            t(
              '5xx — Check the request ID in Usage Logs. Share the ID and time with support, never your key.'
            ),
          ],
          note: t(
            'Compare the model and group in Usage Logs with the rates in Models & pricing. A connectivity check alone does not confirm a model request.'
          ),
        },
      ],
    },
  ]
}
