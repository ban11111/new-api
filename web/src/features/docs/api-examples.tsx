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
import { Link } from '@tanstack/react-router'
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
import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { getOpenAIBaseUrl } from '@/lib/api-endpoint'
import { curlWithKey, shellWithKey } from '@/lib/terminal-examples'

import type { GuideCommands, GuideConfig } from './guides'

function KeyPromptHelp() {
  const { t } = useTranslation()
  return (
    <p className='text-sm leading-relaxed'>
      {t(
        'Paste the command into your terminal and press Enter. At the API Key prompt, copy the full key from API Keys, paste it and press Enter. Your input is hidden.'
      )}
    </p>
  )
}

export function ApiExamples(props: { root: string }) {
  const { t } = useTranslation()
  const [endpoint, setEndpoint] = useState('Chat Completions')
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
  const example = examples.find((item) => item.name === endpoint) ?? examples[0]
  const headers = 'headers' in example ? example.headers : undefined
  return (
    <div className='space-y-3'>
      <NativeSelect
        aria-label={t('Endpoint')}
        className='w-full [&>select]:min-h-11'
        value={endpoint}
        onChange={(e) => setEndpoint(e.target.value)}
      >
        {examples.map((item) => (
          <NativeSelectOption value={item.name} key={item.name}>
            {item.name}
          </NativeSelectOption>
        ))}
      </NativeSelect>
      <KeyPromptHelp />
      {example.body && (
        <p className='text-muted-foreground text-sm'>
          {t('Running this request may incur charges.')}{' '}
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
      <GuideCode
        title='cURL · Bash / zsh'
        code={curlWithKey(props.root + example.path, headers, example.body)}
      />
      <p className='text-muted-foreground text-sm'>
        {t('Response')} →{' '}
        <code className='text-foreground'>{example.result}</code>
      </p>
    </div>
  )
}

export function GuideCode(props: GuideConfig) {
  const { t } = useTranslation()
  const { migration, title, code } = props
  if (!migration) return <CopyableExample title={title} code={code} />

  return (
    <Tabs defaultValue='new' className='min-w-0'>
      <TabsList
        aria-label={title}
        className='grid w-full grid-cols-2 group-data-horizontal/tabs:h-auto'
      >
        <TabsTrigger value='new' className='h-auto min-h-10 whitespace-normal'>
          {t('New file')}
        </TabsTrigger>
        <TabsTrigger
          value='existing'
          className='h-auto min-h-10 whitespace-normal'
        >
          {t('Existing file')}
        </TabsTrigger>
      </TabsList>
      <TabsContent value='new'>
        <CopyableExample title={title} code={code} />
      </TabsContent>
      <TabsContent value='existing' className='space-y-2 leading-relaxed'>
        <p>
          {t(
            'Update these settings before the first section. Add only missing lines.'
          )}
        </p>
        <code className='bg-muted block rounded-lg p-2 wrap-anywhere whitespace-pre-wrap select-text'>
          {migration.defaults}
        </code>
        <p>
          {t(
            'Replace [model_providers.gateway] and its old auth section with the block below. If absent, append it. Keep all other sections.'
          )}
        </p>
        <CopyableExample title={title} code={migration.provider} />
      </TabsContent>
    </Tabs>
  )
}

function CopyableExample(props: { title: string; code: string }) {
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

export function TerminalExamples(props: GuideCommands & { root: string }) {
  const { t } = useTranslation()
  const { keyEnv, base, launch, root } = props
  const shell = shellWithKey(
    keyEnv,
    launch,
    base && `${base}='${root.replaceAll("'", "'\\''")}'`
  )
  const powershell = [
    '& {',
    ...(base ? [`  $env:${base} = '${root.replaceAll("'", "''")}'`] : []),
    `  $env:${keyEnv} = [System.Net.NetworkCredential]::new('', (Read-Host 'API Key' -AsSecureString)).Password`,
    `  if (!$env:${keyEnv}) { return }`,
    `  ${launch}`,
    '}',
  ].join('\n')
  const windowsTitle = 'Windows PowerShell'
  const unixTitle = 'macOS / Linux'
  return (
    <div className='mt-2 flex flex-wrap gap-2'>
      {[unixTitle, windowsTitle].map((title) => {
        const windows = title === windowsTitle
        return (
          <Dialog
            key={title}
            title={windows ? title : 'macOS / Linux · Bash / zsh'}
            trigger={
              <Button variant='outline' className='min-h-10'>
                {title}
                {!windows && <span className='sr-only'> Bash / zsh</span>}
              </Button>
            }
            contentClassName='max-h-[calc(100dvh-2rem-env(safe-area-inset-top,0px)-env(safe-area-inset-bottom,0px))]'
            bodyClassName='space-y-3 text-sm leading-relaxed [&_pre]:break-normal [&_pre]:wrap-anywhere'
            footer={
              <Button
                variant='outline'
                className='min-h-10'
                render={
                  <Link to='/keys' target='_blank' rel='noopener noreferrer' />
                }
              >
                {t('API Keys')} ↗
              </Button>
            }
          >
            {windows && (
              <p>
                {t(
                  'Open a new PowerShell window. Close it when you finish to clear the session variables.'
                )}
              </p>
            )}
            <KeyPromptHelp />
            <GuideCode
              title={windows ? windowsTitle : 'Bash / zsh'}
              code={windows ? powershell : shell}
            />
          </Dialog>
        )
      })}
    </div>
  )
}

export function ApiAddresses(props: { root: string }) {
  const { t } = useTranslation()
  const [path, setPath] = useState('/v1/chat/completions')
  const addresses = [
    {
      label: t('Root URL'),
      value: props.root,
      hint: t(
        'Use when the client adds the version and path, as in Cherry Studio.'
      ),
    },
    {
      label: t('Base URL'),
      value: getOpenAIBaseUrl(props.root),
      hint: t(
        'Use with the OpenAI SDK. It adds the operation, such as /responses.'
      ),
    },
    {
      label: t('Endpoint'),
      value: props.root + path,
      hint: t('For direct HTTP requests. Paste the complete URL once.'),
    },
  ]
  return (
    <dl className='divide-y sm:max-lg:landscape:grid sm:max-lg:landscape:grid-cols-3 sm:max-lg:landscape:gap-4 sm:max-lg:landscape:divide-y-0'>
      {addresses.map(({ label, value, hint }, i) => (
        <div key={label} className='space-y-1 py-2'>
          <dt className='flex flex-wrap items-center gap-2 font-medium'>
            {label}
            {i === 2 && (
              <NativeSelect
                className='max-w-full [&>select]:min-h-10'
                aria-label={label}
                value={path}
                onChange={(e) => setPath(e.target.value)}
              >
                {[
                  '/v1/chat/completions',
                  '/v1/responses',
                  '/v1/messages',
                  '/v1/models',
                ].map((item) => (
                  <NativeSelectOption key={item} value={item}>
                    {item}
                  </NativeSelectOption>
                ))}
              </NativeSelect>
            )}
          </dt>
          <dd className='space-y-1 text-sm'>
            <p className='text-muted-foreground'>{hint}</p>
            <div className='bg-muted/50 flex items-center gap-2 rounded-lg border pr-1 pl-3'>
              <code className='min-w-0 flex-1 py-2 wrap-anywhere select-text'>
                {props.root}
                <wbr />
                {value.slice(props.root.length)}
              </code>
              <CopyButton
                value={value}
                className='size-11'
                tooltip={t('Copy URL')}
                aria-label={`${t('Copy URL')} · ${label}`}
              />
            </div>
          </dd>
        </div>
      ))}
    </dl>
  )
}
