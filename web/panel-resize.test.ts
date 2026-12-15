import { expect, test } from 'bun:test'
import { canvasPanel, panelLayout } from './src/panel-resize'

test('the canvas keeps its proportion across workspace changes and resets to 55%', () => {
  const main = canvasPanel(1152)
  const {width, move} = panelLayout(main)
  expect(width).toBe(634)
  const preferred = move(width, -122) / 1152
  expect(panelLayout(main, preferred).width).toBe(756)
  expect(panelLayout(canvasPanel(1440), preferred).width).toBe(945)
  expect(panelLayout(canvasPanel(860), preferred).width).toBe(500)
  expect(panelLayout(canvasPanel(1440)).width).toBe(792)
})

test('the canvas leaves both columns usable and a cancelled drag keeps the saved ratio', () => {
  const main = canvasPanel(1200)
  const {width, move} = panelLayout(main, .6)
  expect(move(width, 12)).toBe(708)
  expect(move(width, 1000)).toBe(360)
  expect(move(width, -1000)).toBe(840)
  expect(panelLayout(main, .6, 400).width).toBe(400)
  expect(panelLayout(main, .6, undefined).width).toBe(720)
})

test('the left sidebar still grows to the right and remembers pixels', () => {
  const sidebar = {side: 'left', min: 180, max: 480, defaultSize: 288, storageKey: 'clara.sidebar.width'} as const
  const {width, move} = panelLayout(sidebar)
  expect(width).toBe(288)
  expect(move(width, 12)).toBe(300)
  expect(move(width, -12)).toBe(276)
  expect(panelLayout(sidebar, 340).width).toBe(340)
  expect(panelLayout({...sidebar, max: 310}, 340).width).toBe(310)
})
