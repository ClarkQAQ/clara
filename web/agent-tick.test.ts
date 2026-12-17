import { create, toJson } from '@bufbuild/protobuf'
import { expect, test } from 'bun:test'
import { reasonMessage } from './src/errors'
import { ListAgentTicksResponseSchema } from './src/rpc/cloud/v1/integrations_pb'
import { RuntimeSettingsPatchSchema } from './src/rpc/cloud/v1/runtime_settings_pb'

const [{runtimePatch}, {tickSchedule}] = await (async () => {
  const location = Object.getOwnPropertyDescriptor(globalThis, 'location')
  Object.defineProperty(globalThis, 'location', {value: new URL('http://localhost'), configurable: true})
  try {
    return await Promise.all([import('./src/admin-runtime-settings'), import('./src/agent-tick')])
  } finally {
    if (location) Object.defineProperty(globalThis, 'location', location)
    else Reflect.deleteProperty(globalThis, 'location')
  }
})()

test('runtime settings serialize explicit SSH and heartbeat switches while keeping the interval editable', () => {
  const form = new FormData()
  const values = {
    registration: 'on', maxConcurrentTurns: '8', quotaConcurrentTurns: '4',
    tickInterval: '1.5', tickIntervalUnit: 'h', maxFileBytes: '32', maxFileBytesUnit: 'M',
    trashRetention: '7', trashRetentionUnit: 'd',
  }
  for (const [name, value] of Object.entries(values)) form.set(name, value)
  const patch = runtimePatch(form)
  expect(patch.account).toStrictEqual({registration: true, sshEnabled: false, nostrAdmission: undefined})
  const disabled = create(RuntimeSettingsPatchSchema, patch)
  expect(toJson(RuntimeSettingsPatchSchema, disabled)).toMatchObject({account: {sshEnabled: false}, agent: {tickEnabled: false, tickInterval: '5400000000000ns'}})
  form.set('tickIntervalUnit', 'ms')
  form.set('tickInterval', '0.999')
  expect(() => runtimePatch(form)).toThrow('心跳间隔超出范围')
  form.set('tickInterval', '1')
  form.set('tickEnabled', 'on')
  form.set('sshEnabled', 'on')
  expect(runtimePatch(form).account.sshEnabled).toBe(true)
  expect(runtimePatch(form).agent).toMatchObject({tickEnabled: true, tickInterval: '1000000ns'})
  expect(reasonMessage('duration_invalid', {field: 'tick_interval'})).toBe('心跳间隔须为带单位的正数')
  expect(reasonMessage('settings_tick_interval_invalid')).toBe('心跳间隔至少为 1 毫秒')
})

test('activity distinguishes disabled heartbeats from paused agents and finishing runs', () => {
  const status = create(ListAgentTicksResponseSchema, {nextAt: 123n})
  expect(tickSchedule(status)).toEqual({state: '等待执行', nextAt: 123n})
  expect(tickSchedule({...status, paused: true})).toEqual({state: '已暂停', nextAt: 0n})
  expect(tickSchedule({...status, running: true})).toEqual({state: '执行中', nextAt: 0n})
  expect(tickSchedule({...status, disabled: true, paused: true})).toEqual({state: '已停用', nextAt: 0n})
  expect(tickSchedule({...status, disabled: true, running: true})).toEqual({state: '已停用（本次执行中）', nextAt: 0n})
})
