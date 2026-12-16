import { create, toJsonString } from '@bufbuild/protobuf'
import { expect, test } from 'bun:test'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { channelCredentials, channelModels, selectModels } from './src/admin-channel-values'
import { CredentialLine } from './src/credential-line'
import { ModelChannelSchema } from './src/rpc/cloud/v1/models_pb'

test('channel protocols follow the channel unless a selected model has a valid override', () => {
  const protocols = ['responses', 'completions']
  const selected = channelModels(['alpha', 'beta', 'alpha', 'gamma'], protocols, {
    alpha: 'completions', beta: '', gamma: 'invalid', removed: 'responses',
  })
  expect(selected.models).toEqual(['alpha', 'beta', 'gamma'])
  expect(selected.modelProtocols.overrides).toEqual({alpha: 'completions'})
  const deleted = channelModels(['beta', 'gamma'], protocols, selected.modelProtocols.overrides)
  expect(deleted.modelProtocols.overrides).toEqual({})
  const single = channelModels(selected.models, ['completions'], selected.modelProtocols.overrides)
  expect(single.modelProtocols.overrides).toEqual({})
  const restored = channelModels(single.models, protocols, single.modelProtocols.overrides)
  expect(restored.modelProtocols.overrides).toEqual({})
  expect(JSON.parse(toJsonString(ModelChannelSchema, create(ModelChannelSchema, restored))).modelProtocols).toEqual({})
})

test('batch model selection preserves choices across pages and searches', () => {
  const first = selectModels(new Set(), ['alpha', 'beta'], true)
  const second = selectModels(first, ['gamma', 'delta'], true)
  const filtered = selectModels(second, ['beta', 'gamma'], false)
  expect([...filtered]).toEqual(['alpha', 'delta'])
  expect([...first]).toEqual(['alpha', 'beta'])
  expect([...selectModels(filtered, ['alpha'], true)]).toEqual(['alpha', 'delta'])
})

test('channel writes preserve untouched credentials and distinguish explicit empty values', () => {
  const credentials = channelCredentials([
    {id: 'saved', name: 'Renamed', enabled: true, stored: true},
    {id: 'cleared', name: 'Cleared', enabled: false, stored: true, value: ''},
    {id: '', name: 'Added', enabled: true, stored: false, value: 'new-key'},
  ], [
    {name: 'X-Original', stored: true},
    {name: 'X-Updated', stored: true, value: 'updated'},
    {name: 'X-Empty', stored: false},
  ])
  const result = JSON.parse(toJsonString(ModelChannelSchema, create(ModelChannelSchema, credentials)))
  expect(result.keys[0]).toEqual({id: 'saved', name: 'Renamed', enabled: true})
  expect(result.keys[1].secret).toBe('')
  expect(result.keys[2].secret).toBe('new-key')
  expect(result.headers).toEqual([{name: 'X-Original'}, {name: 'X-Updated', value: 'updated'}, {name: 'X-Empty', value: ''}])
})

test('stored credentials are visible and a late read keeps the edited draft', () => {
  for (const kind of ['密钥', '请求头'] as const) {
    const render = (value?: string) => renderToStaticMarkup(createElement(CredentialLine, {
      kind, draft: {name: 'Example', value, stored: true}, storedValue: 'original', change() {}, remove() {},
    }))
    expect(render()).toContain('value="original"')
    expect(render()).not.toContain('type="password"')
    expect(render()).not.toContain('显示' + kind)
    expect(render('replacement')).toContain('value="replacement"')
    expect(render('')).not.toContain('original')
  }
})
