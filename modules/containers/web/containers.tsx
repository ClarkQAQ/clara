import { useEffect } from 'react'
import { PanelStatus } from '../../../web/src/shared/ui/forms/panels'
import { useContainers } from './api'
import { ContainerList } from './container-list'
import type { State } from './model'
import './containers.css'

export default function Containers({snapshot, onSnapshot}: {snapshot?: State; onSnapshot: (state: State) => void}) {
  const panel = useContainers(false)
  const state = panel.data ?? snapshot
  useEffect(() => {
    if (panel.data) onSnapshot(panel.data)
  }, [panel.data, onSnapshot])
  return <>
    <PanelStatus {...panel} busy={panel.busy && !state} />
    {state && <ContainerList state={state} admin={false} refresh={() => void panel.refresh(true)} />}
  </>
}
