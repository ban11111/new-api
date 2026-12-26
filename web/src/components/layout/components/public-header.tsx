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
import { Link, useNavigate, useRouterState } from '@tanstack/react-router'
import { Menu, SearchIcon } from 'lucide-react'
import { useCallback, useEffect, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { LanguageSwitcher } from '@/components/language-switcher'
import { NotificationPopover } from '@/components/notification-popover'
import { ProfileDropdown } from '@/components/profile-dropdown'
import { RouteSwitcher } from '@/components/route-switcher'
import { ThemeSwitch } from '@/components/theme-switch'
import { Button } from '@/components/ui/button'
import { Sheet, SheetTrigger } from '@/components/ui/sheet'
import { Skeleton } from '@/components/ui/skeleton'
import { SystemUpdateAction } from '@/features/system-update/system-update-action'
import { useNotifications } from '@/hooks/use-notifications'
import { useSystemConfig } from '@/hooks/use-system-config'
import { useTopNavLinks } from '@/hooks/use-top-nav-links'
import { cn } from '@/lib/utils'
import { useAuthStore } from '@/stores/auth-store'

import { defaultTopNavLinks } from '../config/top-nav.config'
import type { TopNavLink } from '../types'
import { HeaderLogo } from './header-logo'
import { NavLinkItem } from './nav-link-item'
import { PublicMenuContent } from './public-menu-content'

const AUTH_PROMPT_SECONDS = 5

type AuthPromptTarget = {
  title: string
  href: string
}

export interface PublicHeaderProps {
  navLinks?: TopNavLink[]
  mobileLinks?: TopNavLink[]
  navContent?: React.ReactNode
  showThemeSwitch?: boolean
  showLanguageSwitcher?: boolean
  logo?: React.ReactNode
  siteName?: string
  homeUrl?: string
  leftContent?: React.ReactNode
  rightContent?: React.ReactNode
  showNavigation?: boolean
  showAuthButtons?: boolean
  showNotifications?: boolean
  className?: string
}

export function PublicHeader(props: PublicHeaderProps) {
  const {
    navLinks = defaultTopNavLinks,
    showThemeSwitch = true,
    showLanguageSwitcher = true,
    logo: customLogo,
    siteName: customSiteName,
    homeUrl = '/',
    showAuthButtons = true,
    showNotifications = true,
  } = props

  const { t } = useTranslation()
  const navigate = useNavigate()
  const [scrolled, setScrolled] = useState(false)
  const [mobileOpen, setMobileOpen] = useState(false)
  const [authPromptTarget, setAuthPromptTarget] =
    useState<AuthPromptTarget | null>(null)
  const [authPromptSecondsLeft, setAuthPromptSecondsLeft] =
    useState(AUTH_PROMPT_SECONDS)
  const { auth } = useAuthStore()
  const {
    systemName,
    logo: systemLogo,
    loading,
    logoLoaded,
  } = useSystemConfig()
  const dynamicLinks = useTopNavLinks()
  const notifications = useNotifications()
  const routerState = useRouterState()
  const pathname = routerState.location.pathname

  const user = auth.user
  const isAuthenticated = !!user
  const displaySiteName = customSiteName || systemName
  const links = dynamicLinks.length > 0 ? dynamicLinks : navLinks

  let logoContent: ReactNode = (
    <HeaderLogo
      src={systemLogo}
      loading={loading}
      logoLoaded={logoLoaded}
      className='size-full rounded-lg object-contain'
    />
  )
  if (customLogo) logoContent = customLogo
  if (loading) logoContent = <Skeleton className='size-full rounded-lg' />

  let authContent = (
    <Button
      size='sm'
      className='bg-foreground text-background [a]:hover:bg-foreground/85 h-11 rounded-full border-y-[5px] px-4 text-sm font-medium max-[375px]:px-3'
      render={<Link to='/sign-in' />}
    >
      {t('Sign in')}
    </Button>
  )
  if (isAuthenticated) authContent = <ProfileDropdown />
  if (loading) authContent = <Skeleton className='h-8 w-20 rounded-lg' />

  useEffect(() => {
    const onScroll = () => setScrolled(window.scrollY > 20)
    onScroll()
    window.addEventListener('scroll', onScroll, { passive: true })
    return () => window.removeEventListener('scroll', onScroll)
  }, [])

  useEffect(() => {
    if (!authPromptTarget) return

    const intervalId = window.setInterval(() => {
      setAuthPromptSecondsLeft((seconds) => Math.max(seconds - 1, 0))
    }, 1000)

    const timeoutId = window.setTimeout(() => {
      const redirect = authPromptTarget.href
      setAuthPromptTarget(null)
      navigate({ to: '/sign-in', search: { redirect } })
    }, AUTH_PROMPT_SECONDS * 1000)

    return () => {
      window.clearInterval(intervalId)
      window.clearTimeout(timeoutId)
    }
  }, [authPromptTarget, navigate])

  const closeAuthPrompt = useCallback(() => {
    setAuthPromptTarget(null)
    setAuthPromptSecondsLeft(AUTH_PROMPT_SECONDS)
  }, [])

  const navigateToSignIn = useCallback(() => {
    const redirect = authPromptTarget?.href || '/'
    setAuthPromptTarget(null)
    navigate({ to: '/sign-in', search: { redirect } })
  }, [authPromptTarget?.href, navigate])

  const handleNavLinkClick = useCallback(
    (
      event: React.MouseEvent<HTMLAnchorElement>,
      link: TopNavLink,
      closeMobile = false
    ) => {
      if (link.disabled) {
        event.preventDefault()
        return
      }

      if (link.requiresAuth) {
        event.preventDefault()
        if (closeMobile) {
          setMobileOpen(false)
        }
        setAuthPromptSecondsLeft(AUTH_PROMPT_SECONDS)
        setAuthPromptTarget({
          title: t(link.title),
          href: link.href,
        })
        return
      }

      if (closeMobile) {
        setMobileOpen(false)
      }
    },
    [t]
  )

  return (
    <>
      <header className='pointer-events-none fixed top-[env(safe-area-inset-top,0px)] right-[env(safe-area-inset-right,0px)] left-[env(safe-area-inset-left,0px)] z-50'>
        <div
          className={cn(
            'pointer-events-auto border-b transition-colors motion-reduce:transition-none',
            scrolled
              ? 'border-border/60 bg-background/90 backdrop-blur-xl'
              : 'border-border/40 bg-background',
            !scrolled && props.className
          )}
        >
          <nav
            data-home={pathname === '/' || undefined}
            className='public-navigation flex h-14 items-center justify-between gap-2 pr-2 pl-4 lg:h-11 lg:px-4'
          >
            {/* Logo */}
            <div className='@container/system-brand flex min-w-0 flex-1 items-center gap-1 xl:w-[calc(var(--nav-start)-1.5rem)] xl:flex-none'>
              <Link
                to={homeUrl}
                className='group flex min-h-11 min-w-0 items-center gap-2'
              >
                <div className='flex size-7 shrink-0 items-center justify-center transition-all duration-300 motion-safe:group-hover:scale-105 motion-reduce:transition-none'>
                  {logoContent}
                </div>
                <span
                  className={cn(
                    'max-w-48 truncate text-lg font-bold tracking-tight @max-[6.5rem]/system-brand:hidden',
                    displaySiteName === t('Starlace AI') && 'starlace-brand'
                  )}
                  title={displaySiteName}
                >
                  {loading ? (
                    <Skeleton className='h-4 w-16' />
                  ) : (
                    displaySiteName
                  )}
                </span>
              </Link>
              <SystemUpdateAction presentation='version' />
            </div>

            {/* Desktop nav */}
            <div className='hidden min-w-0 flex-1 items-center gap-0.5 xl:flex [&_button]:min-h-11 [&_button]:min-w-11'>
              {links.map((link) => (
                <NavLinkItem
                  key={link.href}
                  section
                  link={{
                    ...link,
                    title: t(link.title),
                    isActive: pathname === link.href,
                  }}
                  onClick={(event) => handleNavLinkClick(event, link)}
                />
              ))}

              <div className='flex-1' />
              {pathname === '/' &&
                links.some(
                  (link) =>
                    link.href === '/pricing' &&
                    !link.requiresAuth &&
                    !link.disabled
                ) && (
                  <Button
                    variant='ghost'
                    size='icon'
                    className='max-[90rem]:hidden'
                    aria-label={t('Search models')}
                    render={<Link to='/pricing' />}
                  >
                    <SearchIcon />
                  </Button>
                )}
              {(showLanguageSwitcher ||
                showThemeSwitch ||
                showNotifications) && (
                <div className='bg-border/40 mx-2 h-4 w-px' />
              )}

              <RouteSwitcher />
              {showLanguageSwitcher && <LanguageSwitcher />}
              {showThemeSwitch && <ThemeSwitch />}
              {showNotifications && (
                <NotificationPopover
                  open={notifications.popoverOpen}
                  onOpenChange={notifications.setPopoverOpen}
                  unreadCount={notifications.unreadCount}
                  activeTab={notifications.activeTab}
                  onTabChange={notifications.setActiveTab}
                  notice={notifications.notice}
                  announcements={notifications.announcements}
                  loading={notifications.loading}
                />
              )}

              {showAuthButtons && (
                <>
                  <div className='bg-border/40 mx-1 h-4 w-px' />
                  {authContent}
                </>
              )}
            </div>

            <div className='flex shrink-0 items-center gap-1 xl:hidden [&_button]:min-h-11 [&_button]:min-w-11'>
              <RouteSwitcher />
              {showThemeSwitch && (
                <div className='max-sm:hidden'>
                  <ThemeSwitch />
                </div>
              )}
              {showAuthButtons && authContent}
              <Sheet open={mobileOpen} onOpenChange={setMobileOpen}>
                <SheetTrigger
                  render={
                    <Button
                      variant='ghost'
                      size='icon'
                      aria-label={t('Toggle navigation menu')}
                    />
                  }
                >
                  <Menu className='size-5' aria-hidden />
                </SheetTrigger>
                <PublicMenuContent title={displaySiteName} logo={logoContent}>
                  <nav className='grid gap-1 landscape:grid-cols-2 landscape:gap-x-4'>
                    {links.map((link) => (
                      <NavLinkItem
                        key={link.href}
                        link={{ ...link, title: t(link.title) }}
                        onClick={(event) =>
                          handleNavLinkClick(event, link, true)
                        }
                        className={cn(
                          'hover:bg-muted flex min-h-11 items-center rounded-xl px-3 text-base font-medium wrap-anywhere',
                          pathname === link.href && 'bg-muted text-foreground'
                        )}
                      />
                    ))}
                  </nav>
                  <div className='mt-2 flex items-center gap-2 border-t pt-3 [&_button]:size-11'>
                    {showLanguageSwitcher && <LanguageSwitcher />}
                    {showThemeSwitch && (
                      <div className='sm:hidden'>
                        <ThemeSwitch />
                      </div>
                    )}
                    {showAuthButtons && (
                      <Link
                        to={isAuthenticated ? '/dashboard' : '/sign-in'}
                        onClick={() => setMobileOpen(false)}
                        className='bg-foreground text-background inline-flex min-h-11 flex-1 items-center justify-center rounded-full px-3 text-center font-medium'
                      >
                        {isAuthenticated ? t('Go to Dashboard') : t('Sign in')}
                      </Link>
                    )}
                  </div>
                </PublicMenuContent>
              </Sheet>
            </div>
          </nav>
        </div>
      </header>

      <Dialog
        open={!!authPromptTarget}
        onOpenChange={(open) => {
          if (!open) {
            closeAuthPrompt()
          }
        }}
        title={t('Sign in required')}
        description={t('Please sign in to view {{module}}.', {
          module: authPromptTarget?.title || '',
        })}
        contentClassName='sm:max-w-md'
        contentHeight='auto'
        footer={
          <>
            <Button variant='outline' onClick={closeAuthPrompt}>
              {t('Cancel')}
            </Button>
            <Button onClick={navigateToSignIn}>{t('Sign in now')}</Button>
          </>
        }
      >
        <div className='bg-muted/40 text-muted-foreground rounded-lg px-3 py-2 text-sm'>
          {t('Redirecting to sign in in {{seconds}} seconds.', {
            seconds: authPromptSecondsLeft,
          })}
        </div>
      </Dialog>
    </>
  )
}
