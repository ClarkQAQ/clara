import { create } from '@bufbuild/protobuf'
import { expect, test } from 'bun:test'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { applyRuntimeModes, pickerLevels, resolveModelChoice, runtimeMode, runtimeModes } from './src/reasoning'
import { ListModelsResponseSchema } from './src/rpc/cloud/v1/models_pb'
import { TeamActivity } from './src/team-activity'

test('catalog refresh preserves the runtime independently of ordinary effort support', () => {
  const catalog = create(ListModelsResponseSchema, {
    defaultAlias: 'plain',
    models: [{alias: 'plain'}, {alias: 'reasoning', reasoningEfforts: ['low', 'high']}],
  })
  for (const mode of ['ultra', 'persistent'] as const) {
    const choice = {alias: 'reasoning', effort: 'low', runtimeMode: mode}
    expect(resolveModelChoice(choice, catalog)).toEqual(choice)
    expect(resolveModelChoice({...choice, alias: 'plain'}, catalog)).toEqual({alias: 'plain', effort: '', runtimeMode: mode})
    expect(resolveModelChoice({...choice, alias: 'removed'}, catalog)).toEqual({alias: 'plain', effort: '', runtimeMode: mode})
    expect(runtimeMode(mode)).toBe(mode)
  }
  expect(runtimeMode('high')).toBe('')
  expect(runtimeMode(undefined)).toBe('')
})

test('tier changes fall back to the first available model and clear stale effort', () => {
  const saved = {alias: 'paid', effort: 'high'}
  const allowed = create(ListModelsResponseSchema, {
    defaultAlias: 'basic', models: [{alias: 'basic', reasoningEfforts: ['high']}, {alias: 'other'}],
  })
  expect(resolveModelChoice(saved, allowed)).toEqual({alias: 'basic', effort: ''})
  expect(resolveModelChoice(saved, create(ListModelsResponseSchema))).toEqual({alias: '', effort: ''})
  expect(resolveModelChoice(saved, undefined)).toEqual(saved)
})

test('picker visibility and outgoing runtime respect both independent switches', () => {
  const catalog = create(ListModelsResponseSchema, {
    defaultAlias: 'reasoning', models: [{alias: 'reasoning', reasoningEfforts: ['low', 'high']}, {alias: 'plain'}],
  })
  expect(runtimeModes({})).toEqual({ultra: true, persistent: true})
  expect(runtimeModes({}, true)).toEqual({ultra: false, persistent: false})
  for (const ultra of [false, true]) {
    for (const persistent of [false, true]) {
      const modes = runtimeModes({showUltraMode: ultra, showPersistentMode: persistent})
      expect(modes).toEqual({ultra, persistent})
      expect(pickerLevels(catalog.models[0], modes).map(step => step.level)).toEqual(ultra ? ['low', 'high', 'ultra'] : ['low', 'high'])
      expect(pickerLevels(catalog.models[1], modes).map(step => step.level)).toEqual(ultra ? ['', 'ultra'] : persistent ? [''] : [])
      for (const mode of ['ultra', 'persistent'] as const) {
        const saved = {alias: 'reasoning', effort: 'low', runtimeMode: mode}
        const expected = {...saved, runtimeMode: modes[mode] ? mode : ''}
        expect(applyRuntimeModes(resolveModelChoice(saved, catalog), modes)).toEqual(expected)
        expect(applyRuntimeModes({...saved, alias: 'device-only'}, modes)).toEqual({...expected, alias: 'device-only'})
        const plain = resolveModelChoice({...saved, alias: 'plain'}, catalog)
        expect(applyRuntimeModes(plain, modes)).toEqual({...expected, alias: 'plain', effort: ''})
        expect(saved.runtimeMode).toBe(mode)
      }
    }
  }
})

test('team activity groups agents, retains follow-ups and resolves unfinished work on replay', () => {
  const team = (id: string, kind: string) => ({kind: 'team', text: JSON.stringify({id, name: id, kind})})
  const events = [
    team('Backend', 'started'), team('Frontend', 'started'), team('Backend', 'message'),
    team('Frontend', 'completed'), team('Backend', 'completed'),
  ]
  const render = (active: boolean) => renderToStaticMarkup(createElement(TeamActivity, {events, active}))
  expect(render(false).replace(/<[^>]*>/g, '')).toContain('Backend和Frontend')
  expect(render(false)).toContain('已向 Backend 发送消息')
  expect(render(false)).toContain('Backend 已完成')
  events.push(team('Backend', 'followup'))
  expect(render(true)).toContain('协作中')
  expect(render(false)).toContain('已中断')
  events.push(team('Backend', 'completed'), {kind: 'runtime', text: '{"phase":"passed"}'})
  expect(render(false)).toContain('复验通过')
  expect(render(false)).not.toContain('已中断')
})
