import { PanelStatus } from '../../shared/ui/forms/panels'
import { useContainers } from './api'
import { ContainerList } from './container-list'
import './containers.css'

export default function Containers() {
  const panel = useContainers(false)
  return <>
    <PanelStatus {...panel} />
    {panel.data && <ContainerList state={panel.data} admin={false} refresh={() => void panel.refresh(true)} />}
  </>
}
