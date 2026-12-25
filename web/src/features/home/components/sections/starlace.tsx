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
  Antigravity,
  CherryStudio,
  Claude,
  ClaudeCode,
  Codex,
  DeepSeek,
  Gemini,
  GithubCopilot,
  OpenAI,
  Zhipu,
} from '@lobehub/icons'
import { Link } from '@tanstack/react-router'
import { KeyRound, BookOpen, ChevronRight } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import workBuddyIcon from '@/assets/brand-icons/workbuddy.svg'
import { mobileIcons } from '@/features/keys/lib/mobile-import'
import { useSystemConfig } from '@/hooks/use-system-config'

import { ElectricWeave } from './electric-weave'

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
  { name: 'GLM', search: 'glm', icon: Zhipu.Color },
]

const codexApp = { name: 'Codex App', guide: 'codex-app', icon: Codex.Color }
const cliGuides = [
  { name: 'Codex CLI', guide: 'codex', icon: Codex.Color },
  { name: 'Claude Code', guide: 'claude-code', icon: ClaudeCode.Color },
]
const otherGuides = [
  { name: 'Kelivo', guide: 'kelivo', icon: mobileIcons.kelivo },
  { name: 'Chatbox', guide: 'chatbox', icon: mobileIcons.chatbox },
  { name: 'RikkaHub', guide: 'rikkahub', icon: mobileIcons.rikkahub },
  { name: 'GitHub Copilot', guide: 'copilot', icon: GithubCopilot },
  { name: 'Cherry Studio', guide: 'cherry-studio', icon: CherryStudio.Color },
]

// The two themes share the same composition. Keep the glints in the artwork's
// coordinate space so they stay on the woven strands when the sides are cropped.
export function Starfield() {
  return (
    <div className='starlace-panorama' aria-hidden='true'>
      <div className='starlace-star'>
        <svg viewBox='0 0 1944 809' preserveAspectRatio='none' fill='none'>
          <path
            pathLength='1'
            d='M1950 20 C1760 88 1700 227 1544 230 S1394 278 1354 342 S1150 352 949 369'
          />
          <path
            pathLength='1'
            d='M1430 0 C1404 232 1261 242 1305 348 C1345 416 1514 337 1482 457 S1385 535 1368 806'
          />
          <path
            pathLength='1'
            d='M1368 796 C1368 621 1486 555 1462 463 C1440 386 1308 435 1283 532 C1140 601 1040 776 807 670 S320 827 -45 755'
          />
        </svg>
      </div>
    </div>
  )
}

export function GuideLinks(props: {
  isAuthenticated: boolean
  compact?: boolean
}) {
  const { t } = useTranslation()
  const guides = props.compact
    ? otherGuides
    : [codexApp, ...cliGuides, ...otherGuides]
  const linkClass = props.compact
    ? 'hover:bg-muted flex min-h-12 items-center gap-3 rounded-xl px-2 py-2 font-medium'
    : undefined
  return (
    <>
      {props.compact && (
        <div
          className='col-span-full mb-1 grid grid-cols-2 gap-2 border-b pb-3'
          role='group'
          aria-label={t('Recommended')}
        >
          {[
            { ...codexApp, name: `Codex · ${t('Desktop app')}` },
            {
              name: `Claude · ${t('Desktop app')}`,
              guide: 'claude-desktop',
              icon: Claude.Color,
            },
            {
              name: 'Antigravity',
              guide: 'antigravity',
              icon: Antigravity.Color,
            },
            { name: 'WorkBuddy', guide: 'workbuddy', icon: workBuddyIcon },
          ].map(({ name, guide, icon: Icon }) => (
            <Link
              key={guide}
              to='/docs'
              search={{ guide }}
              className='flex min-h-12 items-center gap-2 rounded-xl border border-blue-500/15 bg-blue-500/5 px-2 py-2 text-sm font-semibold hover:bg-blue-500/10 sm:gap-3 sm:px-3'
            >
              {typeof Icon === 'string' ? (
                <img
                  src={Icon}
                  alt=''
                  className='size-5 shrink-0 rounded object-contain'
                />
              ) : (
                <Icon size={20} aria-hidden className='shrink-0' />
              )}
              <span className='min-w-0 text-balance wrap-anywhere'>{name}</span>
            </Link>
          ))}
        </div>
      )}
      {guides.map(({ name, guide, icon: Icon }) => (
        <Link key={guide} to='/docs' search={{ guide }} className={linkClass}>
          {typeof Icon === 'string' ? (
            <img
              src={Icon}
              alt=''
              className={props.compact ? 'size-5 rounded' : 'size-8 rounded-lg'}
            />
          ) : (
            <Icon size={props.compact ? 20 : 34} aria-hidden />
          )}
          <span>{name}</span>
          {!props.compact && (
            <ChevronRight
              className='ml-auto size-4 opacity-50 md:hidden'
              aria-hidden
            />
          )}
        </Link>
      ))}
      <div className={props.compact ? 'contents' : 'starlace-guide-actions'}>
        <Link
          className={linkClass}
          to={props.isAuthenticated ? '/keys' : '/docs'}
          search={props.isAuthenticated ? {} : { guide: 'keys' }}
        >
          <KeyRound className='size-5' aria-hidden />
          {t('API Keys')}
        </Link>
        <Link to='/docs' className={linkClass}>
          <BookOpen className='size-5' aria-hidden />
          {t('Docs')}
        </Link>
      </div>
    </>
  )
}

export function ToolConnections(props: {
  pricing: boolean
  docs: boolean
  isAuthenticated: boolean
}) {
  const { t } = useTranslation()
  const { logo } = useSystemConfig()
  const [active, setActive] = useState<number | null>(null)
  return (
    <div className='starlace-connections'>
      {props.pricing && (
        <nav aria-label={t('Models & pricing')} className='starlace-models'>
          {models.map(({ name, search, icon: Icon, text: Wordmark }, index) => (
            <Link
              key={name}
              to='/pricing'
              search={{ search }}
              aria-label={name}
              title={name}
              onPointerEnter={() => setActive(index)}
              onPointerLeave={() => setActive(null)}
              onFocus={() => setActive(index)}
              onBlur={() => setActive(null)}
            >
              <Icon size='1.4em' aria-hidden />
              {Wordmark ? (
                <Wordmark className='hidden md:block' size='1em' aria-hidden />
              ) : (
                <span className='hidden font-semibold md:block'>{name}</span>
              )}
            </Link>
          ))}
        </nav>
      )}
      {props.docs && (
        <section className='starlace-guides'>
          {props.pricing && <ElectricWeave active={active} />}
          <div className='starlace-node'>
            <img
              className='starlace-core'
              src={logo}
              width='76'
              height='76'
              alt=''
            />
            <h2>{t('Connect your tools')}</h2>
          </div>
          <nav aria-label={t('Connection guides')} className='starlace-clients'>
            <GuideLinks isAuthenticated={props.isAuthenticated} />
          </nav>
        </section>
      )}
    </div>
  )
}
