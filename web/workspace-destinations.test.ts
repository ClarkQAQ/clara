import { expect, test } from 'bun:test'
import { sidebarDestinations } from './src/sidebar-destination-preferences'

test('sidebar preferences omit old categories and preserve supported order and visibility', () => {
  expect(sidebarDestinations(
    ['schedule', 'skills', 'files', 'stickers', 'schedule', 'memory', 'legacy'],
    ['memory', 'files', 'stickers', 'files', 'skills'],
  )).toEqual({
    order: ['schedule', 'files', 'reminders'],
    hidden: ['files'],
  })
})

test('workspace destinations start visible and remain available when all are hidden', () => {
  expect(sidebarDestinations([], [])).toEqual({
    order: ['files', 'reminders', 'schedule'],
    hidden: [],
  })
  expect(sidebarDestinations(['reminders'], ['schedule', 'files', 'reminders']).hidden).toEqual([
    'schedule', 'files', 'reminders',
  ])
})
