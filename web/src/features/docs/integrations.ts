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
import { N8n, OpenWebUI } from '@lobehub/icons'
import type { TFunction } from 'i18next'

import aiderIcon from '@/assets/brand-icons/aider.png'
import difyIcon from '@/assets/brand-icons/dify.svg'
import nodeIcon from '@/assets/brand-icons/nodejs.svg'
import openCodeIcon from '@/assets/brand-icons/opencode.png'
import pythonIcon from '@/assets/brand-icons/python.png'

import type { Guide } from './guides'

export function getIntegrations(
  t: TFunction,
  base: string,
  site: string
): Guide[] {
  const replaceModel = t(
    'Replace MODEL_ID with a Chat Completions model returned by GET /v1/models.'
  )
  const stream = (file: string) =>
    t(
      'Save the example as {{file}}. Replace MODEL_ID with a Responses model from GET /v1/models.',
      { file }
    )
  const verify = t(
    'Run the script in a terminal. The text should appear as it arrives. Check the model in Usage Logs.'
  )
  return [
    {
      id: 'open-webui',
      title: 'Open WebUI',
      icon: OpenWebUI,
      endpoint: base,
      url: 'https://docs.openwebui.com/getting-started/quick-start/connect-a-provider/starting-with-openai-compatible/',
      steps: [
        t(
          'As an admin, open Settings → Connections → + and select OpenAI-Compatible (Chat Completions).'
        ),
        t(
          'Enter the base URL and a dedicated key. Click Verify Connection, then save. Check who can use the shared connection.'
        ),
        t(
          'In a new chat, pick a model. If it is missing, check the Model IDs allowlist and the key’s model limits.'
        ),
      ],
    },
    {
      id: 'opencode',
      title: 'OpenCode v2',
      icon: openCodeIcon,
      endpoint: base,
      url: 'https://opencode.ai/docs/providers/#custom',
      steps: [
        {
          text: t(
            'Merge the provider into opencode.jsonc in your project. Keep existing providers.'
          ),
          example: {
            title: 'opencode.jsonc',
            code: JSON.stringify(
              {
                providers: {
                  xingzhi: {
                    name: site,
                    env: ['XINGZHI_API_KEY'],
                    package: '@opencode/ai/providers/openai-compatible',
                    settings: { baseURL: base },
                    models: { MODEL_ID: { name: 'MODEL_ID' } },
                  },
                },
              },
              null,
              2
            ),
          },
        },
        replaceModel,
        {
          text: t(
            'Launch in the project folder, then choose xingzhi/MODEL_ID with /models.'
          ),
          commands: { keyEnv: 'XINGZHI_API_KEY', launch: 'opencode' },
        },
      ],
    },
    {
      id: 'aider',
      title: 'Aider',
      icon: aiderIcon,
      endpoint: base,
      url: 'https://aider.chat/docs/llms/openai-compat.html',
      steps: [
        {
          text: t(
            'Install Aider if needed, then open a terminal in your project.'
          ),
          example: {
            title: 'aider-install',
            code: 'python -m pip install aider-install\naider-install',
          },
        },
        replaceModel,
        {
          text: t(
            'Keep the openai/ prefix. The command sets OPENAI_API_BASE for this session.'
          ),
          commands: {
            keyEnv: 'OPENAI_API_KEY',
            base: 'OPENAI_API_BASE',
            launch: 'aider --model openai/MODEL_ID',
          },
        },
      ],
    },
    {
      id: 'dify',
      title: 'Dify',
      icon: difyIcon,
      endpoint: base,
      url: 'https://docs.dify.ai/en/use-dify/workspace/model-providers',
      steps: [
        t(
          'In Integrations → Model Provider, install OpenAI-API-compatible. Click Add Model and select LLM.'
        ),
        t(
          'Use the exact Chat Completions model ID as the model name. Enter the key and API Base URL, select Chat and save.'
        ),
        t('Select the saved model in a chat app and test it in the preview.'),
      ],
    },
    {
      id: 'n8n',
      title: 'n8n · HTTP Request',
      icon: N8n.Color,
      endpoint: `${base}/chat/completions`,
      fullEndpoint: true,
      singleTask: true,
      url: 'https://docs.n8n.io/integrations/builtin/core-nodes/n8n-nodes-base.httprequest/',
      steps: [
        t(
          'Connect Manual Trigger to HTTP Request. Choose POST and paste the full endpoint above.'
        ),
        t(
          'Under Generic Credential Type → Header Auth, set Name to Authorization and Value to Bearer followed by a space and your key.'
        ),
        {
          text: t('Enable Send Body → JSON → Using JSON.'),
          example: {
            title: 'JSON',
            code: JSON.stringify(
              {
                model: 'MODEL_ID',
                messages: [{ role: 'user', content: 'Reply OK' }],
              },
              null,
              2
            ),
          },
        },
        replaceModel,
        t(
          'Execute the node and check choices[0].message.content for the reply.'
        ),
      ],
    },
    {
      id: 'python',
      title: 'Python · Responses',
      icon: pythonIcon,
      endpoint: base,
      singleTask: true,
      url: 'https://github.com/openai/openai-python#streaming-responses',
      steps: [
        'python3 -m pip install -U openai',
        {
          text: stream('demo.py'),
          example: {
            title: 'demo.py',
            code: `from openai import OpenAI

client = OpenAI(base_url=${JSON.stringify(base)})
stream = client.responses.create(
    model="MODEL_ID", input="Reply OK", stream=True
)
for event in stream:
    if event.type == "response.output_text.delta":
        print(event.delta, end="", flush=True)
print()`,
          },
        },
        {
          text: verify,
          commands: { keyEnv: 'OPENAI_API_KEY', launch: 'python3 demo.py' },
        },
      ],
    },
    {
      id: 'node',
      title: 'Node.js · Responses',
      icon: nodeIcon,
      endpoint: base,
      singleTask: true,
      url: 'https://github.com/openai/openai-node#streaming-responses',
      steps: [
        'npm install openai',
        {
          text: stream('demo.mjs'),
          example: {
            title: 'demo.mjs',
            code: `import OpenAI from "openai"

const client = new OpenAI({ baseURL: ${JSON.stringify(base)} })
const stream = await client.responses.create({
  model: "MODEL_ID", input: "Reply OK", stream: true
})
for await (const event of stream) {
  if (event.type === "response.output_text.delta") {
    process.stdout.write(event.delta)
  }
}
console.log()`,
          },
        },
        {
          text: verify,
          commands: { keyEnv: 'OPENAI_API_KEY', launch: 'node demo.mjs' },
        },
      ],
    },
  ]
}
