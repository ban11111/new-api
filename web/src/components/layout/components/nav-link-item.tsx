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
  BookOpen,
  Boxes,
  ChartColumn,
  House,
  Info,
  PanelsTopLeft,
  type LucideIcon,
} from 'lucide-react'
import { motion, useReducedMotion } from 'motion/react'
import type { MouseEventHandler } from 'react'

import { cn } from '@/lib/utils'

import type { TopNavLink } from '../types'

const sectionIcons: Record<string, LucideIcon> = {
  '/': House,
  '/dashboard': PanelsTopLeft,
  '/pricing': Boxes,
  '/rankings': ChartColumn,
  '/docs': BookOpen,
  '/about': Info,
}

function SectionLabel({ link }: { link: TopNavLink }) {
  const Icon = sectionIcons[link.href]
  const reduced = useReducedMotion()
  return (
    <>
      {Icon && <Icon aria-hidden size={16} />}
      <span data-title={link.title}>{link.title}</span>
      {link.isActive && (
        <motion.i
          aria-hidden
          layoutId={reduced ? undefined : 'top-section-indicator'}
          transition={{ duration: reduced ? 0 : 0.26, ease: 'easeOut' }}
        />
      )}
    </>
  )
}

interface NavLinkItemProps {
  link: TopNavLink
  section?: boolean
  onClick?: MouseEventHandler<HTMLAnchorElement>
  className?: string
}

/**
 * Renders a single navigation link (internal or external)
 * Handles routing and proper link attributes
 */
export function NavLinkItem({
  link,
  className,
  onClick,
  section,
}: NavLinkItemProps) {
  const linkClassName = cn(
    'text-muted-foreground hover:text-foreground transition-colors',
    section && 'top-section',
    link.disabled && 'pointer-events-none opacity-50',
    className
  )

  if (link.external) {
    return (
      <a
        href={link.href}
        title={link.title}
        tabIndex={link.disabled ? -1 : undefined}
        onClick={onClick}
        target='_blank'
        rel='noopener noreferrer'
        className={linkClassName}
        aria-disabled={link.disabled}
      >
        {link.title}
      </a>
    )
  }

  return (
    <Link
      title={link.title}
      onClick={onClick}
      aria-current={section && link.isActive ? 'location' : undefined}
      to={link.href}
      className={linkClassName}
      disabled={link.disabled}
    >
      {section ? <SectionLabel link={link} /> : <span>{link.title}</span>}
    </Link>
  )
}

interface NavLinkListProps {
  links: TopNavLink[]
  className?: string
  itemClassName?: string
}

/**
 * Renders a list of navigation links
 * Used in both desktop and mobile navigation
 */
export function NavLinkList({
  links,
  className,
  itemClassName,
}: NavLinkListProps) {
  return (
    <>
      {links.map((link) => (
        <NavLinkItem
          key={link.href}
          link={link}
          className={cn(className, itemClassName)}
        />
      ))}
    </>
  )
}
