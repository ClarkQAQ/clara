import { useEffect, useState, type ComponentProps } from 'react'
import { api } from '../../shared/api/api'
import { fileRequest } from '../../shared/api/transfers'
import { ClaraFace } from './face/clara-face'
import { SharedClaraFace } from './face/clara-face-shared'
import { defaultPersonalAgentName } from './personal-agent-name'
import { usePreferences } from '../../shared/preferences/preferences-context'

export const defaultPersonalAgentAvatarPath = 'preset:clara/face'
const personalAgentPresetPrefix = 'preset:personal-agent/'

export const personalAgentAvatarPresets = [
  { path: defaultPersonalAgentAvatarPath, src: '', label: '动态' },
  ...[
    ['star', '星星'], ['moon', '月牙'], ['cloud', '云朵'], ['flower', '花朵'],
    ['rabbit', '兔耳'], ['cat', '猫耳'], ['headphones', '耳机'], ['glasses', '眼镜'],
  ].map(([id, label]) => ({ path: personalAgentPresetPrefix + id, src: '/assets/personal-agent/' + id + '.png', label })),
]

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
    {shared ? <WorkspaceAvatarFace label={name + ' 的头像'} {...face} primary={shared === 'primary'} />
      : <ClaraFace label={name + ' 的头像'} {...face} />}
  </span>
  return <span className={'clara-mark clara-avatar ' + size} data-color={color} data-image={!!src}
    data-transparent={!!src && !previewURL && path.startsWith(personalAgentPresetPrefix)}
    role="img" aria-label={name + ' 的头像'} aria-hidden={decorative}>
    {src && <img src={src} alt="" onError={() => setFailed(src)} />}
  </span>
}

function WorkspaceAvatarFace(props: ComponentProps<typeof SharedClaraFace>) {
  const {reducedMotion} = usePreferences()
  return <SharedClaraFace {...props} reducedMotion={reducedMotion} />
}

const fallbackGreeting = '今天想聊点什么？'

export function HomeGreeting({ avatar = defaultPersonalAgentAvatarPath, color, name, inputActive = false, visible = true }: {
  avatar?: string; color?: string; name?: string; inputActive?: boolean; visible?: boolean
}) {
  const [greeting, setGreeting] = useState('')
  const {reducedMotion} = usePreferences()
  useEffect(() => {
    const controller = new AbortController()
    void api.getHomeGreetings({}, {signal: controller.signal, timeoutMs: 5000}).then(({greetings}) => {
      if (controller.signal.aborted) return
      setGreeting(greetings[Math.floor(Math.random() * greetings.length)] ?? fallbackGreeting)
    }, () => {
      if (!controller.signal.aborted) setGreeting(fallbackGreeting)
    })
    return () => controller.abort()
  }, [])
  return <div className="home-greeting">
    <ClaraAvatar path={avatar} color={color} name={name} size="welcome-avatar" face={{interactive: true, reducedMotion, inputActive, visible}} />
    <h1 aria-hidden={!greeting}>{greeting}</h1>
  </div>
}
