import { t } from '../../../../web/src/shared/i18n'
import type { ComponentType } from 'react'
import './library-assets.css'

export function Empty({ icon: Icon, title }: {icon: ComponentType; title: string}) {
  return <div className="library-empty"><Icon /><h2>{title}</h2></div>
}

export function Loading({ failed, retry }: {failed: boolean; retry: () => void}) {
  return failed ? <button type="button" className="chip library-load" onClick={retry}>{t('library.reload')}</button> :
    <p className="subtle library-load" role="status">{t('library.loading')}</p>
}
