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
  BarChartIcon,
  CodeSquareIcon,
  GraduationCapIcon,
  MessageSquarePlusIcon,
  NotepadTextIcon,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'

type PlaygroundEmptyStateProps = {
  onSelectPrompt: (prompt: string) => void
}

const starterPrompts = [
  { icon: BarChartIcon, text: 'Analyze data' },
  { icon: NotepadTextIcon, text: 'Summarize text' },
  { icon: CodeSquareIcon, text: 'Code' },
  { icon: GraduationCapIcon, text: 'Get advice' },
]

export function PlaygroundEmptyState({
  onSelectPrompt,
}: PlaygroundEmptyStateProps) {
  const { t } = useTranslation()

  return (
    <div className='flex min-h-[min(520px,calc(100svh-18rem))] items-center justify-center px-1 py-8 md:py-12 [@media(max-height:760px)]:min-h-0 [@media(max-height:760px)]:py-0'>
      <div className='grid w-full max-w-2xl gap-5 text-center [@media(max-height:620px)]:gap-1.5! [@media(max-height:760px)]:gap-3'>
        <div className='bg-muted/50 text-muted-foreground mx-auto flex size-11 items-center justify-center rounded-xl border [@media(max-height:760px)]:hidden'>
          <MessageSquarePlusIcon className='size-5' aria-hidden='true' />
        </div>

        <div className='grid gap-2 [@media(max-height:620px)]:gap-1'>
          <h2 className='text-xl font-semibold tracking-tight text-balance md:text-2xl'>
            {t('Model test')}
          </h2>
          <p className='text-muted-foreground mx-auto max-w-lg text-sm leading-5 text-balance sm:max-w-xl'>
            {t(
              'Use this page for quick tests. For best results on complex tasks, use a desktop agent.'
            )}
          </p>
        </div>

        <div className='grid gap-2 sm:grid-cols-2 [@media(max-height:500px)_and_(min-width:640px)]:grid-cols-4! [@media(max-height:620px)]:gap-1 [@media(max-height:760px)]:grid-cols-2'>
          {starterPrompts.map(({ icon: Icon, text }) => {
            const prompt = t(text)

            return (
              <Button
                className='h-auto min-h-11 justify-start gap-2 px-3 py-2.5 text-left whitespace-normal [@media(max-height:500px)]:justify-center [@media(max-height:500px)]:px-1 [@media(max-height:500px)]:text-center [@media(max-height:620px)]:py-1.5 [@media(max-width:360px)]:px-2'
                key={text}
                onClick={() => onSelectPrompt(prompt)}
                variant='outline'
              >
                <Icon className='text-muted-foreground size-4 [@media(max-height:500px)]:hidden [@media(max-width:360px)]:hidden' />
                <span>{prompt}</span>
              </Button>
            )
          })}
        </div>
      </div>
    </div>
  )
}
