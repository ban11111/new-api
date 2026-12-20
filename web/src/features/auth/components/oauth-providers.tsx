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
import MicrosoftIcon from '@lobehub/icons/es/Microsoft/components/Color.js'
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { FcGoogle } from 'react-icons/fc'

import {
  IconDiscord,
  IconGithub,
  IconLinuxDo,
  IconTelegram,
  IconWeChat,
} from '@/assets/brand-icons'
import { Button } from '@/components/ui/button'
import { cn } from '@/lib/utils'

import { useOAuthLogin } from '../hooks/use-oauth-login'
import {
  hostedProviderNames,
  isHostedProvider,
  type HostedProvider,
} from '../lib/oauth'
import type { SystemStatus } from '../types'

type OAuthProvidersProps = {
  status: SystemStatus | null
  disabled?: boolean
  className?: string
  beforeLogin?: () => boolean
  onWeChatLogin?: () => void
  isWeChatLoading?: boolean
  redirectTo?: string
}

type ProviderButton = {
  key: string
  label: string
  onClick: () => void
  icon?: ReactNode
  disabled?: boolean
}

export function OAuthProviders({
  status,
  disabled = false,
  className,
  beforeLogin,
  onWeChatLogin,
  isWeChatLoading = false,
  redirectTo,
}: OAuthProvidersProps) {
  const { t } = useTranslation()
  const {
    isLoading,
    githubButtonText,
    githubButtonDisabled,
    handleGitHubLogin,
    handleHostedLogin,
    handleDiscordLogin,
    handleOIDCLogin,
    handleLinuxDOLogin,
    handleTelegramLogin,
    handleCustomOAuthLogin,
  } = useOAuthLogin(status, redirectTo)

  const providerButtons: ProviderButton[] = []

  function startLogin(login: () => void) {
    if (beforeLogin && !beforeLogin()) return
    login()
  }

  if (status?.wechat_login && onWeChatLogin) {
    providerButtons.push({
      key: 'wechat',
      label: t('Continue with WeChat'),
      onClick: onWeChatLogin,
      icon: <IconWeChat className='h-4 w-4' />,
      disabled: isWeChatLoading,
    })
  }

  if (status?.github_oauth) {
    providerButtons.push({
      key: 'github',
      label: githubButtonText || t('Continue with GitHub'),
      onClick: handleGitHubLogin,
      icon: <IconGithub aria-hidden className='h-4 w-4' />,
      disabled: githubButtonDisabled,
    })
  }

  if (status?.discord_oauth) {
    providerButtons.push({
      key: 'discord',
      label: t('Continue with Discord'),
      onClick: handleDiscordLogin,
      icon: <IconDiscord className='h-4 w-4' />,
    })
  }

  if (status?.oidc_enabled) {
    const oidcDisplayName = status.oidc_display_name?.trim() || 'OIDC'
    providerButtons.push({
      key: 'oidc',
      label: t('Continue with {{name}}', {
        name: oidcDisplayName,
      }),
      icon: status.email_auth_enabled ? (
        <FcGoogle aria-hidden className='size-[18px]' />
      ) : undefined,
      onClick: handleOIDCLogin,
    })
  }

  if (status?.email_auth_enabled && status.microsoft_oauth) {
    providerButtons.push({
      key: 'microsoft',
      label: t('Sign in with {{provider}}', { provider: 'Microsoft' }),
      icon: <MicrosoftIcon aria-hidden className='size-4' />,
      onClick: () => handleHostedLogin('microsoft'),
    })
  }

  if (status?.email_auth_enabled && status.telegram_login_oauth) {
    providerButtons.push({
      key: 'telegram-login',
      label: t('Sign in with {{provider}}', { provider: 'Telegram' }),
      icon: (
        <IconTelegram
          aria-hidden
          className='size-[18px] text-sky-600 dark:text-sky-400'
        />
      ),
      onClick: () => handleHostedLogin('telegram-login'),
    })
  }

  if (status?.linuxdo_oauth) {
    providerButtons.push({
      key: 'linuxdo',
      label: t('Continue with LinuxDO'),
      onClick: handleLinuxDOLogin,
      icon: <IconLinuxDo className='h-4 w-4' />,
    })
  }

  if (status?.telegram_oauth) {
    providerButtons.push({
      key: 'telegram',
      label: t('Continue with Telegram'),
      onClick: handleTelegramLogin,
      icon: <IconTelegram data-icon='inline-start' />,
    })
  }

  // Custom OAuth providers
  const customProviders = status?.custom_oauth_providers
  if (customProviders && customProviders.length > 0) {
    for (const provider of customProviders) {
      providerButtons.push({
        key: `custom-${provider.slug}`,
        label: t('Continue with {{name}}', { name: provider.name }),
        onClick: () => handleCustomOAuthLogin(provider),
      })
    }
  }

  if (providerButtons.length === 0) return null

  if (
    status?.email_auth_enabled &&
    providerButtons.every((b): b is ProviderButton & { key: HostedProvider } =>
      isHostedProvider(b.key)
    )
  ) {
    const compact = providerButtons.length >= 3
    const fourProviders = providerButtons.length === 4
    return (
      <div
        role='group'
        aria-label={t('Quick sign-in')}
        className={cn('@container', className)}
      >
        {compact && (
          <div className='mb-1.5 text-sm font-medium'>{t('Quick sign-in')}</div>
        )}
        <div
          className={cn(
            'flex flex-wrap gap-2',
            compact && 'gap-1.5',
            fourProviders && 'gap-1'
          )}
        >
          {providerButtons.map((button) => {
            const provider = hostedProviderNames[button.key]
            const label = t('Sign in with {{provider}}', { provider })
            return (
              <Button
                key={button.key}
                type='button'
                variant='outline'
                aria-label={label}
                disabled={disabled || isLoading || button.disabled}
                onClick={() => startLogin(button.onClick)}
                className={cn(
                  'h-auto min-h-11 min-w-0 grow basis-auto gap-2.5 rounded-xl px-3 py-2 whitespace-normal',
                  compact && 'min-w-fit basis-0 flex-col gap-1 px-1 py-1.5',
                  compact &&
                    !fourProviders &&
                    '@min-[22rem]:flex-row @min-[22rem]:gap-2',
                  fourProviders &&
                    'px-0.5 @min-[26rem]:flex-row @min-[26rem]:gap-1.5'
                )}
              >
                {button.icon}
                {compact ? provider : label}
              </Button>
            )
          })}
        </div>
      </div>
    )
  }
  return (
    <div className={cn('space-y-3', className)}>
      <div className='relative'>
        <div className='absolute inset-0 flex items-center'>
          <span className='w-full border-t' />
        </div>
        <div className='relative flex justify-center text-xs uppercase'>
          <span className='bg-background text-muted-foreground px-2'>
            {t('Or continue with')}
          </span>
        </div>
      </div>

      <div className='flex flex-col gap-2'>
        {providerButtons.map(
          ({ key, label, onClick, icon, disabled: extraDisabled }) => (
            <Button
              key={key}
              variant='outline'
              type='button'
              disabled={disabled || isLoading || extraDisabled}
              onClick={() => startLogin(onClick)}
              className='h-11 w-full justify-center gap-2 rounded-lg'
            >
              {icon}
              {label}
            </Button>
          )
        )}
      </div>
    </div>
  )
}
