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
import {
  ArrowLeftRight,
  Bot,
  Braces,
  Cherry,
  CodeXml,
  FileQuestion,
  Brackets,
  Laptop,
  Sparkles,
  Terminal,
  Waves,
  type LucideIcon,
} from 'lucide-react'

export type GuideConfig = { title: string; code: string }

type Instructions = {
  steps: (
    | string
    | {
        text: string
        image: string
        alternative?: string
        config?: GuideConfig
      }
  )[]
  note?: string
  endpoint?: string
  config?: GuideConfig
  commands?: { keyEnv: string; base?: string; launch: string }
}

export type Guide = Instructions & {
  id: string
  title: string
  icon: LucideIcon
  url?: string
  install?: string
  download?: string
  related?: string
  singleTask?: boolean
  diagnosis?: string
  ccSwitch?: Instructions
}

export function getGuides(
  t: TFunction,
  root: string,
  openAI: string,
  site: string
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
    'In API Keys, choose Import to CC Switch next to your key. Enter a provider name.'
  )
  const confirmImport = t(
    'Click Open CC Switch, check the address, confirm the import and switch to the new provider.'
  )
  const effort = t(
    'Select a supported reasoning effort such as low or high. Official GPT model names use the levels offered by Codex.'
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
  const desktopLaunch = {
    image: 'dsh-desktop',
    alternative: harnessLaunch,
    text: t(
      'Desktop · Install DeepSeek Harness. Choose Add API Key → Set up later. Skip this step if you already see the main window.'
    ),
  }
  const harnessCard = [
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
  const agySettings = {
    image: 'antigravity',
    text: t(
      'Leave the Google AI Studio field in Settings → Models empty. Use a gateway for a custom URL.'
    ),
  }
  const agyEffort = t(
    'Save and restart Antigravity. In a local chat, click the model below the prompt. Highlight Gemini 3.8 Flash and press → to open Thinking effort. Choose Low, Medium or High for the next message in the same chat.'
  )
  const agyCard = [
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
  const codexConfig = {
    title: 'config.toml',
    code: `model = "MODEL_ID"
model_provider = "gateway"

[model_providers.gateway]
name = ${JSON.stringify(site)}
base_url = ${JSON.stringify(openAI)}
env_key = "XINGZHI_API_KEY"
wire_api = "responses"`,
  }
  const mergeCodex = t(
    'Merge the example into ~/.codex/config.toml. Keep model and model_provider at the top, replace MODEL_ID with a Responses model and avoid duplicate keys.'
  )
  const claudePicker = {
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
          icon: ArrowLeftRight,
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
            steps: [
              t(
                'Install CC Switch and your client. In {{site}}, create an API key in a group that offers your model.',
                { site }
              ),
              {
                image: 'import-codex',
                text: t(
                  'Next to the key, choose Import to CC Switch. Select Codex, Claude or Gemini, name the provider and pick the primary model.'
                ),
              },
              t(
                'Click Open CC Switch and verify the address. Turn off immediate switching to keep your current provider. Then confirm the import.'
              ),
              t(
                'Select Direct, switch to the new provider and restart the client. Switch back to the previous provider to undo the change.'
              ),
            ],
            note: t(
              'Import stores the key on this computer. If the browser cannot open CC Switch, use Add provider → Custom configuration and follow the guide for your client.'
            ),
          },
        },
        { id: 'api', title: t('First API request'), icon: Braces, steps: [] },
      ],
    },
    {
      label: t('Clients & extensions'),
      items: [
        {
          id: 'deepseek',
          title: 'DeepSeek Harness',
          related: 'deepseek-cli',
          icon: Waves,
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
          title: `Codex · ${t('Desktop app')}`,
          related: 'codex',
          icon: Laptop,
          url: 'https://developers.openai.com/codex/config-advanced/',
          endpoint: openAI,
          ccSwitch: {
            endpoint: openAI,
            steps: [
              { text: importKey, image: 'import-codex' },
              t('Select Codex and a model that supports Responses.'),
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
              effort,
            ],
          },
          steps: [
            mergeCodex,
            t(
              'Make XINGZHI_API_KEY available to the desktop process. An app opened from the Dock may not see terminal variables.'
            ),
            t(
              'Fully quit and reopen the app. Start a local chat and check the model picker next to the prompt.'
            ),
            effort,
          ],
          config: codexConfig,
        },
        {
          id: 'claude-desktop',
          title: 'Claude Desktop',
          related: 'claude-code',
          icon: Bot,
          url: 'https://github.com/farion1231/cc-switch/blob/main/docs/user-manual/en/2-providers/2.6-claude-desktop.md',
          download: 'https://claude.ai/download',
          endpoint: root,
          ccSwitch: {
            endpoint: root,
            steps: [
              customProvider('Claude Desktop'),
              {
                image: 'claude-desktop',
                text: t(
                  'Enter the root URL and key. Use Direct for native Claude Messages models. For aliases, map the model to Sonnet, Opus or Haiku and keep CC Switch running.'
                ),
              },
              t('Save and switch to the provider.'),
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
          title: 'Antigravity',
          related: 'antigravity-cli',
          icon: Sparkles,
          download: 'https://antigravity.google/download/',
          url: 'https://antigravity.google/docs/models/?app=antigravity',
          endpoint: agyBase,
          ccSwitch: {
            endpoint: agyBase,
            steps: [
              t(
                'In CC Switch 4.0.54, open Antigravity → Direct. Edit your provider or choose Add provider → Custom configuration.'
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
              config: {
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
              },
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
                'Tested in Antigravity 2.40.0. For other models, start with the exact model ID in defaultModelId and a single matching entry in models.list. Available levels vary by model.'
              ),
            },
          ],
          diagnosis: t(
            'Only a title or a model error? Check that your model supports streamGenerateContent. In Antigravity 2.40.0, gemini-2.5-flash alone failed locally. The desktop app and agy share this file. CC Switch can overwrite it. Restore your backup to revert.'
          ),
        },
        {
          id: 'workbuddy',
          diagnosis: t(
            'A grey model usually lacks a URL or key. For a 404, check that the final URL contains /chat/completions exactly once. Each model ID can appear on only one card.'
          ),
          title: 'WorkBuddy',
          icon: Laptop,
          url: 'https://www.codebuddy.cn/docs/workbuddy/From-Beginner-to-Expert-Guide/Function-Description/Model',
          ccSwitch: {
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
          diagnosis: t(
            'If only one protocol fails, check its separate address for an old override. Remove any extra /v1 or /v1beta, then test that model again.'
          ),
          title: 'Cherry Studio',
          icon: Cherry,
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
        {
          id: 'cline',
          diagnosis: t(
            'If chat works but tools fail, check tool support and the model selected for both Plan and Act. Try a read-only task in an empty folder first.'
          ),
          title: 'Cline · VS Code',
          related: 'cline-cli',
          icon: CodeXml,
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
          diagnosis: t(
            'If the model is missing in Agent mode, check toolCalling and the actual model capabilities. Store the key in the VS Code prompt, outside the models array.'
          ),
          title: 'Copilot · VS Code',
          related: 'copilot-cli',
          icon: Brackets,
          url: 'https://code.visualstudio.com/docs/agent-customization/model-providers',
          steps: [
            {
              image: 'import-copilot',
              text: t(
                'In API Keys, choose Copy GitHub Copilot config next to your key. Select the models and copy the array.'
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
          title: 'DeepSeek Harness CLI',
          related: 'deepseek',
          icon: Terminal,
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
            t(
              'Open ~/.dsh/profiles/headless/cordis.patch.yml. Replace the initial [] or merge by id. Replace both MODEL_ID values with the same Chat Completions model.'
            ),
            t(
              'Use the Bash or PowerShell example to set XINGZHI_API_KEY for this session.'
            ),
            runHeadless,
          ],
          config: {
            title: 'cordis.patch.yml',
            code: `- id: llm-pi-ai
  config:
    providers:
      xingzhi:
        apiKeyEnv: XINGZHI_API_KEY
        api: openai-completions
        baseURL: ${JSON.stringify(openAI)}
        models:
          - id: MODEL_ID
${headlessDefault}`,
          },
          commands: {
            keyEnv: 'XINGZHI_API_KEY',
            launch: 'dsh headless "Reply OK"',
          },
          diagnosis: t(
            'Check the headless profile, not web or desktop. If DSH_HOME is set, use it instead of ~/.dsh.'
          ),
        },
        {
          id: 'codex',
          title: 'Codex CLI',
          related: 'codex-app',
          install: 'npm install -g @openai/codex@latest',
          diagnosis: t(
            'If Codex still uses the previous provider, start a new session. Check that model_provider matches the table name and that the terminal running Codex has XINGZHI_API_KEY.'
          ),
          icon: Terminal,
          url: 'https://developers.openai.com/codex/config-advanced/',
          ccSwitch: {
            steps: [
              { text: importKey, image: 'import-codex' },
              t('Select Codex and a model that supports Responses.'),
              confirmImport,
              t('Run codex, then /model to check the active model.'),
              effort,
            ],
            note: t(
              'To change the default, edit model_reasoning_effort in the provider’s config.toml in CC Switch. A model with only an on/off switch may ignore effort levels.'
            ),
          },
          endpoint: openAI,
          steps: [
            t(
              'Set the XINGZHI_API_KEY environment variable to your API key in the terminal where you run Codex.'
            ),
            mergeCodex,
            t(
              'Run codex in the same terminal and use /model to check the model and reasoning effort.'
            ),
            effort,
          ],
          commands: { keyEnv: 'XINGZHI_API_KEY', launch: 'codex' },
          config: codexConfig,
        },
        {
          id: 'claude-code',
          title: 'Claude Code CLI',
          related: 'claude-desktop',
          install: 'npm install -g @anthropic-ai/claude-code@latest',
          diagnosis: t(
            'Use /status to check the gateway. If a model alias fails, pass the full Messages model ID. Check for old ANTHROPIC_API_KEY or ANTHROPIC_AUTH_TOKEN settings.'
          ),
          icon: Bot,
          url: 'https://code.claude.com/docs/en/llm-gateway',
          ccSwitch: {
            steps: [
              { text: importKey, image: 'import-claude' },
              t(
                'Import as Claude. Choose a model that supports Messages. Map Haiku, Sonnet and Opus if your group uses different model IDs.'
              ),
              confirmImport,
              t(
                'Start a new terminal. Run claude, then /model to check the active model.'
              ),
            ],
          },
          commands: {
            keyEnv: 'ANTHROPIC_AUTH_TOKEN',
            launch: 'claude --model MODEL_ID',
            base: 'ANTHROPIC_BASE_URL',
          },
          endpoint: root,
          steps: [
            t(
              'For manual setup, set ANTHROPIC_BASE_URL to the root address above and ANTHROPIC_AUTH_TOKEN to your API key.'
            ),
            t(
              'In the same terminal, run claude --model MODEL_ID with a Messages model from your group. Use /model to verify it.'
            ),
          ],
        },
        {
          id: 'gemini-cli',
          title: 'Gemini CLI',
          related: 'antigravity-cli',
          install: 'npm install -g @google/gemini-cli@latest',
          diagnosis: t(
            'If Gemini requests Google sign-in, open /auth and select Gemini API Key. A 404 often means /v1beta was added twice. Use the root address.'
          ),
          icon: Sparkles,
          url: 'https://geminicli.com/docs/reference/configuration/',
          ccSwitch: {
            steps: [
              { text: importKey, image: 'import-gemini' },
              t('Select Gemini and a model that supports generateContent.'),
              confirmImport,
              t(
                'Restart Gemini CLI. Run /auth and choose Gemini API Key. Use /model to check the model.'
              ),
            ],
          },
          commands: {
            keyEnv: 'GEMINI_API_KEY',
            launch: 'gemini -m MODEL_ID',
            base: 'GOOGLE_GEMINI_BASE_URL',
          },
          endpoint: root,
          steps: [
            t(
              'For manual setup, set GOOGLE_GEMINI_BASE_URL to the root above and GEMINI_API_KEY to your API key.'
            ),
            t(
              'Run gemini -m MODEL_ID in the same terminal with a generateContent model. In /auth, choose Gemini API Key.'
            ),
          ],
        },

        {
          id: 'antigravity-cli',
          title: 'Antigravity CLI',
          related: 'antigravity',
          icon: Terminal,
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
            t(
              'In ~/.gemini/antigravity-cli/settings.json, set modelProvider to gemini. Keep other settings intact.'
            ),
            t(
              'For manual setup, set GOOGLE_GEMINI_BASE_URL to the root above and GEMINI_API_KEY to your API key.'
            ),
            t('Run agy models, then agy --model MODEL_ID with a listed model.'),
          ],
          commands: {
            keyEnv: 'GEMINI_API_KEY',
            base: 'GOOGLE_GEMINI_BASE_URL',
            launch: 'agy --model MODEL_ID',
          },
          config: {
            title: 'settings.json',
            code: '{ "modelProvider": "gemini" }',
          },
        },
        {
          id: 'cline-cli',
          title: 'Cline CLI',
          related: 'cline',
          icon: Terminal,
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
          title: 'GitHub Copilot CLI',
          related: 'copilot',
          icon: Terminal,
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
          config: {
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
                models: [{ id: 'MODEL_ID', provider: 'xingzhi' }],
              },
              null,
              2
            ),
          },
        },
      ],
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
            'Compare the model and group in Usage Logs with the rates in Model Square. A connectivity check alone does not confirm a model request.'
          ),
        },
      ],
    },
  ]
}
