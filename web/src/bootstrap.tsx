import { useLocale } from './shared/i18n'
import { applyLocale, browserLocale } from './shared/i18n/locale'
import { createRoot } from 'react-dom/client'
import { ErrorProvider } from './shared/errors/error-provider'
import { Application } from './app/main'
import { ServerStatusProvider } from './shared/api/server-status'
import { readLoginReturn } from '@clara/account/web/login-return'

document.documentElement.dataset.theme = localStorage.getItem('clara.theme') || 'dark'
document.documentElement.dataset.accent = localStorage.getItem('clara.accent') || 'pink'

const viewport = window.visualViewport
if (viewport) {
  const updateViewport = () => {
    if (viewport.scale === 1 && viewport.height < window.innerHeight) {
      document.documentElement.style.setProperty('--visible-height', viewport.height + 'px')
    } else {
      document.documentElement.style.removeProperty('--visible-height')
    }
  }
  viewport.addEventListener('resize', updateViewport)
  updateViewport()
}

applyLocale(browserLocale())
const startup = readLoginReturn()

function Root() {
  useLocale()
  return <ErrorProvider>
    <ServerStatusProvider>
      <Application {...startup} />
    </ServerStatusProvider>
  </ErrorProvider>
}

createRoot(document.getElementById('root')!).render(<Root />)
