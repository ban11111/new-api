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
  ArrowUpRight,
  CheckCircle2,
  Download,
  KeyRound,
} from 'lucide-react'
import { useState } from 'react'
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
import { Label } from '@/components/ui/label'
import {
  NativeSelect,
  NativeSelectOption,
  NativeSelectOptGroup,
} from '@/components/ui/native-select'
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group'
import { Skeleton } from '@/components/ui/skeleton'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { useStatus } from '@/hooks/use-status'
import { useSystemConfig } from '@/hooks/use-system-config'
import { getOpenAIBaseUrl, getPublicApiInfo } from '@/lib/api-endpoint'
import { cn } from '@/lib/utils'

import {
  ApiAddresses,
  ApiExamples,
  GuideCode,
  TerminalExamples,
} from './api-examples'
import { GuideScreenshot, ScreenshotImage } from './guide-screenshot'
import {
  codexModels,
  getGuides,
  type CodexKeyStorage,
  type Guide,
  type GuideConfig,
} from './guides'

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

function CodexAutoReview(props: { manual: boolean }) {
  const { t } = useTranslation()
  return (
    <Dialog
      title={t('Codex auto-review (optional)')}
      trigger={
        <Button
          variant='link'
          className='h-auto min-h-11 px-1 whitespace-normal text-indigo-700 dark:text-indigo-300'
        >
          {t('Auto-review')}
        </Button>
      }
      contentClassName='max-h-[calc(100dvh-2rem-env(safe-area-inset-top,0px)-env(safe-area-inset-bottom,0px))]'
      bodyClassName='space-y-3 text-sm leading-relaxed wrap-anywhere [&_pre]:break-normal [&_pre]:wrap-anywhere'
    >
      <p>
        {t(
          'Codex can approve or deny eligible requests without asking you. Sandbox limits still apply. Reviews may incur model charges.'
        )}
      </p>
      <p>
        {props.manual
          ? t('Open ~/.codex/config.toml.')
          : t('In CC Switch, edit config.toml for your Codex provider.')}{' '}
        {t(
          'Place both lines before the first [section]. Update existing keys without duplicating them.'
        )}
      </p>
      <GuideCode
        title='config.toml'
        code={
          'approval_policy = "on-request"\napprovals_reviewer = "auto_review"'
        }
      />
      <p>
        {t(
          'Restart Codex and start a new session. Check that your API key allows the review model. Some clients use the main model, others use codex-auto-review.'
        )}
      </p>
      <p>{t('For manual approval, set approvals_reviewer = "user".')}</p>
    </Dialog>
  )
}

