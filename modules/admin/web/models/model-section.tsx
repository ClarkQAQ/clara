import type { ReactNode, Ref } from 'react'
import { SettingsDisclosure } from '../../../../web/src/shared/ui/forms/settings-components'

export function ModelSection({ title, children, ref }: {
  title: string; children: ReactNode; ref?: Ref<HTMLDivElement>
}) {
  return <SettingsDisclosure title={title} className="model-section">
    <div className="config-advanced-fields" ref={ref} onInvalidCapture={event => {
      event.currentTarget.closest('details')?.setAttribute('open', '')
    }}>{children}</div>
  </SettingsDisclosure>
}
