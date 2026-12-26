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
import { ImageIcon, ZoomIn } from 'lucide-react'
import { useLayoutEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { Button } from '@/components/ui/button'
import { cn } from '@/lib/utils'

import {
  getScreenshots,
  type Mark,
  type Screenshot,
  type ScreenshotId,
} from './screenshot-marks'

type ScreenshotProps = {
  image: ScreenshotId
  text: string
  endpoint?: string
  model?: string
}

function FieldValue(props: {
  kind: NonNullable<Mark[5]>
  light: boolean
  numbered: boolean
  compact: boolean
  endpoint?: string
  model?: string
}) {
  const { kind, endpoint, model } = props
  const code = kind === 'quoted' || kind === 'model' || kind === 'json'
  const value = (kind === 'model' ? model : endpoint) ?? '…'
  return (
    <span
      className={cn(
        'absolute inset-0 flex flex-col justify-center overflow-hidden rounded-[2px] px-[0.5cqw] text-left font-mono text-[2cqw] leading-tight whitespace-nowrap [container-type:size]',
        code
          ? 'bg-[#16191f] text-violet-200'
          : 'bg-white text-slate-900 text-[1.6cqw]',
        code && props.numbered && 'pr-6',
        kind === 'json' && props.light && 'bg-white text-rose-900',
        props.compact && 'text-[1.35cqw]'
      )}
    >
      <span className='truncate text-[min(1em,60cqh)]'>
        {code ? JSON.stringify(value) : value}
        {kind === 'json' && value && ','}
      </span>
      {(kind === 'chat' || kind === 'messages') && endpoint && (
        <span className='truncate text-[min(0.7em,35cqh)] text-slate-600'>
          {endpoint}
          {kind === 'chat' ? '/v1/chat/completions' : '/v1/messages'}
        </span>
      )}
    </span>
  )
}

export function ScreenshotImage(props: ScreenshotProps) {
  const { t } = useTranslation()
  const { width, height, marks }: Screenshot = getScreenshots(t)[props.image]
  const [selected, setSelected] = useState<number | null>(null)
  const [failed, setFailed] = useState(false)
  const viewport = useRef<HTMLDivElement>(null)
  const focus = selected === null ? undefined : marks[selected]
  let zoomHint = t('Select a step to zoom in or out. Model names are examples.')
  if (props.image === 'create-key') {
    zoomHint = t(
      'Select a step to zoom in or out. Set your own quota and expiry.'
    )
  } else if (
    props.image === 'codex-terminal' ||
    props.image === 'claude-routing' ||
    (props.image.startsWith('kelivo-') &&
      !['kelivo-models', 'kelivo-test'].includes(props.image))
  ) {
    zoomHint = t('Select a step to zoom in or out.')
  }
  const showAddress = marks.some((mark) => mark[5] && mark[5] !== 'model')
  const [, left = 0, top = 0, boxWidth = 0, boxHeight = 0] = focus ?? []

  // Keep the complete highlight in view, including its two-pixel outline.
  // Container units follow the actual preview, including after rotation.
  const maxHeight =
    height > width ? 'min(42dvh, max(14rem, 100dvh - 31rem))' : '48dvh'
  let zoomWidth = '100%'
  if (focus) {
    const preferred =
      boxWidth > 50 || props.image === 'codex-terminal' ? 43 : 68
    const fitWidth = `calc((100cqw - 8px) * ${100 / boxWidth})`
    const fitHeight = `calc((100cqh - 8px) * ${(100 * width) / (boxHeight * height)})`
    zoomWidth = `min(max(150%, ${preferred}rem), ${fitWidth}, ${fitHeight})`
  }

  useLayoutEffect(() => {
    const view = viewport.current
    if (!view) return
    if (selected === null) {
      view.scrollLeft = view.scrollTop = 0
      return
    }
    const center = () => {
      view.scrollLeft =
        (view.scrollWidth * (left + boxWidth / 2)) / 100 - view.clientWidth / 2
      view.scrollTop =
        (view.scrollHeight * (top + boxHeight / 2)) / 100 -
        view.clientHeight / 2
    }
    center()
    const observer = new ResizeObserver(center)
    observer.observe(view)
    return () => observer.disconnect()
  }, [left, top, boxWidth, boxHeight, selected])

  return (
    <figure className='grid min-w-0 grid-cols-1 content-start gap-2 sm:[@media(max-height:540px)]:grid-cols-2'>
      {showAddress && props.endpoint && (
        <div className='flex items-center gap-2 rounded-lg border bg-indigo-500/5 pr-1 pl-3'>
          <code className='min-w-0 flex-1 py-2 text-sm wrap-anywhere select-text'>
            {props.endpoint}
          </code>
          <CopyButton
            className='size-11'
            value={props.endpoint}
            aria-label={t('Copy URL')}
          />
        </div>
      )}
      {failed ? (
        <ErrorState
          className='min-h-36 p-2'
          title={t('Failed to load image')}
          onRetry={() => {
            setFailed(false)
            setSelected(null)
          }}
        />
      ) : (
        <>
          <p className='text-muted-foreground flex items-center gap-1.5 text-sm'>
            <ZoomIn className='size-4 shrink-0' aria-hidden />
            {zoomHint}
          </p>
          <div
            className='flex flex-wrap items-center gap-1.5'
            role='group'
            aria-label={t('Zoom')}
          >
            {marks.map(([label], i) => (
              <Button
                key={label}
                aria-label={`${i + 1} ${label}`}
                variant={selected === i ? 'default' : 'outline'}
                className='h-auto min-h-10 max-w-full gap-1.5 whitespace-normal aria-pressed:bg-indigo-700 aria-pressed:text-white'
                aria-pressed={selected === i}
                onClick={() => setSelected(selected === i ? null : i)}
              >
                <span className='grid size-5 shrink-0 place-items-center rounded-full bg-rose-600 text-xs font-semibold text-white'>
                  {i + 1}
                </span>
                {label}
              </Button>
            ))}
          </div>
          <div className='bg-muted/50 min-w-0 self-center rounded-lg border p-1 sm:[@media(max-height:540px)]:col-start-2 sm:[@media(max-height:540px)]:row-span-3 sm:[@media(max-height:540px)]:row-start-1'>
            <div
              ref={viewport}
              className='[container-type:size] mx-auto flex w-full overflow-auto overscroll-contain rounded-md'
              style={{
                aspectRatio: width / height,
                maxHeight,
                maxWidth: focus
                  ? undefined
                  : `calc(${maxHeight} * ${width / height})`,
              }}
              tabIndex={focus ? 0 : undefined}
              role='region'
              aria-label={t('View screenshot')}
            >
              <div
                className='[container-type:inline-size] relative m-auto shrink-0'
                style={{ width: zoomWidth }}
              >
                <img
                  alt={props.text}
                  className='block h-auto w-full'
                  width={width}
                  height={height}
                  src={`/guide-images/${props.image}.jpg`}
                  onError={() => setFailed(true)}
                />
                {marks.map(([label, x, y, boxWidth, boxHeight, kind], i) => (
                  <div
                    key={label}
                    aria-hidden
                    className={cn(
                      'pointer-events-none absolute rounded-[3px]',
                      (!focus || selected === i) &&
                        'ring-2 ring-rose-600 outline outline-white'
                    )}
                    style={{
                      left: `${x}%`,
                      top: `${y}%`,
                      width: `${boxWidth}%`,
                      height: `${boxHeight}%`,
                    }}
                  >
                    {kind && (
                      <FieldValue
                        kind={kind}
                        numbered={!focus}
                        light={props.image === 'agy-config'}
                        compact={boxWidth < 50}
                        endpoint={props.endpoint}
                        model={props.model}
                      />
                    )}
                    {!focus && (
                      <span
                        className={cn(
                          'absolute top-1/2 grid size-5 -translate-y-1/2 place-items-center rounded-full bg-rose-600 text-xs font-bold text-white ring-1 ring-white',
                          'right-full mr-0.5',
                          (x < 8 ||
                            kind === 'quoted' ||
                            kind === 'model' ||
                            kind === 'json') &&
                            'right-0',
                          (x < 8 || (kind === 'url' && boxWidth < 22)) &&
                            x + boxWidth < 90 &&
                            'right-auto left-full ml-0.5',
                          props.image === 'kelivo-chat' &&
                            'top-auto bottom-full left-1/2 mb-1 ml-0 -translate-x-1/2 translate-y-0'
                        )}
                      >
                        {i + 1}
                      </span>
                    )}
                  </div>
                ))}
              </div>
            </div>
          </div>
        </>
      )}
    </figure>
  )
}

export function GuideScreenshot(props: ScreenshotProps & { title: string }) {
  const { t } = useTranslation()
  return (
    <Dialog
      title={props.title}
      description={props.text}
      contentClassName='max-h-[calc(100dvh-2rem-env(safe-area-inset-top,0px)-env(safe-area-inset-bottom,0px))] max-w-[calc(100%-2rem-env(safe-area-inset-left,0px)-env(safe-area-inset-right,0px))] gap-2 sm:[@media(max-height:540px)]:p-3 sm:max-w-[min(56rem,calc(100%-2rem-env(safe-area-inset-left,0px)-env(safe-area-inset-right,0px)))]'
      headerClassName='gap-1 pr-7'
      descriptionClassName='wrap-anywhere'
      trigger={
        <Button
          variant='link'
          className='h-auto min-h-9 gap-1 px-1 text-indigo-700 dark:text-indigo-300'
        >
          <ImageIcon aria-hidden />
          {t('View screenshot')}
        </Button>
      }
    >
      <ScreenshotImage {...props} />
    </Dialog>
  )
}
