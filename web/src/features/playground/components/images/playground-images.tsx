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
  Download,
  ImagePlus,
  Images,
  LoaderCircle,
  Plus,
  Trash2,
  ZoomIn,
} from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Textarea } from '@/components/ui/textarea'
import { useMediaQuery } from '@/hooks/use-media-query'
import {
  getServerErrorStatus,
  getServerErrorMessage,
} from '@/lib/server-error-message'
import { cn } from '@/lib/utils'
import { useAuthStore } from '@/stores/auth-store'

import {
  IMAGE_ACCEPT,
  prepareAttachment,
} from '../../lib/input/input-tool-utils'
import {
  imageHistory,
  imageChanges,
  readImage,
  type LocalImage,
} from '../../lib/storage/images'
import { requestImage } from '../../lib/streaming/image-response'
import type { ImageProgress } from '../../types'
import { ImagePlaceholder } from './image-progress'
import { ImageControls, type ImageControlsProps } from './image-settings'

type ImageProps = Pick<ImageControlsProps, 'settings' | 'onSettingsChange'> & {
  model: string
  group: string
  enabled: boolean
  generating?: boolean
}

export function PlaygroundImages(props: ImageProps) {
  const user = useAuthStore((s) => s.auth.user?.id)
  return user ? (
    <ImageWorkspace key={user} user={String(user)} {...props} />
  ) : null
}

function useImageURL(blob?: Blob) {
  const [url, setUrl] = useState('')
  useEffect(() => {
    if (!blob) {
      setUrl('')
      return
    }
    const src = URL.createObjectURL(blob)
    setUrl(src)
    return () => URL.revokeObjectURL(src)
  }, [blob])
  return url
}

function Thumbnail(props: {
  image: LocalImage
  active: boolean
  select: () => void
  disabled: boolean
}) {
  const { t } = useTranslation()
  const url = useImageURL(props.image.blob)
  return (
    <Button
      aria-pressed={props.active}
      disabled={props.disabled}
      onClick={props.select}
      className={cn(
        'size-12 shrink-0 p-0.5',
        props.active && 'ring-primary ring-2'
      )}
      variant='ghost'
    >
      <img
        src={url || undefined}
        alt={t('Edit image')}
        loading='lazy'
        className='size-full rounded-md object-cover'
      />
    </Button>
  )
}

