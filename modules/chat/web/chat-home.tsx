import type { ReactNode } from 'react'
import { HomeGreeting } from '@clara/personal-agent/web/clara-avatar'

type ChatHomeProps = {
  avatar?: string
  color?: string
  name: string
  inputActive?: boolean
  visible?: boolean
  greetingVisit?: number
  children: ReactNode
}

export function ChatHome({children, greetingVisit, ...greeting}: ChatHomeProps) {
  return <section className="home">
    {greetingVisit !== undefined && <HomeGreeting key={greetingVisit} {...greeting} />}
    <div className="home-compose">{children}</div>
  </section>
}