function CodexOptions(props: {
  desktop: boolean
  storage: CodexKeyStorage
  model: string
  onStorage: (value: CodexKeyStorage) => void
  onModel: (model: string) => void
}) {
  const { t } = useTranslation()
  const { desktop, storage, model, onStorage, onModel } = props
  const notes = {
    keychain: t(
      'Codex reads the key from Keychain after every restart. The desktop app and CLI share this setup.'
    ),
    env: desktop
      ? t(
          'Windows saves this value for your account. Other apps you run can read it. Remove the variable here when you no longer need it.'
        )
      : t(
          'The Bash and zsh commands set the key for one launch. PowerShell keeps it until you close the window.'
        ),
    file: t(
      'The key stays in plain text after a restart. Only you should have access to this file. Do not share it.'
    ),
  }
  const alternate = codexModels.find((id) => id !== model)
  return (
    <div className='mt-2 min-w-0 space-y-2 border-b pb-2 text-sm sm:max-lg:landscape:row-span-2'>
      <RadioGroup
        aria-label={t('API Key')}
        value={storage}
        onValueChange={(value) => {
          if (value === 'keychain' || value === 'env' || value === 'file') {
            onStorage(value)
          }
        }}
        className='flex flex-wrap items-center gap-x-4 gap-y-1'
      >
        <Label
          className='min-h-10 cursor-pointer leading-snug'
          htmlFor='codex-keychain'
        >
          <RadioGroupItem id='codex-keychain' value='keychain' />
          {t('macOS Keychain')}
        </Label>
        <Label
          className='min-h-10 cursor-pointer leading-snug'
          htmlFor='codex-env'
        >
          <RadioGroupItem id='codex-env' value='env' />
          {desktop ? 'Windows' : t('Environment variables')}
        </Label>
        <Label
          className='min-h-10 cursor-pointer leading-snug'
          htmlFor='codex-file'
        >
          <RadioGroupItem id='codex-file' value='file' />
          {t('Save in config.toml')}
        </Label>
      </RadioGroup>
      <p className='text-muted-foreground leading-relaxed' aria-live='polite'>
        {notes[storage]}
      </p>
      <div className='flex flex-wrap items-center gap-2'>
        <Label htmlFor='codex-default-model' className='leading-snug'>
          {t('Default model')}
        </Label>
        <NativeSelect
          id='codex-default-model'
          className='min-w-0 [&>select]:min-h-10'
          value={model}
          onChange={(e) => onModel(e.target.value)}
        >
          {codexModels.map((id) => (
            <NativeSelectOption key={id} value={id}>
              {id}
            </NativeSelectOption>
          ))}
        </NativeSelect>
        <Dialog
          title={t('Switch models')}
          trigger={
            <Button
              variant='link'
              className='h-auto min-h-10 px-1 text-indigo-700 dark:text-indigo-300'
            >
              {t('Switch models')}
            </Button>
          }
          contentClassName='max-h-[calc(100dvh-2rem-env(safe-area-inset-top,0px)-env(safe-area-inset-bottom,0px))]'
          bodyClassName='space-y-3 text-sm leading-relaxed'
        >
          <p>
            {t(
              'One gateway and key can serve multiple models. The selector changes the example. Save one model line in config.toml to set the default.'
            )}
          </p>
          <p>
            {t(
              'In the desktop app, open the model menu next to the prompt. In the CLI, type /model and press Enter to choose a model and effort.'
            )}
          </p>
          <p>
            {t(
              'For one CLI session, run codex -m {{model}} with your key configured. In a launch command, replace the ID after -m.',
              { model: alternate }
            )}
          </p>
          <p>
            {t(
              'If a model is missing, check your key’s access and update Codex. You can also set model to an allowed Responses model ID and restart.'
            )}
          </p>
          <ScreenshotImage image='codex-models' text='Codex CLI · /model' />
        </Dialog>
      </div>
    </div>
  )
}