function ImageWorkspace(props: ImageProps & { user: string }) {
  const { t } = useTranslation()
  const compact = useMediaQuery(
    '(max-height: 800px) and (max-width: 639px), (max-height: 510px)'
  )
  const [open, setOpen] = useState(false)
  const [confirm, setConfirm] = useState(false)
  const [images, setImages] = useState<LocalImage[]>([])
  const [selected, setSelected] = useState<LocalImage>()
  const [busy, setBusy] = useState(false)
  const [prompt, setPrompt] = useState('')
  const [progress, setProgress] = useState<ImageProgress>()
  const [error, setError] = useState('')
  const [unsaved, setUnsaved] = useState(false)
  const file = useRef<HTMLInputElement>(null)
  const url = useImageURL(selected?.blob)
  const editing = !!selected
  const label = editing ? t('Describe the changes') : t('Describe the image')
  const submitLabel = editing ? t('Edit image') : t('Generate image')
  const storageError = t(
    'Local storage unavailable. Download your image before leaving.'
  )
  useEffect(() => {
    if (!open) return
    let ignore = false
    imageHistory(props.user)
      .then((rows) => {
        if (!ignore) setImages(rows)
      })
      .catch(() => {
        if (!ignore) setError((prev) => prev || storageError)
      })
    return () => {
      ignore = true
    }
  }, [open, props.user, storageError])

  function select(image?: LocalImage) {
    setUnsaved(false)
    setSelected(image)
    setPrompt('')
    setError('')
  }
  async function save(blob: Blob) {
    const image = {
      user: props.user,
      id: crypto.randomUUID(),
      created: Date.now(),
      blob,
    }
    select(image)
    try {
      const rows = await imageHistory(props.user, image)
      setImages(rows)
      setUnsaved(false)
    } catch {
      setUnsaved(true)
    }
  }
  async function generate() {
    if (busy || props.generating || !props.enabled || !prompt.trim()) return
    setError('')
    setBusy(true)
    const startedAt = Date.now()
    const report = (phase: ImageProgress['phase']) =>
      setProgress({ phase, startedAt, size: props.settings.size })
    report('preparing')
    try {
      const blob = await requestImage(
        {
          model: props.model,
          group: props.group,
          prompt: prompt.trim(),
          ...props.settings,
        },
        selected?.blob,
        report
      )
      const bitmap = await createImageBitmap(blob)
      bitmap.close()
      await save(blob)
    } catch (error) {
      const fallback = t('No image received. Check usage before retrying.')
      setError(
        getServerErrorStatus(error)
          ? getServerErrorMessage(error, fallback)
          : fallback
      )
    } finally {
      setProgress(undefined)
      setBusy(false)
    }
  }
  async function upload(item: File) {
    setBusy(true)
    setError('')
    try {
      const attachment = await prepareAttachment(item)
      if (attachment.kind !== 'image') throw new Error()
      const blob = await (await fetch(attachment.value)).blob()
      await save(blob)
    } catch {
      setError(t('Choose a PNG, JPEG or WebP image up to 10 MiB.'))
    } finally {
      setBusy(false)
    }
  }
  async function remove() {
    if (!selected) return
    setBusy(true)
    setConfirm(false)
    try {
      if (!unsaved) setImages(await imageHistory(props.user, selected.id))
      select()
      setUnsaved(false)
    } catch {
      toast.error(t('Could not delete image'))
    } finally {
      setBusy(false)
    }
  }
  return (
    <>
      <Dialog
        open={open}
        onOpenChange={setOpen}
        trigger={
          <Button variant='ghost' className='h-10 shrink-0 px-2'>
            <Images />
            {t('Images')}
            {busy && <LoaderCircle className='animate-spin' />}
          </Button>
        }
        title={t('Images')}
        description={
          props.enabled
            ? props.model
            : t('Select a GPT model with image support in the chat.')
        }
        contentClassName='gap-2 p-3 sm:max-w-3xl sm:p-5 [@media(max-height:500px)]:p-2'
        bodyClassName='grid gap-2 sm:grid-cols-2 sm:items-center sm:gap-3'
      >
        <div className='min-w-0 space-y-2'>
          {progress && <ImagePlaceholder progress={progress} />}
          {!progress &&
            (selected ? (
              <ImagePreview url={url} />
            ) : (
              <Button
                variant='outline'
                className='bg-muted/30 text-muted-foreground h-[clamp(80px,19dvh,220px)] w-full flex-col border-dashed sm:h-[min(38dvh,280px)] [@media(max-height:500px)]:h-[32dvh]'
                onClick={() => file.current?.click()}
                disabled={busy}
              >
                <ImagePlus className='size-6!' />
                {t('Upload to edit')}
              </Button>
            ))}
          <input
            ref={file}
            hidden
            type='file'
            accept={IMAGE_ACCEPT}
            onChange={(e) => {
              const item = e.target.files?.[0]
              e.target.value = ''
              if (item) void upload(item)
            }}
          />
          {selected && (
            <div className='flex items-center justify-between gap-1'>
              <Button
                variant='outline'
                className='h-10 px-2'
                disabled={busy}
                onClick={() => select()}
              >
                <Plus />
                {t('New image')}
              </Button>
              <Button
                variant='ghost'
                className='size-10'
                disabled={busy}
                aria-label={t('Upload to edit')}
                onClick={() => file.current?.click()}
              >
                <ImagePlus />
              </Button>
              <ImageDownload url={url} selected={selected} />
              <Button
                variant='ghost'
                className='size-10'
                disabled={busy}
                aria-label={t('Delete')}
                onClick={() => setConfirm(true)}
              >
                <Trash2 />
              </Button>
            </div>
          )}
          {images.length > 0 && (
            <div
              className='flex gap-1 overflow-x-auto p-1'
              role='group'
              aria-label={t('Saved images')}
            >
              {images.map((image) => (
                <Thumbnail
                  key={image.id}
                  disabled={busy}
                  image={image}
                  active={image.id === selected?.id}
                  select={() => select(image)}
                />
              ))}
            </div>
          )}
        </div>
        <div className='min-w-0 space-y-2'>
          <Textarea
            aria-label={label}
            placeholder={label}
            maxLength={6000}
            value={prompt}
            onChange={(e) => setPrompt(e.target.value)}
            disabled={busy}
            className='h-[clamp(56px,9dvh,96px)] min-h-14 resize-none sm:h-[clamp(56px,15dvh,112px)]'
          />
          <ImageControls
            compact={compact}
            settings={props.settings}
            onSettingsChange={props.onSettingsChange}
            disabled={busy || props.generating}
          />
          {error && (
            <p role='alert' className='text-destructive text-sm'>
              {error}
            </p>
          )}
          {unsaved && selected && (
            <p role='alert' className='text-destructive text-sm'>
              {storageError}
            </p>
          )}
          <Button
            className='h-11 w-full'
            disabled={
              busy || props.generating || !props.enabled || !prompt.trim()
            }
            onClick={generate}
          >
            {busy && <LoaderCircle className='animate-spin' />}
            {busy ? t('Processing…') : submitLabel}
          </Button>
          <p className='text-muted-foreground text-xs leading-relaxed'>
            {t(
              'Images stay in this browser. Image and text usage are billed separately.'
            )}
          </p>
        </div>
        <ConfirmDialog
          destructive
          open={confirm}
          onOpenChange={setConfirm}
          title={t('Delete image?')}
          desc={t('This removes the image from this browser.')}
          confirmText={t('Delete')}
          handleConfirm={remove}
        />
      </Dialog>
      {props.enabled && (
        <ImageControls
          toolbar
          settings={props.settings}
          onSettingsChange={props.onSettingsChange}
          disabled={busy || props.generating}
        />
      )}
    </>
  )
}

