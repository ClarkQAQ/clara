import { destinations } from './module-pages'

const ids = ['files', ...Object.keys(destinations), 'schedule']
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
