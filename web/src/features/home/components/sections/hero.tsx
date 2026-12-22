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
import { ArrowRight, ChevronRight, BookOpen, Zap } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { PublicMenuContent } from '@/components/layout/components/public-menu-content'
import { Button } from '@/components/ui/button'
import { Sheet, SheetTrigger } from '@/components/ui/sheet'
import { useStatus } from '@/hooks/use-status'
import { useSystemConfig } from '@/hooks/use-system-config'
import { parseHeaderNavModulesFromStatus } from '@/lib/nav-modules'

import { GuideLinks, Starfield, ToolConnections } from './starlace'

import './hero.css'

function ConnectionGuides(props: { isAuthenticated: boolean }) {
  const { t } = useTranslation()
  return (
    <Sheet>
      <SheetTrigger
        render={<Button variant='ghost' className='starlace-guide-trigger' />}
      >
        <BookOpen className='size-5' aria-hidden />
        {t('Client setup guides')}
        <ChevronRight aria-hidden className='ml-auto size-5 opacity-60' />
      </SheetTrigger>
      <PublicMenuContent title={t('Client setup guides')}>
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
              {docs && (
                <Link
                  to='/docs'
                  search={{ guide: 'cc-switch' }}
                  className='flex min-h-11 items-center gap-3 rounded-t-[1.125rem] px-4 pt-1 text-base font-semibold text-blue-800 hover:underline dark:text-blue-200'
                >
                  <Zap className='size-5 shrink-0' aria-hidden />
                  CC Switch · {t('One-click setup')}
                  <ArrowRight className='ml-auto size-5 shrink-0' aria-hidden />
                </Link>
              )}
              <p className='px-4 py-3 text-sm font-medium text-balance not-first:pt-0'>
                {docs
                  ? t(
                      'Import your API key, endpoint and model in one click. No manual setup needed.'
                    )
                  : t('Create a key → Set up your tool → Send a test message')}
              </p>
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
