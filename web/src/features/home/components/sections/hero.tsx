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
  CherryStudio,
  Claude,
  ClaudeCode,
  Codex,
  DeepSeek,
  Gemini,
  GithubCopilot,
  OpenAI,
  Qwen,
} from '@lobehub/icons'
import { Link } from '@tanstack/react-router'
import {
  ArrowRight,
  ArrowUpRight,
  BookOpen,
  KeyRound,
  Link2,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { Button } from '@/components/ui/button'
import { Skeleton } from '@/components/ui/skeleton'
import { useStatus } from '@/hooks/use-status'
import { useSystemConfig } from '@/hooks/use-system-config'
import { getOpenAIBaseUrl, getPublicApiInfo } from '@/lib/api-endpoint'

import './hero.css'

const models = [
  { name: 'OpenAI', search: 'gpt', icon: OpenAI, text: OpenAI.Text },
  { name: 'Claude', search: 'claude', icon: Claude.Color, text: Claude.Text },
  { name: 'Gemini', search: 'gemini', icon: Gemini.Color, text: Gemini.Text },
  {
    name: 'DeepSeek',
    search: 'deepseek',
    icon: DeepSeek.Color,
    text: DeepSeek.Text,
  },
  { name: 'Qwen', search: 'qwen', icon: Qwen.Color, text: Qwen.Text },
]

const guides = [
  { name: 'Codex', guide: 'codex', icon: Codex.Color },
  { name: 'Claude Code', guide: 'claude-code', icon: ClaudeCode.Color },
  { name: 'GitHub Copilot', guide: 'copilot', icon: GithubCopilot },
  { name: 'Cherry Studio', guide: 'cherry-studio', icon: CherryStudio.Color },
]

function HomeEndpoint() {
  const { t } = useTranslation()
  const { status, loading, error, isPlaceholderData } = useStatus()
  if (loading || isPlaceholderData) {
    return (
      <Skeleton
        role='status'
        aria-label={t('Loading...')}
        className='h-11 w-80 max-w-full'
      />
    )
  }
  const url = getOpenAIBaseUrl(getPublicApiInfo(status).defaultBaseUrl)
  if (error || !status || !url) {
    return (
      <p role='status' className='max-w-sm text-sm'>
        {t('Could not load the API address. Check API Keys before connecting.')}
      </p>
    )
  }
  return (
    <div
      className='starlace-endpoint'
      role='group'
      aria-label={t('OpenAI-compatible Base URL')}
    >
      <Link2 className='size-4 shrink-0' aria-hidden />
      <code className='min-w-0 text-sm wrap-anywhere select-all'>{url}</code>
      <CopyButton
        value={url}
        tooltip={t('Copy API URL')}
        className='size-11 rounded-full hover:bg-blue-500/10'
      />
    </div>
  )
}

export function Hero(props: { isAuthenticated?: boolean }) {
  const { t } = useTranslation()
  const { wordmark } = useSystemConfig()
  const { status } = useStatus()
  const start = status?.register_enabled === false ? '/sign-in' : '/sign-up'
  return (
    <>
      <section className='starlace-sky'>
        <div className='starlace-width'>
          <div className='starlace-intro'>
            <h1 className='font-public-sans wrap-anywhere'>{wordmark}</h1>
            <p className='starlace-tagline'>
              {t('One API for multiple AI models')}
            </p>
            <p className='starlace-summary'>
              {t(
                'Use one API key for GPT, Claude and Gemini in your favorite tools.'
              )}
            </p>
            <div className='starlace-actions'>
              <Button
                className='starlace-primary'
                render={
                  <Link to={props.isAuthenticated ? '/dashboard' : start} />
                }
              >
                {props.isAuthenticated
                  ? t('Go to Dashboard')
                  : t('Get Started')}
                <ArrowRight aria-hidden />
              </Button>
              <Button
                variant='outline'
                className='starlace-secondary'
                render={<Link to='/docs' />}
              >
                <BookOpen aria-hidden />
                {t('Docs')}
              </Button>
            </div>
            <HomeEndpoint />
          </div>
        </div>
      </section>
      <nav
        aria-label={t('Model Square')}
        className='starlace-models starlace-width'
      >
        {models.map(({ name, search, icon: Icon, text: Wordmark }) => (
          <Link
            key={name}
            to='/pricing'
            search={{ search }}
            aria-label={name}
            className='inline-flex min-h-11 items-center justify-center gap-2 rounded-md transition-colors hover:text-blue-600 dark:hover:text-blue-300'
          >
            <Icon size='1.3em' aria-hidden />
            <Wordmark size='1em' aria-hidden />
          </Link>
        ))}
        <Button
          variant='link'
          className='h-11 text-sm text-blue-700 dark:text-blue-300'
          render={<Link to='/pricing' />}
        >
          {t('View Pricing')} <ArrowUpRight aria-hidden />
        </Button>
      </nav>
      <section className='starlace-guides starlace-width'>
        <div className='flex flex-wrap items-center justify-between gap-2'>
          <h2 className='text-2xl font-semibold tracking-tight sm:text-3xl'>
            {t('Connect your tools')}
          </h2>
          <Button
            variant='link'
            className='h-11 px-0'
            render={
              <Link
                to={props.isAuthenticated ? '/keys' : '/docs'}
                search={props.isAuthenticated ? {} : { guide: 'keys' }}
              />
            }
          >
            <KeyRound aria-hidden />
            {t('API Keys')}
          </Button>
        </div>
        <div className='mt-4 grid gap-x-7 sm:grid-cols-2 lg:grid-cols-4'>
          {guides.map(({ name, guide, icon: Icon }) => (
            <Link
              key={guide}
              to='/docs'
              search={{ guide }}
              className='group border-border/70 flex items-center gap-3 border-b py-5 font-medium transition-colors hover:text-blue-600 dark:hover:text-blue-300'
            >
              <Icon size={28} aria-hidden />
              {name}
              <ArrowUpRight
                className='text-muted-foreground ml-auto size-4'
                aria-hidden
              />
            </Link>
          ))}
        </div>
      </section>
    </>
  )
}
