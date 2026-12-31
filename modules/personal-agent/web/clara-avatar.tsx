import { usePageRevision } from '../../../web/src/shared/api/page-events'
import { webTimeouts } from '../../../web/src/shared/api/timeouts'
import { t } from '../../../web/src/shared/i18n'
import { useEffect, useState, type ComponentProps } from 'react'
import { api } from '../../../web/src/shared/api/api'
import { fileRequest } from '../../../web/src/shared/api/transfers'
import { ClaraFace } from './face/clara-face'
import { SharedClaraFace } from './face/clara-face-shared'
import { defaultPersonalAgentName } from './personal-agent-name'
import { usePreferences } from '../../../web/src/shared/preferences/preferences-context'

export const defaultPersonalAgentAvatarPath = 'preset:clara/face'
const personalAgentPresetPrefix = 'preset:personal-agent/'

export const personalAgentAvatarPresets = [
  { path: defaultPersonalAgentAvatarPath, src: '', label: 'personal.avatar.animated' },
  ...([
    ['star', 'personal.avatar.star'], ['moon', 'personal.avatar.moon'], ['cloud', 'personal.avatar.cloud'], ['flower', 'personal.avatar.flower'],
    ['rabbit', 'personal.avatar.rabbit'], ['cat', 'personal.avatar.cat'], ['headphones', 'personal.avatar.headphones'], ['glasses', 'personal.avatar.glasses'],
  ] as const).map(([id, label]) => ({ path: personalAgentPresetPrefix + id, src: '/assets/personal-agent/' + id + '.png', label })),
] as const

export function ClaraAvatar({ path = '', color = 'blue', size = '', name = defaultPersonalAgentName, face, shared, previewURL, decorative }: {
  path?: string; color?: string; size?: string; name?: string
  face?: Omit<ComponentProps<typeof ClaraFace>, 'size' | 'label'>
  shared?: 'primary' | 'mirror'
  previewURL?: string
  decorative?: boolean
}) {
  const [preview, setPreview] = useState<{path: string; url: string}>()
  const [failed, setFailed] = useState('')
  const preset = personalAgentAvatarPresets.find(preset => preset.path === path)
  useEffect(() => {
    if (!path || preset || previewURL) return
    const controller = new AbortController()
    let url = ''
    void fileRequest(path, {signal: controller.signal}).then(async response => {
      if (!response.ok) return
      const body = await response.blob()
      if (controller.signal.aborted) return
      url = URL.createObjectURL(body)
      setPreview({path, url})
    }).catch(() => {})
    return () => {
      controller.abort()
      if (url) URL.revokeObjectURL(url)
    }
  }, [path, preset, previewURL])
  const candidate = previewURL ?? preset?.src ?? (preview?.path === path ? preview.url : undefined)
  const src = failed === candidate ? undefined : candidate
  if (!previewURL && path === defaultPersonalAgentAvatarPath) return <span className={'clara-mark clara-avatar ' + size} data-face="true" aria-hidden={decorative}>
    {shared ? <WorkspaceAvatarFace label={t('personal.avatar.label', { name })} {...face} primary={shared === 'primary'} />
      : <ClaraFace label={t('personal.avatar.label', { name })} {...face} />}
  </span>
  return <span className={'clara-mark clara-avatar ' + size} data-color={color} data-image={!!src}
    data-transparent={!!src && !previewURL && path.startsWith(personalAgentPresetPrefix)}
    role="img" aria-label={t('personal.avatar.label', { name })} aria-hidden={decorative}>
    {src && <img src={src} alt="" onError={() => setFailed(src)} />}
  </span>
}

function WorkspaceAvatarFace(props: ComponentProps<typeof SharedClaraFace>) {
  const {reducedMotion} = usePreferences()
  return <SharedClaraFace {...props} reducedMotion={reducedMotion} />
}

const greetingTags = [
  'personal.greeting.rest', 'personal.greeting.chat', 'personal.greeting.listen',
  'personal.greeting.help', 'personal.greeting.share', 'personal.greeting.hello',
] as const

export function HomeGreeting({ avatar = defaultPersonalAgentAvatarPath, color, name, inputActive = false, visible = true }: {
  avatar?: string; color?: string; name?: string; inputActive?: boolean; visible?: boolean
}) {
  const revision = usePageRevision('greetings', visible)
  const [selection, setSelection] = useState<number | string>('')
  const greeting = typeof selection === 'number' ? t(greetingTags[selection]) : selection
  const {reducedMotion} = usePreferences()
  useEffect(() => {
    const controller = new AbortController()
    if (!visible) return
    void api.getHomeGreetings({}, {signal: controller.signal, timeoutMs: webTimeouts.http_timeout}).then(({greetings, usesDefaults}) => {
      if (controller.signal.aborted) return
      const index = Math.floor(Math.random() * greetings.length)
      setSelection(current => {
        if (usesDefaults && typeof current === 'number') return current
        if (!usesDefaults && typeof current === 'string' && greetings.includes(current)) return current
        return usesDefaults && greetingTags[index] ? index : greetings[index] ?? 1
      })
    }, () => {
      if (!controller.signal.aborted) setSelection(1)
    })
    return () => controller.abort()
  }, [revision, visible])
  return <div className="home-greeting">
    <ClaraAvatar path={avatar} color={color} name={name} size="welcome-avatar" face={{interactive: true, reducedMotion, inputActive, visible}} />
    <h1 aria-hidden={!greeting}>{greeting}</h1>
  </div>
}
