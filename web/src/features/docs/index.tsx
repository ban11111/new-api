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
import { Link, useNavigate, useSearch } from '@tanstack/react-router'
import {
  ArrowLeftRight,
  ImageIcon,
  ArrowUpRight,
  CheckCircle2,
  Download,
  KeyRound,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { Dialog } from '@/components/dialog'
import { PublicLayout } from '@/components/layout'
import {
  Accordion,
  AccordionContent,
  AccordionItem,
  AccordionTrigger,
} from '@/components/ui/accordion'
import { Button } from '@/components/ui/button'
import {
  NativeSelect,
  NativeSelectOption,
  NativeSelectOptGroup,
} from '@/components/ui/native-select'
import { Skeleton } from '@/components/ui/skeleton'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { useStatus } from '@/hooks/use-status'
import { useSystemConfig } from '@/hooks/use-system-config'
import { getOpenAIBaseUrl, getPublicApiInfo } from '@/lib/api-endpoint'
import { cn } from '@/lib/utils'

import { ApiExamples, GuideCode, TerminalExamples } from './api-examples'
import { getGuides, type GuideConfig } from './guides'

function GuideScreenshot(props: {
  title: string
  text: string
  image: string
}) {
  const { t } = useTranslation()
  return (
    <Dialog
      title={props.title}
      description={props.text}
      contentClassName='max-h-[calc(100dvh-2rem-env(safe-area-inset-top,0px)-env(safe-area-inset-bottom,0px))] sm:max-w-4xl'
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
      <a
        href={`/guide-images/${props.image}.jpg`}
        target='_blank'
        rel='noopener noreferrer'
      >
        <img
          className='mx-auto max-h-[65dvh] max-w-full rounded-lg border object-contain'
          src={`/guide-images/${props.image}.jpg`}
          alt={props.text}
        />
      </a>
      <p className='text-muted-foreground mt-3 text-sm'>
        {t(
          'Open the image to zoom in. Use the address and model from your account, not the sample values.'
        )}
      </p>
    </Dialog>
  )
}

function ConfigurationExample(config: GuideConfig & { instructions?: string }) {
  const { t } = useTranslation()
  return (
    <Accordion className={config.instructions ? '-mt-2' : 'mt-3'}>
      <AccordionItem value='configuration'>
        <AccordionTrigger>
          {config.instructions ? t('Edit') : t('Example')} · {config.title}
        </AccordionTrigger>
        <AccordionContent>
          {config.instructions && <p>{config.instructions}</p>}
          <GuideCode {...config} />
        </AccordionContent>
      </AccordionItem>
    </Accordion>
  )
}

export function Docs() {
  const { t } = useTranslation()
  const { systemName } = useSystemConfig()
  const { status, loading, error } = useStatus()
  const { defaultBaseUrl: root } = getPublicApiInfo(status)
  const { guide, method } = useSearch({ from: '/docs' })
  const navigate = useNavigate({ from: '/docs' })
  const sections = getGuides(t, root, getOpenAIBaseUrl(root), systemName)
  const guides = sections.flatMap((group) => group.items)
  const page = guides.find((item) => item.id === guide) ?? guides[0]
  const related = guides.find((item) => item.id === page.related)
  const quick = page.id === 'cc-switch'
  const api = page.id === 'api'
  const help = page.id === 'troubleshooting'
  const ready = !loading && !error && !!status
  const manualOnly = !page.ccSwitch && !api && !help
  const manualKeys = api || (!quick && !help && (manualOnly || !!method))
  const quickSwitch = quick && !method
  const instructions = !method && page.ccSwitch ? page.ccSwitch : page
  const effortSetup = page.effort?.setup
  const example =
    ready && (manualOnly || method || page.effort?.example?.shared)
      ? page.effort?.example
      : undefined
  const exampleTitle = effortSetup
    ? t('Full config.toml example')
    : t('Full example')
  const showSteps = !instructions.endpoint || ready
  const url = quickSwitch
    ? 'https://github.com/farion1231/cc-switch/releases/latest'
    : page.url
  let title = page.title
  if (quick) title = method ? t('Manual setup') : 'CC Switch'
  const content = (
    <>
      {page.effort && (
        <Accordion className='mb-2 border-b'>
          <AccordionItem value='effort'>
            <AccordionTrigger className='min-h-11'>
              {t('Reasoning Effort')}
            </AccordionTrigger>
            <AccordionContent className='leading-relaxed'>
              {(page.effort.config || example || page.effort.image) && (
                <div
                  className={cn(
                    'mb-2',
                    page.effort.config &&
                      (example || page.effort.image) &&
                      'grid items-center gap-2 sm:grid-cols-[minmax(0,1fr)_auto]'
                  )}
                >
                  {page.effort.config && <GuideCode {...page.effort.config} />}
                  <div
                    className={cn(
                      'flex flex-wrap items-center gap-x-3 gap-y-1',
                      page.effort.config && 'sm:flex-col'
                    )}
                  >
                    {example && (
                      <Dialog
                        title={exampleTitle}
                        description={example.description}
                        contentClassName='max-h-[calc(100dvh-2rem-env(safe-area-inset-top,0px)-env(safe-area-inset-bottom,0px))]'
                        bodyClassName='[&_pre]:break-normal [&_pre]:wrap-anywhere'
                        trigger={
                          <Button
                            variant='outline'
                            className='h-auto min-h-10 max-w-full whitespace-normal'
                          >
                            {exampleTitle}
                          </Button>
                        }
                      >
                        {example.config && <GuideCode {...example.config} />}
                        {example.commands && (
                          <TerminalExamples root={root} {...example.commands} />
                        )}
                        {example.fields && (
                          <dl className='divide-y text-sm'>
                            {example.fields.map(([field, value]) => (
                              <div
                                key={field}
                                className='grid grid-cols-[2fr_3fr] gap-3 py-2 wrap-anywhere'
                              >
                                <dt className='text-muted-foreground'>
                                  {field}
                                </dt>
                                <dd>{value}</dd>
                              </div>
                            ))}
                          </dl>
                        )}
                      </Dialog>
                    )}
                    {page.effort.image && (
                      <GuideScreenshot
                        title={title}
                        text={page.effort.imageDescription ?? page.effort.text}
                        image={page.effort.image}
                      />
                    )}
                  </div>
                </div>
              )}
              {effortSetup && (
                <p>{method ? effortSetup.manual : effortSetup.ccSwitch}</p>
              )}
              <p>{page.effort.text}</p>
              {effortSetup && <p>{effortSetup.levels}</p>}
              <p className='text-muted-foreground'>
                {t(
                  'After sending a message, check Usage Logs → Details for the recorded effort level, if available.'
                )}
              </p>
            </AccordionContent>
          </AccordionItem>
        </Accordion>
      )}
      <div className='mb-3 space-y-2 border-b pb-3 max-lg:landscape:mb-2 max-lg:landscape:pb-2'>
        {quickSwitch && (
          <p className='text-muted-foreground text-sm leading-relaxed md:text-base'>
            {t(
              'Import your key and model into Codex, Claude Code or Gemini CLI without editing files.'
            )}
          </p>
        )}
        <div className='flex flex-wrap gap-2 [&>a]:h-auto [&>a]:min-h-10 [&>a]:max-w-full [&>a]:whitespace-normal'>
          <Button
            render={
              <Link
                to='/keys'
                target={manualKeys ? '_blank' : undefined}
                rel={manualKeys ? 'noopener noreferrer' : undefined}
              />
            }
          >
            <KeyRound />
            {t('API Keys')}
          </Button>
          {page.download && (
            <Button
              variant='outline'
              render={
                <a
                  href={page.download}
                  target='_blank'
                  rel='noopener noreferrer'
                />
              }
            >
              <Download />
              {t('Download')}
            </Button>
          )}
          {url && (
            <Button
              variant='outline'
              render={
                <a href={url} target='_blank' rel='noopener noreferrer' />
              }
            >
              {quick ? <Download /> : <ArrowUpRight />}
              {quick ? t('Download') : t('Official documentation')}
            </Button>
          )}
          {help && (
            <Button variant='outline' render={<Link to='/pricing' />}>
              {t('Model Square')}
            </Button>
          )}
        </div>
        {manualKeys && (
          <p className='text-muted-foreground text-sm leading-relaxed'>
            {t(
              'In API Keys, create or select a key. Click Copy when prompted.'
            )}
          </p>
        )}
      </div>
      {loading && (api || instructions.endpoint) && (
        <Skeleton className='h-16' role='status' aria-label={t('Loading...')} />
      )}
      {!loading && !ready && (api || instructions.endpoint) && (
        <p role='alert' className='text-destructive mb-4 text-sm'>
          {t(
            'Could not load the API address. Check API Keys before connecting.'
          )}
        </p>
      )}
      {ready && instructions.endpoint && (
        <div className='bg-muted/50 mb-3 flex items-center gap-3 rounded-xl border py-2 pr-2 pl-4'>
          <div className='min-w-0 flex-1'>
            <div className='text-muted-foreground text-xs'>
              {page.id === 'workbuddy' && !method
                ? t('Endpoint')
                : t('Base URL')}
            </div>
            <code className='text-sm select-text'>{instructions.endpoint}</code>
          </div>
          <CopyButton
            className='size-11'
            value={instructions.endpoint}
            tooltip={t('Copy URL')}
          />
        </div>
      )}
      {ready && api && <ApiExamples root={root} />}
      {page.install && (
        <Accordion className='mb-3'>
          <AccordionItem value='install'>
            <AccordionTrigger>
              {t('Install {{tool}}', { tool: page.title })}
            </AccordionTrigger>
            <AccordionContent>
              <p>
                {t(
                  'If you already have the CLI, skip this step. Otherwise install the current Node.js LTS release, then run the command in a terminal.'
                )}
              </p>
              <GuideCode title='npm' code={page.install} />
            </AccordionContent>
          </AccordionItem>
        </Accordion>
      )}
      {showSteps && instructions.steps.length > 0 && (
        <ol className='space-y-3'>
          {instructions.steps.map((step, i) => (
            <li
              className='flex items-start gap-3 text-sm leading-relaxed md:gap-4 md:text-base'
              key={typeof step === 'string' ? step : (step.image ?? step.text)}
            >
              <span
                aria-hidden
                className='flex size-6 shrink-0 items-center justify-center rounded-full bg-indigo-500/10 font-mono text-sm font-semibold text-indigo-700 md:size-7 dark:text-indigo-300'
              >
                {i + 1}
              </span>
              <div className='min-w-0 flex-1 text-pretty'>
                {typeof step === 'string' ? (
                  step
                ) : (
                  <>
                    {(!step.config || step.image) && <span>{step.text} </span>}
                    {step.image && (
                      <GuideScreenshot
                        title={title}
                        text={step.text}
                        image={step.image}
                      />
                    )}
                    {step.commands && (
                      <TerminalExamples root={root} {...step.commands} />
                    )}
                    {step.config && (
                      <ConfigurationExample
                        {...step.config}
                        instructions={step.image ? undefined : step.text}
                      />
                    )}
                    {step.alternative && (
                      <p className='mt-2'>{step.alternative}</p>
                    )}
                  </>
                )}
              </div>
            </li>
          ))}
        </ol>
      )}

      {showSteps && instructions.config && (
        <ConfigurationExample {...instructions.config} />
      )}
      {showSteps && (
        <div className='mt-4 flex items-start gap-3 border-t pt-4 text-sm leading-relaxed'>
          <CheckCircle2
            aria-hidden
            className='mt-0.5 size-5 shrink-0 text-emerald-700 dark:text-emerald-400'
          />
          <p>
            {!api &&
              !help &&
              !page.singleTask &&
              t(
                'Send “Reply OK” in a new chat. Check the model and cost in Usage Logs.'
              )}{' '}
            <Link
              className='font-medium text-indigo-700 underline underline-offset-4 dark:text-indigo-300'
              to='/usage-logs'
            >
              {t('Usage Logs')}
            </Link>
          </p>
        </div>
      )}
      {page.diagnosis && (
        <Accordion className='mt-3'>
          <AccordionItem value='diagnosis'>
            <AccordionTrigger>
              {t('No reply or no usage log?')}
            </AccordionTrigger>
            <AccordionContent>
              <p>{page.diagnosis}</p>
              <div className='mt-3 flex flex-wrap gap-4'>
                <Link
                  className='text-primary underline'
                  to='/docs'
                  search={{ guide: 'api' }}
                >
                  {t('First API request')}
                </Link>
                <Link
                  className='text-primary underline'
                  to='/docs'
                  search={{ guide: 'troubleshooting' }}
                >
                  {t('Troubleshooting')}
                </Link>
              </div>
            </AccordionContent>
          </AccordionItem>
        </Accordion>
      )}
      {instructions.note && showSteps && (
        <div className='mt-4'>
          {quickSwitch ? (
            <Accordion>
              <AccordionItem value='details'>
                <AccordionTrigger>
                  {t('Import to CC Switch')} · {t('FAQ')}
                </AccordionTrigger>
                <AccordionContent>
                  <p className='text-muted-foreground leading-relaxed'>
                    {instructions.note}
                  </p>
                </AccordionContent>
              </AccordionItem>
            </Accordion>
          ) : (
            <p className='text-muted-foreground border-l-2 border-indigo-400 pl-3 text-sm leading-relaxed'>
              {instructions.note}
            </p>
          )}
        </div>
      )}
    </>
  )
  return (
    <PublicLayout showMainContainer={false}>
      <main
        id='content'
        className='mx-auto grid max-w-6xl grid-cols-[minmax(0,1fr)] gap-4 pt-[calc(4.75rem+env(safe-area-inset-top,0px))] pr-[max(1rem,env(safe-area-inset-right,0px))] pb-[max(2rem,env(safe-area-inset-bottom,0px))] pl-[max(1rem,env(safe-area-inset-left,0px))] wrap-anywhere lg:grid-cols-[15rem_minmax(0,1fr)] lg:gap-12 lg:pt-[calc(6.25rem+env(safe-area-inset-top,0px))]'
      >
        <nav
          className='sticky top-[calc(4.75rem+env(safe-area-inset-top,0px))] hidden max-h-[calc(100dvh-7.25rem-env(safe-area-inset-top,0px)-env(safe-area-inset-bottom,0px))] space-y-3 self-start overflow-y-auto border-r pr-3 lg:block'
          aria-label={t('Docs')}
        >
          {sections.map((group) => (
            <div key={group.label}>
              <h2 className='text-muted-foreground mb-1 px-3 text-xs font-medium tracking-wide'>
                {group.label}
              </h2>
              {group.items.map((item) => (
                <Link
                  key={item.id}
                  to='/docs'
                  search={{ guide: item.id, method }}
                  aria-current={item.id === page.id ? 'page' : undefined}
                  activeOptions={{ exact: true }}
                  className={cn(
                    'flex min-h-9 items-center gap-3 rounded-lg px-3 py-1.5 text-sm font-medium',
                    page.id === item.id
                      ? 'bg-indigo-500/10 text-indigo-700 dark:text-indigo-300'
                      : 'text-muted-foreground hover:bg-muted hover:text-foreground'
                  )}
                >
                  <item.icon aria-hidden className='size-4 shrink-0' />
                  {item.title}
                </Link>
              ))}
            </div>
          ))}
        </nav>
        <div className='w-full max-w-3xl min-w-0 self-start justify-self-center lg:justify-self-start max-lg:landscape:grid max-lg:landscape:grid-cols-[minmax(0,1fr)_auto] max-lg:landscape:items-center max-lg:landscape:gap-x-4'>
          <NativeSelect
            aria-label={t('Docs')}
            className='mx-auto mb-3 w-full min-w-0 lg:hidden [&>select]:min-h-11'
            value={page.id}
            onChange={(e) =>
              void navigate({ search: { guide: e.target.value, method } })
            }
          >
            {sections.map((group) => (
              <NativeSelectOptGroup key={group.label} label={group.label}>
                {group.items.map((item) => (
                  <NativeSelectOption key={item.id} value={item.id}>
                    {item.title}
                  </NativeSelectOption>
                ))}
              </NativeSelectOptGroup>
            ))}
          </NativeSelect>
          <article key={page.id} className='max-lg:landscape:contents'>
            <header
              className={cn(
                'space-y-3 max-lg:landscape:col-span-full',
                !related && 'mb-4',
                // The landscape picker already displays the tool name.
                !quick && 'max-lg:landscape:sr-only',
                related && 'max-sm:[@media(max-height:640px)]:sr-only',
                manualKeys && related && 'max-lg:sr-only'
              )}
            >
              <div className='hidden flex-wrap items-center gap-2 text-sm font-medium text-indigo-700 lg:flex dark:text-indigo-300'>
                <span>{systemName}</span>
                <span aria-hidden>/</span>
                {t('Docs')}
              </div>
              <div className='flex flex-wrap items-center gap-3'>
                <h1 className='text-3xl font-semibold tracking-tight sm:text-4xl'>
                  {title}
                </h1>
                {(quickSwitch || manualOnly) && (
                  <span className='rounded-md bg-indigo-500/10 px-2 py-1 text-xs font-medium text-indigo-700 dark:text-indigo-300'>
                    {quickSwitch ? t('Recommended') : t('Manual setup')}
                  </span>
                )}
              </div>
            </header>
            {related && (
              <Link
                to='/docs'
                search={{ guide: related.id, method }}
                className='mb-2 inline-flex min-h-10 w-fit items-center gap-1.5 text-sm font-medium text-indigo-700 hover:underline max-lg:landscape:col-start-2 max-lg:landscape:row-start-1 max-lg:landscape:mb-3 dark:text-indigo-300'
              >
                <ArrowLeftRight aria-hidden className='size-4' />
                {related.title}
              </Link>
            )}
            <div className='min-w-0 max-lg:landscape:col-span-full'>
              {page.ccSwitch ? (
                <Tabs
                  value={method ?? 'cc-switch'}
                  onValueChange={(value) =>
                    void navigate({
                      search: {
                        guide: page.id,
                        method: value === 'manual' ? 'manual' : undefined,
                      },
                      resetScroll: false,
                    })
                  }
                >
                  <TabsList
                    aria-label={t('Setup method')}
                    className='grid w-full grid-cols-2 group-data-horizontal/tabs:h-auto sm:max-w-md'
                  >
                    <TabsTrigger
                      className='h-auto min-h-10 whitespace-normal'
                      value='cc-switch'
                    >
                      {t('With CC Switch')}
                    </TabsTrigger>
                    <TabsTrigger
                      className='h-auto min-h-10 whitespace-normal'
                      value='manual'
                    >
                      {t('Manual setup')}
                    </TabsTrigger>
                  </TabsList>
                  <TabsContent value='cc-switch'>
                    {!method && content}
                  </TabsContent>
                  <TabsContent value='manual'>{method && content}</TabsContent>
                </Tabs>
              ) : (
                content
              )}
            </div>
          </article>
        </div>
      </main>
    </PublicLayout>
  )
}
