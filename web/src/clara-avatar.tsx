import { useEffect, useState } from 'react'
import { fileRequest } from './api'

export const claraAvatarPresets = [
  ['gentle', '温柔'], ['happy', '开心'], ['shy', '害羞'],
  ['surprised', '惊讶'], ['wink', '眨眼'], ['sleepy', '困困'],
].map(([id, label]) => ({path: 'preset:clara/' + id, src: '/assets/clara/' + id + '.png', label}))

export function ClaraAvatar({ path = '', color = 'blue', size = '', name = 'Clara' }: {
  path?: string; color?: string; size?: string; name?: string
}) {
  const [preview, setPreview] = useState<{path: string; url: string}>()
  const [failed, setFailed] = useState('')
  const preset = claraAvatarPresets.find(preset => preset.path === path)
  useEffect(() => {
    setFailed('')
    if (!path || preset) return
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
  }, [path, preset])
  const src = failed === path ? undefined : preset?.src ?? (preview?.path === path ? preview.url : undefined)
  return <span className={'clara-mark clara-avatar ' + size} data-color={color} data-image={!!src} role="img" aria-label={name + ' 的头像'}>
    {src && <img src={src} alt="" onError={() => setFailed(path)} />}
  </span>
}

const greetings = ['累了就靠过来歇会儿', '今天想聊点什么？', '我在，慢慢说', '有什么想做的，我陪你', '想到什么就说什么', '嗨，你来啦～']

export function HomeGreeting({ avatar, color, name }: {avatar?: string; color?: string; name?: string}) {
  const [greeting] = useState(() => greetings[Math.floor(Math.random() * greetings.length)])
  return <div className="home-greeting">
    <ClaraAvatar path={avatar} color={color} name={name} size="welcome-avatar" />
    <h1>{greeting}</h1>
  </div>
}
