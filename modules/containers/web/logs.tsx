import { useRef } from 'react'
import { t } from '../../../web/src/shared/i18n'
import { Dialog } from '../../../web/src/shared/ui/dialog'
import { PanelStatus, usePanel } from '../../../web/src/shared/ui/forms/panels'
import { action } from './api'
import type { Container } from './model'

export function Logs({item, admin, close}: {item: Container; admin: boolean; close: () => void}) {
  const last = useRef({text: '', offset: 0})
  const panel = usePanel(async signal => {
    const {offset} = last.current
    const {text, next} = await action<{text: string; next: number}>(admin, 'logs', item.id, {offset}, signal)
    if (!signal.aborted) last.current = {text: last.current.text + (text ?? ''), offset: next}
    return {text: last.current.text, more: next > offset}
  }, item.id)
  return <Dialog title={item.name + ' · ' + t('container.logs')} close={close} className="container-files"
    headerActions={<button type="button" className="chip" disabled={panel.busy} onClick={() => void panel.refresh()}>
      {t(panel.data?.more ? 'container.logMore' : 'common.refresh')}
    </button>}>
    <PanelStatus {...panel} />
    {panel.data && <pre tabIndex={0} className="container-log">{panel.data.text || t('shared.empty')}</pre>}
  </Dialog>
}
