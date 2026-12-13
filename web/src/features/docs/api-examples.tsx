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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { CodeBlockFrame } from '@/components/ai-elements/code-block'
import { CopyButton } from '@/components/copy-button'
import {
  Accordion,
  AccordionContent,
  AccordionItem,
  AccordionTrigger,
} from '@/components/ui/accordion'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'

export function ApiExamples(props: { root: string }) {
  const { t } = useTranslation()
  const [index, setIndex] = useState(0)
  const messages = [{ role: 'user', content: 'Reply OK' }]
  const deepSeek = {
    name: 'DeepSeek',
    path: '/v1/chat/completions',
    body: {
      model: 'deepseek-flash',
      messages,
      thinking: { type: 'enabled' },
      reasoning_effort: 'high',
    },
    result: 'choices[0].message.content',
  }
  const examples = [
    { name: 'GET /v1/models', path: '/v1/models', result: 'data[].id' },
    {
      name: 'OpenAI Responses',
      path: '/v1/responses',
      body: { model: 'MODEL_ID', input: 'Reply OK' },
      result: 'output[].content[].text',
    },
    {
      name: 'Chat Completions',
      path: '/v1/chat/completions',
      body: { model: 'MODEL_ID', messages },
      result: 'choices[0].message.content',
    },
    {
      name: 'Anthropic Messages',
      path: '/v1/messages',
      headers: ['x-api-key: $OPENAI_API_KEY', 'anthropic-version: 2023-06-01'],
      body: { model: 'MODEL_ID', max_tokens: 128, messages },
      result: 'content[].text',
    },
    {
      name: 'Gemini generateContent',
      path: '/v1beta/models/MODEL_ID:generateContent',
      headers: ['x-goog-api-key: $OPENAI_API_KEY'],
      body: { contents: [{ parts: [{ text: 'Reply OK' }] }] },
      result: 'candidates[0].content.parts[].text',
    },
    deepSeek,
  ]
  const example = examples[index]
  const headers =
    'headers' in example && example.headers
      ? example.headers
      : ['Authorization: Bearer $OPENAI_API_KEY']
  const url = (props.root + example.path).replaceAll("'", "'\\''")
  const args = [`curl -sS '${url}'`, ...headers.map((h) => `-H "${h}"`)]
  if (example.body) {
    args.push(
      `-H "Content-Type: application/json"`,
      `-d '${JSON.stringify(example.body, null, 2)}'`
    )
  }
  const code = args.join(' \\' + '\n  ')
  return (
    <div className='space-y-3'>
      <NativeSelect
        aria-label={t('Endpoint')}
        className='w-full [&>select]:min-h-11'
        value={index}
        onChange={(e) => setIndex(Number(e.target.value))}
      >
        {examples.map((item, i) => (
          <NativeSelectOption value={i} key={item.name}>
            {item.name}
          </NativeSelectOption>
        ))}
      </NativeSelect>
      <p className='text-sm leading-relaxed'>
        {example.body
          ? t(
              'Set OPENAI_API_KEY to your key in the terminal. Keep it out of source code and screenshots.'
            )
          : t(
              'Set OPENAI_API_KEY in your shell, then run this command to list the available models.'
            )}
      </p>
      {example.body && (
        <p className='text-muted-foreground text-sm'>
          {t(
            'Use an ID from GET /v1/models in place of MODEL_ID or the sample model. Match the protocol to the model.'
          )}
        </p>
      )}
      {example === deepSeek && (
        <p className='text-muted-foreground text-sm'>
          {t(
            'For supported Chat models, use thinking.type to enable or disable thinking and reasoning_effort to set the level. Available levels depend on the model.'
          )}
        </p>
      )}
      <GuideCode title='cURL · Bash' code={code} />
      <p className='text-muted-foreground text-sm'>
        {t('Response')} →{' '}
        <code className='text-foreground'>{example.result}</code>
      </p>
    </div>
  )
}

export function GuideCode(props: { title: string; code: string }) {
  const { t } = useTranslation()
  return (
    <CodeBlockFrame
      showToolbar
      title={props.title}
      endActions={
        <CopyButton
          value={props.code}
          className='size-10'
          tooltip={t('Copy code')}
        />
      }
    >
      <pre className='p-4 font-mono text-[13px] leading-relaxed break-all whitespace-pre-wrap'>
        {props.code}
      </pre>
    </CodeBlockFrame>
  )
}

export function TerminalExamples(props: {
  root: string
  keyEnv: string
  launch: string
  base?: string
}) {
  const { t } = useTranslation()
  const bash = ['(']
  const windows = []
  if (props.base) {
    const url = props.root.replaceAll("'", "'\\''")
    bash.push(`  export ${props.base}='${url}'`)
    windows.push(`$env:${props.base} = '${props.root.replaceAll("'", "''")}'`)
  }
  bash.push(
    `  read -rsp 'API Key: ' ${props.keyEnv} || exit 1`,
    '  echo',
    `  export ${props.keyEnv}`,
    `  ${props.launch}`,
    ')'
  )
  windows.push(
    `$env:${props.keyEnv} = [System.Net.NetworkCredential]::new('', (Read-Host 'API Key' -AsSecureString)).Password`,
    props.launch
  )
  return (
    <Accordion className='mt-2'>
      {[
        { title: 'Bash', lines: bash },
        { title: 'Windows PowerShell', lines: windows },
      ].map(({ title, lines }) => (
        <AccordionItem key={title} value={title}>
          <AccordionTrigger>
            {t('Code samples')} · {title}
          </AccordionTrigger>
          <AccordionContent>
            <p>
              {t(
                'Open a fresh terminal. Replace MODEL_ID if present, run the commands, then enter your key at the prompt. Close the terminal when done.'
              )}
            </p>
            <GuideCode title={title} code={lines.join('\n')} />
          </AccordionContent>
        </AccordionItem>
      ))}
    </Accordion>
  )
}
