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
import { Fragment, useMemo } from 'react'
import { Trans, useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { HtmlContent } from '@/components/html-content'
import { Button } from '@/components/ui/button'
import { useStatus } from '@/hooks/use-status'
import { useSystemConfig } from '@/hooks/use-system-config'
import { DEFAULT_LOGO, DEFAULT_SYSTEM_NAME } from '@/lib/constants'
import { cn } from '@/lib/utils'

interface FooterLink {
  text: string
  href: string
  search?: { guide: string }
}

interface FooterColumnProps {
  title: string
  links: FooterLink[]
}

interface FooterProps {
  logo?: string
  name?: string
  columns?: FooterColumnProps[]
  copyright?: string
  className?: string
}

function FooterLinkItem(props: { link: FooterLink }) {
  const { t } = useTranslation()
  const isExternal = props.link.href.startsWith('http')
  const label = t(props.link.text)

  if (isExternal) {
    return (
      <a
        href={props.link.href}
        target='_blank'
        rel='noopener noreferrer'
        className='text-muted-foreground hover:text-foreground text-sm transition-colors duration-200'
      >
        {label}
      </a>
    )
  }

  return (
    <Link
      to={props.link.href}
      search={props.link.search}
      className='text-muted-foreground hover:text-foreground text-sm transition-colors duration-200'
    >
      {label}
    </Link>
  )
}

// Renders User Agreement / Privacy Policy links inline with the parent's
// copyright row when either is configured in System Settings → Site. Emits
// fragmented siblings so the parent flex container's gap controls spacing.
function LegalLinks(props: { leadingSeparator?: boolean }) {
  const { t } = useTranslation()
  const { status } = useStatus()
  const items: { key: string; label: string; href: string }[] = []
  if (status?.user_agreement_enabled) {
    items.push({
      key: 'user-agreement',
      label: t('User Agreement'),
      href: '/user-agreement',
    })
  }
  if (status?.privacy_policy_enabled) {
    items.push({
      key: 'privacy-policy',
      label: t('Privacy Policy'),
      href: '/privacy-policy',
    })
  }
  if (items.length === 0) {
    return null
  }
  return (
    <>
      {items.map((item, index) => (
        <Fragment key={item.key}>
          {(props.leadingSeparator || index > 0) && (
            <span aria-hidden='true' className='text-muted-foreground/30'>
              ·
            </span>
          )}
          <Link
            to={item.href}
            className='hover:text-foreground transition-colors duration-200'
          >
            {item.label}
          </Link>
        </Fragment>
      ))}
    </>
  )
}

export function LegalNotices(props: { site: string }) {
  const { t } = useTranslation()
  return (
    <Dialog
      title={t('Legal notices')}
      trigger={
        <Button
          variant='link'
          className='text-muted-foreground min-h-10 px-1 text-xs'
        >
          {t('Legal notices')}
        </Button>
      }
      bodyClassName='space-y-3 text-sm'
    >
      <p>
        {t('{{site}} is a modified version of the upstream project.', {
          site: props.site,
        })}
      </p>
      <p>
        <Trans
          i18nKey='Frontend design and development by <project>New API</project> contributors.'
          components={{
            project: (
              <a
                href='https://github.com/QuantumNous/new-api'
                target='_blank'
                rel='noopener noreferrer'
                className='text-primary underline underline-offset-4'
              />
            ),
          }}
        />
      </p>
      <a
        href='https://github.com/QuantumNous/new-api/blob/main/LICENSE'
        target='_blank'
        rel='noopener noreferrer'
        className='text-primary block underline underline-offset-4'
      >
        {t('View the AGPL v3.0 license')}
      </a>
    </Dialog>
  )
}

export function Footer(props: FooterProps) {
  const { t } = useTranslation()
  const {
    systemName,
    logo: systemLogo,
    footerHtml,
    demoSiteEnabled,
  } = useSystemConfig()

  const displayLogo = systemLogo || props.logo || DEFAULT_LOGO
  const displayName = systemName || props.name || DEFAULT_SYSTEM_NAME
  const isDemoSiteMode = Boolean(demoSiteEnabled)
  const currentYear = new Date().getFullYear()

  const fallbackColumns = useMemo<FooterColumnProps[]>(
    () => [
      {
        title: t('footer.columns.about.title'),
        links: [
          {
            text: t('footer.columns.about.links.aboutProject'),
            href: '/about',
          },
          {
            text: t('Models & pricing'),
            href: '/pricing',
          },
          {
            text: t('API Keys'),
            href: '/keys',
          },
        ],
      },
      {
        title: t('footer.columns.docs.title'),
        links: [
          {
            text: t('footer.columns.docs.links.quickStart'),
            href: '/docs',
          },
          {
            text: t('Troubleshooting'),
            href: '/docs',
            search: { guide: 'troubleshooting' },
          },
          {
            text: t('footer.columns.docs.links.apiDocs'),
            href: '/docs',
            search: { guide: 'api' },
          },
        ],
      },
      {
        title: t('AI tools'),
        links: [
          { text: 'Codex', href: '/docs', search: { guide: 'codex' } },
          { text: 'WorkBuddy', href: '/docs', search: { guide: 'workbuddy' } },
          { text: 'DeepSeek', href: '/docs', search: { guide: 'deepseek' } },
        ],
      },
    ],
    [t]
  )

  const displayColumns = props.columns ?? fallbackColumns

  if (footerHtml) {
    return (
      <footer
        className={cn(
          'border-border/40 relative z-10 border-t',
          props.className
        )}
      >
        <div className='mx-auto w-full max-w-6xl px-6 py-5'>
          <div className='bg-muted/20 border-border/50 flex flex-col items-center justify-between gap-4 rounded-2xl border px-4 py-4 backdrop-blur-sm sm:flex-row sm:px-5'>
            <HtmlContent
              variant='embedded'
              content={footerHtml}
              className='custom-footer text-muted-foreground min-w-0 text-center text-sm sm:text-left'
            />
            <div className='border-border/60 text-muted-foreground/45 flex w-full flex-wrap items-center justify-center gap-x-3 gap-y-1 border-t pt-4 text-xs sm:w-auto sm:justify-end sm:border-t-0 sm:border-l sm:pt-0 sm:pl-5'>
              <LegalLinks />
              <LegalNotices site={displayName} />
            </div>
          </div>
        </div>
      </footer>
    )
  }

  return (
    <footer
      className={cn('border-border/40 relative z-10 border-t', props.className)}
    >
      <div
        className={cn(
          'mx-auto max-w-7xl px-5 pb-[max(1.5rem,env(safe-area-inset-bottom))] sm:px-8',
          isDemoSiteMode
            ? 'pt-12 md:pt-16'
            : 'pt-6 sm:flex sm:items-center sm:justify-between sm:gap-5'
        )}
      >
        <div className='flex flex-col justify-between gap-10 md:flex-row md:gap-16'>
          {/* Brand column */}
          <div className='shrink-0'>
            <Link to='/' className='group flex items-center gap-2.5'>
              <img
                src={displayLogo}
                alt={displayName}
                className='size-7 rounded-lg object-contain'
              />
              <span className='text-sm font-semibold tracking-tight'>
                {displayName}
              </span>
            </Link>
            {isDemoSiteMode && (
              <p className='text-muted-foreground mt-3 max-w-[200px] text-xs leading-relaxed'>
                {t('Powerful API Management Platform')}
              </p>
            )}
          </div>

          {/* Links columns */}
          {isDemoSiteMode && (
            <div className='grid grid-cols-2 gap-6 wrap-anywhere sm:grid-cols-3 lg:gap-12'>
              {displayColumns.map((column) => (
                <div key={column.title}>
                  <p className='text-muted-foreground/50 mb-3 text-xs font-medium tracking-wider uppercase'>
                    {t(column.title)}
                  </p>
                  <ul className='space-y-2.5'>
                    {column.links.map((link) => (
                      <li key={link.text}>
                        <FooterLinkItem link={link} />
                      </li>
                    ))}
                  </ul>
                </div>
              ))}
            </div>
          )}
        </div>

        {/* Copyright + optional legal links inline on the left, project
            attribution on the right; wraps on narrow screens. */}
        <div
          className={cn(
            'flex flex-wrap items-center justify-between gap-x-3 gap-y-2',
            isDemoSiteMode
              ? 'border-border/30 mt-12 border-t pt-6'
              : 'mt-3 sm:mt-0'
          )}
        >
          <div className='text-muted-foreground flex flex-wrap items-center justify-center gap-x-2 gap-y-1 text-xs sm:justify-start'>
            <span>
              &copy; {currentYear} {displayName}.{' '}
              {props.copyright ?? t('footer.defaultCopyright')}
            </span>
            <LegalLinks leadingSeparator />
          </div>
          <LegalNotices site={displayName} />
        </div>
      </div>
    </footer>
  )
}
