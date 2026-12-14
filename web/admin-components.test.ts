import { expect, test } from 'bun:test'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { AdminEntityButton } from './src/admin-components'

test('account rows keep the identifier and omit duplicate identity lines', () => {
  const id = 'account_001'
  const email = 'alex@example.test'
  const render = (label: string, identity: string) => {
    const html = renderToStaticMarkup(createElement(AdminEntityButton, {label, detail: [identity, id], onClick() {}}))
    return html.split(/<[^>]*>/).filter(Boolean)
  }
  expect(render('Alex', email)).toEqual(['Alex', email, id])
  expect(render(email, email)).toEqual([email, id])
  expect(render('npub1private', 'npub1private')).toEqual(['npub1private', id])
  expect(render('Alex', id)).toEqual(['Alex', id])
  expect(render(id, id)).toEqual([id])
})