export function Docs() {
  const { t } = useTranslation()
  const { systemName } = useSystemConfig()
  const { status, loading: pending, error, isPlaceholderData } = useStatus()
  const loading = pending || isPlaceholderData
  const { defaultBaseUrl: root } = getPublicApiInfo(status)
  const { guide, method } = useSearch({ from: '/docs' })
  const navigate = useNavigate({ from: '/docs' })
  const [desktopStorage, setDesktopStorage] = useState<CodexKeyStorage>(() =>
    navigator.platform.startsWith('Win') ? 'env' : 'keychain'
  )
  const [cliStorage, setCliStorage] = useState<CodexKeyStorage>(() =>
    navigator.platform.startsWith('Mac') ? 'keychain' : 'env'
  )
  const storage = guide === 'codex-app' ? desktopStorage : cliStorage
  const [codexModel, setCodexModel] = useState(codexModels[0])
  const base = getOpenAIBaseUrl(root)
  const sections = getGuides(t, root, base, systemName, {
    model: codexModel,
    storage: method === 'manual' ? storage : 'env',
  })
  const guides = sections.flatMap((group) => group.items)
  const page = guides.find((item) => item.id === guide) ?? guides[0]
  const related = guides.find((item) => item.id === page.related)
  const quick = page.id === 'cc-switch'
  const api = page.id === 'api'
  const addresses = page.id === 'addresses'
  const keys = page.id === 'keys'
  const help = page.id === 'troubleshooting' || keys || addresses
  const ready = !loading && !error && !!status
  const effortEndpoint =
    page.id === 'copilot' ? `${base}/chat/completions` : page.endpoint
  const mobileImport = ['kelivo', 'chatbox', 'rikkahub'].includes(page.id)
  const manualOnly = !mobileImport && !page.ccSwitch && !api && !help
  const manualKeys =
    api || (!mobileImport && !quick && !help && (manualOnly || !!method))
  const quickSwitch = quick && !method
  // In short landscape viewports, keep setup controls beside the steps.
  const splitTabs = quick || page.id === 'workbuddy'
  const splitSteps = mobileImport || page.integration || keys || splitTabs
  const landscapeLayout =
    'sm:max-lg:landscape:grid sm:max-lg:landscape:grid-cols-[minmax(0,1fr)_minmax(0,2fr)] sm:max-lg:landscape:items-start sm:max-lg:landscape:gap-x-4 sm:max-lg:landscape:grid-rows-[auto_auto_1fr]'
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
  const url = page.url
  let title = page.title
  if (quick) title = method ? t('Manual setup') : 'CC Switch'
  const codex = page.id === 'codex' || page.id === 'codex-app'
  const manualCodex = method === 'manual' && codex
  const keychainSteps = manualCodex && storage === 'keychain' && showSteps
  const endpoint = ready && instructions.endpoint && (
    <div className='bg-muted/50 mb-3 flex items-center gap-3 rounded-xl border py-2 pr-2 pl-4'>
      <div className='min-w-0 flex-1'>
        <div className='text-muted-foreground text-xs'>
          {instructions.fullEndpoint ? t('Endpoint') : t('Base URL')}
        </div>
        <code className='text-sm select-text'>{instructions.endpoint}</code>
      </div>
      <CopyButton
        className='size-11'
        value={instructions.endpoint}
        tooltip={t('Copy URL')}
      />
    </div>
  )
  const content = (
    <>
      {manualCodex && (
        <CodexOptions
          desktop={page.id === 'codex-app'}
          storage={storage}
          model={codexModel}
          onStorage={
            page.id === 'codex-app' ? setDesktopStorage : setCliStorage
          }
          onModel={setCodexModel}
        />
      )}
      {!addresses && !quickSwitch && (
        <div
          className={cn(
            'mb-3 space-y-2 border-b pb-3 max-lg:landscape:mb-2 max-lg:landscape:pb-2',
            manualCodex &&
              !keychainSteps &&
              'sm:max-lg:landscape:col-start-2 sm:max-lg:landscape:row-start-1',
            keychainSteps && 'order-2 col-span-full mt-2 border-b-0',
            (mobileImport || splitTabs || manualCodex) &&
              'max-sm:[@media(max-height:800px)]:mb-1 max-sm:[@media(max-height:800px)]:pb-1'
          )}
        >
          <div className='flex flex-wrap gap-2 [&>a]:h-auto [&>a]:min-h-10 [&>a]:max-w-full [&>a]:whitespace-normal'>
            {!keychainSteps && (
              <Button
                render={
                  <Link
                    to='/keys'
                    search={mobileImport ? { mobile: true } : {}}
                    target={manualKeys ? '_blank' : undefined}
                    rel={manualKeys ? 'noopener noreferrer' : undefined}
                  />
                }
              >
                <KeyRound />
                {mobileImport ? t('Use AI on your phone') : t('API Keys')}
              </Button>
            )}
            {quick && (
              <Button
                variant='outline'
                render={<Link to='/docs' search={{ guide: 'keys' }} />}
              >
                {t('Keys and models')}
              </Button>
            )}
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
                <ArrowUpRight />
                {t('Official documentation')}
              </Button>
            )}
            {help && (
              <Button variant='outline' render={<Link to='/pricing' />}>
                {t('Models & pricing')}
              </Button>
            )}
          </div>
          {manualKeys && !page.integration && !keychainSteps && (
            <p className='text-muted-foreground text-sm leading-relaxed'>
              {t(
                'In API Keys, create or select a key. Click Copy when prompted.'
              )}
            </p>
          )}
        </div>
      )}
      {loading && (api || addresses || instructions.endpoint) && (
        <Skeleton className='h-16' role='status' aria-label={t('Loading...')} />
      )}
      {!loading && !ready && (api || addresses || instructions.endpoint) && (
        <p role='alert' className='text-destructive mb-4 text-sm'>
          {t(
            'Could not load the API address. Check API Keys before connecting.'
          )}
        </p>
      )}
      {!manualCodex && endpoint}
      {ready && addresses && <ApiAddresses root={root} />}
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
        <ol
          className={cn(
            'space-y-3',
            manualCodex &&
              'sm:max-lg:landscape:col-start-2 sm:max-lg:landscape:row-start-2 sm:max-lg:landscape:space-y-1',
            keychainSteps &&
              'mt-3 sm:max-lg:landscape:row-start-1 sm:max-lg:landscape:row-span-2 sm:max-lg:landscape:mt-2',
            (mobileImport || splitTabs || manualCodex) &&
              'max-sm:[@media(max-height:800px)]:space-y-1',
            splitSteps &&
              'sm:max-lg:landscape:col-start-2 sm:max-lg:landscape:row-span-3 sm:max-lg:landscape:row-start-1 sm:max-lg:landscape:space-y-1'
          )}
        >
          {instructions.steps.map((step, i) => (
            <li
              className={cn(
                'flex items-start gap-3 text-sm leading-relaxed md:gap-4 md:text-base',
                (mobileImport || splitTabs || keychainSteps) &&
                  'max-sm:[@media(max-height:800px)]:leading-normal',
                (splitSteps || keychainSteps) &&
                  'sm:max-lg:landscape:text-sm sm:max-lg:landscape:leading-normal'
              )}
              key={
                typeof step === 'string'
                  ? step
                  : (step.image ?? step.config?.title ?? step.text)
              }
            >
              <span
                aria-hidden
                className='flex size-6 shrink-0 items-center justify-center rounded-full bg-indigo-500/10 font-mono text-sm font-semibold text-indigo-700 md:size-7 dark:text-indigo-300'
              >
                {i + 1}
              </span>
              <div
                className={cn(
                  'min-w-0 flex-1 text-pretty',
                  mobileImport &&
                    'sm:max-lg:landscape:grid sm:max-lg:landscape:grid-cols-[1fr_auto] sm:max-lg:landscape:items-start sm:max-lg:landscape:gap-x-2',
                  keychainSteps && 'flex flex-wrap items-center gap-x-2'
                )}
              >
                {typeof step === 'string' ? (
                  step
                ) : (
                  <>
                    {(!step.config || step.image) &&
                      !step.example?.instructions &&
                      !step.keyLink && <span>{step.text} </span>}
                    {step.keyLink && (
                      <Button
                        className='h-auto min-h-10 max-w-full whitespace-normal'
                        render={
                          <Link
                            to='/keys'
                            target='_blank'
                            rel='noopener noreferrer'
                          />
                        }
                      >
                        <KeyRound />
                        {step.text}
                        <ArrowUpRight />
                      </Button>
                    )}
                    {step.example && (
                      <Dialog
                        title={step.example.title}
                        contentClassName='max-h-[calc(100dvh-2rem-env(safe-area-inset-top,0px)-env(safe-area-inset-bottom,0px))]'
                        trigger={
                          <Button
                            variant='outline'
                            className='h-auto min-h-10 max-w-full whitespace-normal'
                          >
                            {step.example.instructions
                              ? step.text
                              : `${t('Example')} · ${step.example.title}`}
                          </Button>
                        }
                      >
                        {step.example.instructions && (
                          <p className='mb-2 text-sm leading-relaxed'>
                            {step.example.instructions[0]}
                          </p>
                        )}
                        <GuideCode {...step.example} />
                        {step.example.instructions
                          ?.slice(1)
                          .map((instruction) => (
                            <p
                              key={instruction}
                              className='mt-2 text-sm leading-relaxed'
                            >
                              {instruction}
                            </p>
                          ))}
                      </Dialog>
                    )}
                    {step.image && (
                      <GuideScreenshot
                        title={step.example?.title ?? title}
                        text={
                          step.imageDescription ??
                          step.example?.instructions?.[0] ??
                          step.text
                        }
                        image={step.image}
                        model={codexModel}
                        endpoint={instructions.endpoint}
                      />
                    )}
                    {step.commands && (
                      <TerminalExamples
                        root={instructions.endpoint ?? root}
                        {...step.commands}
                      />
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

      {manualCodex && endpoint && (
        <div className='col-span-full mt-4'>{endpoint}</div>
      )}
      {showSteps && instructions.config && (
        <ConfigurationExample {...instructions.config} />
      )}
      {page.effort && (
        <Accordion className='col-span-full mt-2 border-y'>
          <AccordionItem value='effort'>
            <AccordionTrigger className='min-h-11'>
              {codex ? t('Advanced Settings') : t('Reasoning Effort')}
            </AccordionTrigger>
            <AccordionContent className='leading-relaxed'>
              {codex && (
                <div className='mb-2 flex flex-wrap items-center justify-between gap-2'>
                  <span className='font-medium'>{t('Reasoning Effort')}</span>
                  <CodexAutoReview manual={manualCodex} />
                </div>
              )}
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
                        model={codexModel}
                        endpoint={ready ? effortEndpoint : undefined}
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
      {help && (
        <div className='mt-3 flex flex-wrap gap-3 text-sm font-medium text-indigo-700 dark:text-indigo-300'>
          {addresses && (
            <Link
              className='inline-flex min-h-10 items-center underline'
              to='/keys'
            >
              {t('API Keys')}
            </Link>
          )}
          {!addresses && (
            <Link
              className='inline-flex min-h-10 items-center underline'
              to='/docs'
              search={{ guide: 'addresses' }}
            >
              {t('API Addresses')}
            </Link>
          )}
          <Link
            className='inline-flex min-h-10 items-center underline'
            to='/docs'
            search={{ guide: 'api' }}
          >
            {t('Test a model')}
          </Link>
        </div>
      )}
      {showSteps && !mobileImport && !addresses && !keys && (
        <div
          className={cn(
            'mt-4 flex items-start gap-3 border-t pt-4 text-sm leading-relaxed',
            manualCodex && 'col-span-full',
            splitSteps && 'sm:max-lg:landscape:mt-1 sm:max-lg:landscape:pt-1',
            splitTabs && 'sm:max-lg:landscape:col-span-full'
          )}
        >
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
      {page.tips && (
        <Accordion key={`tips-${page.id}`} className='col-span-full mt-3'>
          {page.tips.map((tip) => (
            <AccordionItem key={tip.title} value={tip.title}>
              <AccordionTrigger>{tip.title}</AccordionTrigger>
              <AccordionContent>
                <p>{tip.text}</p>
                {tip.image && (
                  <GuideScreenshot
                    title={tip.title}
                    image={tip.image}
                    text={tip.text}
                  />
                )}
                <p>{tip.detail}</p>
              </AccordionContent>
            </AccordionItem>
          ))}
        </Accordion>
      )}
      {page.diagnosis && (
        <Accordion
          key={page.id}
          defaultValue={mobileImport ? ['diagnosis'] : []}
          className='col-span-full mt-3'
        >
          <AccordionItem value='diagnosis'>
            <AccordionTrigger>
              {mobileImport
                ? t('Troubleshooting')
                : t('No reply or no usage log?')}
            </AccordionTrigger>
            <AccordionContent>
              <p>{page.diagnosis}</p>
              <div className='mt-3 flex flex-wrap gap-4'>
                <Link
                  className='text-primary underline'
                  to='/docs'
                  search={{ guide: 'api' }}
                >
                  {t('Test a model')}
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
        <div className='col-span-full mt-4'>
          <p className='text-muted-foreground border-l-2 border-indigo-400 pl-3 text-sm leading-relaxed'>
            {instructions.note}
          </p>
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
                    'flex min-h-9 items-center gap-2.5 rounded-lg px-3 py-1.5 text-sm font-medium',
                    page.id === item.id
                      ? 'bg-indigo-500/10 text-indigo-700 dark:text-indigo-300'
                      : 'text-muted-foreground hover:bg-muted hover:text-foreground'
                  )}
                >
                  {typeof item.icon === 'string' ? (
                    <img
                      src={item.icon}
                      alt=''
                      className='size-5 shrink-0 rounded-[4px] object-contain'
                    />
                  ) : (
                    <item.icon
                      aria-hidden
                      className='[&:not(.lucide)]:text-foreground size-5 shrink-0 [&.lucide]:p-0.5'
                    />
                  )}
                  {item.title}
                </Link>
              ))}
            </div>
          ))}
        </nav>
        <div
          className={cn(
            'w-full max-w-3xl min-w-0 self-start justify-self-center lg:justify-self-start max-lg:grid-cols-[minmax(0,1fr)_auto] max-lg:items-center max-lg:landscape:grid max-lg:landscape:gap-x-4',
            manualCodex &&
              'min-[320px]:max-lg:grid max-lg:gap-x-2 sm:max-lg:landscape:grid-cols-[minmax(0,1fr)_auto_48%]'
          )}
        >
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
          <article
            key={page.id}
            className={cn(
              'max-lg:landscape:contents',
              manualCodex && 'min-[320px]:max-lg:contents'
            )}
          >
            <header
              className={cn(
                'space-y-3 max-lg:landscape:col-span-full',
                !related && 'mb-4',
                // The landscape picker already displays the tool name.
                'max-lg:landscape:sr-only',
                splitTabs && 'max-sm:[@media(max-height:800px)]:sr-only',
                related && 'max-sm:[@media(max-height:640px)]:sr-only',
                manualKeys && related && 'max-lg:sr-only',
                (mobileImport || keys || addresses || page.integration) &&
                  'max-lg:sr-only'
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
                className={cn(
                  'mb-2 inline-flex min-h-10 w-fit items-center gap-1.5 text-sm font-medium text-indigo-700 hover:underline max-lg:landscape:col-start-2 max-lg:landscape:row-start-1 max-lg:landscape:mb-3 dark:text-indigo-300',
                  manualCodex &&
                    'min-[320px]:max-lg:col-start-2 min-[320px]:max-lg:row-start-1'
                )}
              >
                <ArrowLeftRight aria-hidden className='size-4' />
                {related.title}
              </Link>
            )}
            <div
              className={cn(
                'col-span-full min-w-0',
                (mobileImport || page.integration || keys) && landscapeLayout,
                (splitTabs || manualCodex) && 'sm:max-lg:landscape:contents'
              )}
            >
              {page.ccSwitch ? (
                <Tabs
                  className={
                    splitTabs || manualCodex
                      ? 'sm:max-lg:landscape:contents'
                      : undefined
                  }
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
                    className={cn(
                      'grid w-full grid-cols-2 group-data-horizontal/tabs:h-auto sm:max-w-md',
                      manualCodex &&
                        'sm:max-lg:landscape:col-start-3 sm:max-lg:landscape:row-start-1 sm:max-lg:landscape:mb-3',
                      splitTabs &&
                        'sm:max-lg:landscape:col-start-2 sm:max-lg:landscape:row-start-1 sm:max-lg:landscape:mb-3'
                    )}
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
                  <TabsContent
                    value='cc-switch'
                    className={
                      splitTabs
                        ? cn('col-span-full min-w-0', landscapeLayout)
                        : undefined
                    }
                  >
                    {!method &&
                      (quickSwitch ? (
                        <DesktopSetup guides={guides} />
                      ) : (
                        content
                      ))}
                  </TabsContent>
                  <TabsContent
                    value='manual'
                    className={cn(
                      splitTabs && ['col-span-full min-w-0', landscapeLayout],
                      manualCodex &&
                        'col-span-full flex min-w-0 flex-col sm:max-lg:landscape:grid sm:max-lg:landscape:grid-cols-2 sm:max-lg:landscape:items-start sm:max-lg:landscape:gap-x-4'
                    )}
                  >
                    {method && content}
                  </TabsContent>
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

function DesktopSetup(props: { guides: Guide[] }) {
  const { t } = useTranslation()
  const direct = props.guides.filter(
    ({ id }) => id === 'codex-app' || id === 'claude-desktop'
  )
  const custom = props.guides.filter(
    ({ id }) => id === 'antigravity' || id === 'workbuddy'
  )
  const routing = t(
    'For non-Claude models like GPT, open Claude Desktop → Routing → Start routing. Choose the imported provider, confirm and keep CC Switch running.'
  )
  const steps = [
    {
      title: t('Download CC Switch'),
      text: t(
        'Install the version for your computer and open it. CC Switch saves the address, key and model for your app.'
      ),
      actions: (
        <Button
          render={
            <a
              href='https://github.com/farion1231/cc-switch/releases/latest'
              target='_blank'
              rel='noopener noreferrer'
            />
          }
        >
          <Download />
          {t('Download CC Switch')}
        </Button>
      ),
    },
    {
      title: t('Install one desktop app'),
      text: t(
        'This is where you chat. For the easiest import, choose Codex or Claude Desktop.'
      ),
      actions: [...direct, ...custom].map((client) => (
        <Button
          key={client.id}
          variant='outline'
          render={
            <a
              href={client.download}
              target='_blank'
              rel='noopener noreferrer'
            />
          }
        >
          <Download />
          {client.id === 'codex-app' ? 'Codex' : client.title}
        </Button>
      )),
    },
    {
      title: t('Create API Key'),
      text: t('Your key lets the app use your account. Keep it private.'),
      actions: (
        <>
          <Button
            render={
              <Link to='/keys' target='_blank' rel='noopener noreferrer' />
            }
          >
            <KeyRound />
            {t('API Keys')}
          </Button>
          <Button
            variant='outline'
            render={<Link to='/docs' search={{ guide: 'keys' }} />}
          >
            {t('Keys and models')}
          </Button>
        </>
      ),
      detail: t(
        'Set expiry and limits, then choose Create API Key and copy the key.'
      ),
    },
    {
      title: t('Import to CC Switch'),
      text: t('Choose CC Switch next to your key and enter a provider name.'),
      detail: t(
        'For Antigravity or WorkBuddy, copy the key and follow the app guide below to add a provider in CC Switch.'
      ),
      actions: custom.map((client) => (
        <Button
          key={client.id}
          variant='outline'
          render={<Link to='/docs' search={{ guide: client.id }} />}
        >
          {client.title}
          <ArrowUpRight />
        </Button>
      )),
    },
    {
      title: t('Activate the provider'),
      text: t(
        'Allow the browser to open CC Switch. Check the address and click Import. Turn off immediate switching first if you only want to save.'
      ),
      detail: routing,
      actions: (
        <>
          <GuideScreenshot
            image='claude-routing'
            title='Claude Desktop'
            text={routing}
          />
          {direct.map((client) => (
            <Button
              key={client.id}
              variant='outline'
              render={<Link to='/docs' search={{ guide: client.id }} />}
            >
              {client.id === 'codex-app' ? 'Codex' : client.title}
              <ArrowUpRight />
            </Button>
          ))}
        </>
      ),
    },
    {
      title: t('Restart and test'),
      text: t(
        'Quit the desktop app completely. Reopen it, start a new chat and send “Hello”. Check Usage Logs for the request.'
      ),
      actions: (
        <>
          <Button
            render={
              <Link
                to='/usage-logs'
                target='_blank'
                rel='noopener noreferrer'
              />
            }
          >
            {t('Usage Logs')}
          </Button>
          <Button
            variant='outline'
            render={<Link to='/docs' search={{ guide: 'troubleshooting' }} />}
          >
            {t('Troubleshooting')}
          </Button>
        </>
      ),
    },
  ]
  return (
    <div className='col-span-full min-w-0'>
      <Accordion
        defaultValue={[0]}
        className='[@media(max-height:760px)]:grid [@media(max-height:760px)]:grid-cols-6 [@media(max-height:760px)]:[&_[data-slot=accordion-content]]:order-last [@media(max-height:760px)]:[&_[data-slot=accordion-content]]:col-span-full'
      >
        {steps.map((step, index) => (
          <AccordionItem
            key={step.title}
            value={index}
            className='[@media(max-height:760px)]:contents'
          >
            <AccordionTrigger className='min-h-11 items-center gap-2 py-2 text-base aria-expanded:bg-indigo-500/5 [@media(max-height:760px)]:justify-center [@media(max-height:760px)]:aria-expanded:ring-1 [@media(max-height:760px)]:[&_[data-slot=accordion-trigger-icon]]:hidden'>
              <span
                aria-hidden
                className='flex size-6 shrink-0 items-center justify-center rounded-full bg-indigo-500/10 text-sm text-indigo-700 dark:text-indigo-300'
              >
                {index + 1}
              </span>
              <span className='[@media(max-height:760px)]:sr-only'>
                {step.title}
              </span>
              {index === 0 && (
                <span className='text-sm text-indigo-700 lg:hidden dark:text-indigo-300 [@media(max-height:760px)]:hidden'>
                  {t('Recommended')}
                </span>
              )}
            </AccordionTrigger>
            <AccordionContent className='space-y-2 leading-relaxed text-pretty [&_a]:no-underline [&_p:not(:last-child)]:mb-0'>
              <strong className='hidden [@media(max-height:760px)]:block'>
                {step.title}
                {index === 0 && ` · ${t('Recommended')}`}
              </strong>
              <p>{step.text}</p>
              {step.detail && <p>{step.detail}</p>}
              <div className='flex flex-wrap gap-2 [&>a]:h-auto [&>a]:min-h-10 [&>a]:max-w-full [&>a]:whitespace-normal'>
                {step.actions}
              </div>
            </AccordionContent>
          </AccordionItem>
        ))}
      </Accordion>
    </div>
  )
}
