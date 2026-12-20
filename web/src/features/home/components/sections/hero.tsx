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
import { ArrowRight, ChevronRight, BookOpen, Link2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { CopyActionButton } from '@/components/copy-button'
import { PublicMenuContent } from '@/components/layout/components/public-menu-content'
import { Button } from '@/components/ui/button'
import { Sheet, SheetTrigger } from '@/components/ui/sheet'
import { Skeleton } from '@/components/ui/skeleton'
import { useCopyToClipboard } from '@/hooks/use-copy-to-clipboard'
import { useStatus } from '@/hooks/use-status'
import { useSystemConfig } from '@/hooks/use-system-config'
import { getOpenAIBaseUrl, getPublicApiInfo } from '@/lib/api-endpoint'
import { parseHeaderNavModulesFromStatus } from '@/lib/nav-modules'

import { GuideLinks, Starfield, ToolConnections } from './starlace'

import './hero.css'

function HomeEndpoint() {
  const { t } = useTranslation()
  const { copiedText, copyToClipboard } = useCopyToClipboard()
  const { status, loading, error, isPlaceholderData } = useStatus()
  if (loading || isPlaceholderData) {
    return (
      <Skeleton
        role='status'
        aria-label={t('Loading...')}
        className='mx-4 my-3 h-7'
      />
    )
  }
  const url = getOpenAIBaseUrl(getPublicApiInfo(status).defaultBaseUrl)
  if (error || !status || !url) {
    return (
      <p role='status' className='px-4 py-3 text-sm'>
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
      <Link2 className='size-5 shrink-0 max-[375px]:hidden' aria-hidden />
      <div className='min-w-0 flex-1 py-2 text-sm wrap-anywhere'>
        <div className='font-medium'>{t('OpenAI-compatible Base URL')}</div>
        <code className='select-all'>{url}</code>
      </div>
      <CopyActionButton
        isCopied={copiedText === url}
        onClick={() => void copyToClipboard(url)}
        tooltip={t('Copy API URL')}
        className='size-11 rounded-full text-blue-700 hover:bg-blue-500/10 dark:text-blue-300'
        iconClassName='size-5'
      />
    </div>
  )
}

function ConnectionGuides(props: { isAuthenticated: boolean }) {
  const { t } = useTranslation()
  return (
    <Sheet>
      <SheetTrigger
        render={<Button variant='ghost' className='starlace-guide-trigger' />}
      >
        <BookOpen className='size-5' aria-hidden />
        {t('Connection guides')}
        <ChevronRight aria-hidden className='ml-auto size-5 opacity-60' />
      </SheetTrigger>
      <PublicMenuContent title={t('Connection guides')}>
        <nav className='grid sm:grid-cols-2 landscape:grid-cols-2'>
          <GuideLinks isAuthenticated={props.isAuthenticated} compact />
        </nav>
      </PublicMenuContent>
    </Sheet>
  )
}

export function Hero(props: { isAuthenticated?: boolean }) {
  const { t } = useTranslation()
  const { wordmark } = useSystemConfig()
  const { status } = useStatus()
  const { pricing, docs } = parseHeaderNavModulesFromStatus(status)
  let start: { to: '/sign-in' | '/sign-up' | '/dashboard'; label: string } = {
    to: '/sign-up',
    label: t('Sign up for free'),
  }
  if (props.isAuthenticated) {
    start = { to: '/dashboard', label: t('Console') }
  } else if (status?.register_enabled === false) {
    start = { to: '/sign-in', label: t('Sign in') }
  }

  return (
    <>
      <section className='starlace-sky'>
        <Starfield />
        <div className='starlace-stage'>
          <div className='starlace-intro'>
            <h1 className='wrap-anywhere'>{wordmark}</h1>
            <p className='starlace-tagline'>
              {t('One key for multiple AI models')}
            </p>
            <p className='starlace-summary'>
              {t('Use GPT, Claude and Gemini in your favorite tools.')}
            </p>
            <div className='starlace-actions'>
              <Button
                className='starlace-primary'
                render={<Link to={start.to} />}
              >
                {start.label} <ArrowRight aria-hidden />
              </Button>
              {pricing.enabled && (
                <Button variant='secondary' render={<Link to='/pricing' />}>
                  {t('Models & pricing')}
                </Button>
              )}
            </div>
            <div className='starlace-tools'>
              <HomeEndpoint />
              {docs && (
                <ConnectionGuides isAuthenticated={!!props.isAuthenticated} />
              )}
            </div>
          </div>
        </div>
      </section>
      {(pricing.enabled || docs) && (
        <ToolConnections
          pricing={pricing.enabled}
          docs={docs}
          isAuthenticated={!!props.isAuthenticated}
        />
      )}
    </>
  )
}