function ImagePreview({ url, inline }: { url: string; inline?: boolean }) {
  const { t } = useTranslation()
  const [preview, setPreview] = useState(false)
  return (
    <>
      <div className='bg-muted/60 relative flex justify-center rounded-xl'>
        <Button
          variant='ghost'
          disabled={!url}
          className={
            inline
              ? 'size-[min(64vw,36dvh,320px)] p-0 [@media(max-height:500px)]:size-[29dvh]'
              : 'h-[clamp(96px,19dvh,220px)] w-full p-0 sm:h-[min(38dvh,280px)] [@media(max-height:500px)]:h-[32dvh]'
          }
          aria-label={t('Preview image')}
          onClick={() => setPreview(true)}
        >
          <img
            src={url || undefined}
            className='size-full rounded-lg object-contain'
            alt={t('Preview image')}
          />
          <ZoomIn className='absolute top-2 right-2 size-9! rounded-full bg-black/60 p-2 text-white' />
        </Button>
      </div>
      <Dialog
        open={preview}
        onOpenChange={setPreview}
        title={t('Preview image')}
        contentClassName='sm:max-w-5xl'
      >
        {url && (
          <img
            src={url}
            alt={t('Preview image')}
            className='mx-auto max-h-[75dvh] object-contain'
          />
        )}
      </Dialog>
    </>
  )
}

function ImageDownload({
  url,
  selected,
}: {
  url: string
  selected: LocalImage
}) {
  const { t } = useTranslation()
  return (
    <Button
      variant='ghost'
      className='size-10'
      aria-label={t('Download')}
      disabled={!url}
      render={
        <a
          href={url}
          download={`starlace-${selected.created}.${selected.blob.type.split('/')[1]}`}
        />
      }
    >
      <Download />
    </Button>
  )
}

export function ConversationImage({
  id,
  unsaved,
}: {
  id: string
  unsaved?: LocalImage
}) {
  const { t } = useTranslation()
  const owner = useAuthStore((s) => s.auth.user?.id)
  const user = String(owner)
  const [record, setRecord] = useState<LocalImage | null>()
  const selected = unsaved ?? record
  const image =
    selected?.user === user && selected.id === id ? selected : undefined
  const url = useImageURL(image?.blob)
  useEffect(() => {
    if (!owner || unsaved) return
    let active = true
    const removed = () => {
      active = false
      setRecord(null)
    }
    imageChanges.addEventListener(id, removed)
    readImage(user, id)
      .then((row) => {
        if (active) setRecord(row ?? null)
      })
      .catch(removed)
    return () => {
      active = false
      imageChanges.removeEventListener(id, removed)
    }
  }, [id, owner, user, unsaved])
  if (!image) {
    return record === null ? (
      <p className='text-muted-foreground text-sm'>
        {t('Original image unavailable. Attach it again to edit.')}
      </p>
    ) : null
  }
  return (
    <div className='relative my-1 w-fit max-w-full'>
      <ImagePreview inline url={url} />
      <div className='bg-background/90 absolute right-2 bottom-2 rounded-lg shadow-sm'>
        <ImageDownload url={url} selected={image} />
      </div>
      {unsaved && (
        <p role='alert'>
          {t('Local storage unavailable. Download your image before leaving.')}
        </p>
      )}
    </div>
  )
}
