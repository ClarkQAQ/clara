import { destinations } from './module-pages'

const orderOf = (id: string) => id === 'files' ? 0 : id === 'schedule' ? 100 : destinations[id].order ?? 50
const ids = ['files', ...Object.keys(destinations), 'schedule'].sort((a, b) => orderOf(a) - orderOf(b))
export type Destination = typeof ids[number]

function isDestination(id: string): id is Destination {
  return ids.some(destination => destination === id)
}

export function sidebarDestinations(order: readonly string[], hidden: readonly string[]) {
  return {
    order: [...new Set([...order.filter(isDestination), ...ids])],
    hidden: [...new Set(hidden.filter(isDestination))],
  }
}
