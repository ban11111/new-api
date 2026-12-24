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
import {
  ArrowRight,
  ChevronRight,
  ChevronsRight,
  Download,
  KeyRound,
  MonitorCheck,
  Smartphone,
  Tag,
} from 'lucide-react'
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
  const steps = [
    { icon: MonitorCheck, label: t('Install a suggested app') },
    { icon: KeyRound, label: t('Sign in and create an API key') },
    { icon: Download, label: t('Import in one click to finish setup') },
  ]

  return (
    <div className='starlace-setup'>
      <h2 id='starlace-setup-title' className='text-sm font-semibold'>
        {t('Set up with CC Switch')}
      </h2>
      <ol aria-labelledby='starlace-setup-title' className='grid grid-cols-3'>
        {steps.map(({ icon: Icon, label }, index) => (
          <li key={label} className='relative flex flex-col items-center'>
            <span className='starlace-step-icon'>
              <Icon aria-hidden />
            </span>
            {index < steps.length - 1 && (
              <ChevronsRight aria-hidden className='starlace-step-arrow' />
            )}
            <span className='text-balance whitespace-pre-line'>{label}</span>
          </li>
        ))}
      </ol>
      <div className='starlace-setup-links'>
        <Sheet>
          <SheetTrigger render={<Button variant='link' />}>
            <span>{t('Recommended apps and guides')}</span>
            <ChevronRight aria-hidden />
          </SheetTrigger>
          <PublicMenuContent title={t('Client setup guides')}>
            <nav className='grid min-[360px]:grid-cols-2 landscape:grid-cols-2'>
              <GuideLinks isAuthenticated={props.isAuthenticated} compact />
            </nav>
          </PublicMenuContent>
        </Sheet>
        <span aria-hidden className='h-4 w-px shrink-0 bg-current opacity-40' />
        <Link to='/docs' search={{ guide: 'cc-switch' }}>
          <span>{t('CC Switch import guide')}</span>
          <ArrowRight aria-hidden className='size-4 shrink-0' />
        </Link>
      </div>
    </div>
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
              <Button
                className='starlace-mobile'
                variant='secondary'
                render={<Link to='/keys' search={{ mobile: true }} />}
              >
                <Smartphone aria-hidden />
                {t('Use AI on your phone')}
              </Button>
              {pricing.enabled && (
                <Button
                  className='starlace-pricing'
                  variant='secondary'
                  render={<Link to='/pricing' />}
                >
                  <Tag aria-hidden />
                  {t('Models & pricing')}
                </Button>
              )}
            </div>
            {docs ? (
              <ConnectionGuides isAuthenticated={!!props.isAuthenticated} />
            ) : (
              <p className='starlace-tools px-4 py-3 text-sm font-medium text-balance'>
                {t('Create a key → Set up your tool → Send a test message')}
              </p>
            )}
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
