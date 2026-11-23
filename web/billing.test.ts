import { create } from '@bufbuild/protobuf'
import { expect, test } from 'bun:test'
import { createModelPriceDraft, modelPriceInput } from './src/admin-model-pricing-values'
import { billingDurationSetting, billingSettingsInput } from './src/admin-settings-values'
import { billingAmountLabel, billingBalanceLabel } from './src/billing-display'
import { ModelPriceSchema } from './src/rpc/clara/v1/models_pb'

test('旧模型价格回显区间名称，保存用户输入的名称', () => {
  const draft = createModelPriceDraft(create(ModelPriceSchema, {
    input: '1', output: '2',
    weeklySchedule: {timezone: 'UTC', rules: [{weekdays: [6, 5], allDay: true, input: '0.5', output: '1'}]},
  }))
  expect(draft.name).toBe('默认价格')
  expect(draft.rules[0].name).toBe('时段 1')

  draft.name = ' 工作日 '
  draft.rules[0].name = ' 周末优惠 '
  const input = modelPriceInput(draft)
  expect(input?.name).toBe('工作日')
  expect(input?.weeklySchedule?.rules[0]).toMatchObject({name: '周末优惠', weekdays: [5, 6]})
})

test('订阅档位保留稳定标识、多个重置周期及金额精度', () => {
  const form = new FormData()
  form.append('billingTier', 'pro')
  form.set('tier:pro:name', '专业版')
  form.set('tier:pro:duration', '30')
  form.set('tier:pro:durationUnit', 'd')
  form.append('tier:pro:window', 'short')
  form.set('tier:pro:window:short:name', '短周期')
  form.set('tier:pro:window:short:period', '5')
  form.set('tier:pro:window:short:periodUnit', 'h')
  form.set('tier:pro:window:short:amount', '0.00000000000001')
  form.append('tier:pro:window', 'weekly')
  form.set('tier:pro:window:weekly:name', '每周')
  form.set('tier:pro:window:weekly:period', '7')
  form.set('tier:pro:window:weekly:periodUnit', 'd')
  form.set('tier:pro:window:weekly:amount', '9007199254740993.50')

  expect(billingSettingsInput(form, 'USD')).toEqual({
    currency: 'USD',
    tiers: [{
      id: 'pro', name: '专业版', defaultDuration: '2592000000000000ns', unlimited: false,
      windows: [
        {id: 'short', name: '短周期', period: '18000000000000ns', amount: '0.00000000000001'},
        {id: 'weekly', name: '每周', period: '604800000000000ns', amount: '9007199254740993.50'},
      ],
    }],
  })
})

test('订阅时长必须精确到整毫秒', () => {
  const form = new FormData()
  form.set('period', '1.001')
  form.set('periodUnit', 'ms')
  expect(() => billingDurationSetting(form, 'period', '重置周期')).toThrow('重置周期须精确到整毫秒')
})

test('币种模板区分缺失、零和微额费用，保留明细金额精度', () => {
  expect(billingAmountLabel(undefined, 'USD')).toBe('—')
  expect(billingAmountLabel('0', 'USD')).toBe('$ 0')
  expect(billingAmountLabel('-0.00000000000001', 'USD')).toBe('-$ 0.00000000000001')
  expect(billingAmountLabel('0.00000000000001', 'CNY')).toBe('0.00000000000001 元')
  expect(billingAmountLabel('10', 'JPY')).toBe('10 JPY')
  expect(billingAmountLabel('10.005', '')).toBe('10.005')
})

test('余额按分四舍五入并省略末尾的零', () => {
  expect(billingBalanceLabel('99.98668168', 'CNY')).toBe('99.99 元')
  expect(billingBalanceLabel('10', 'CNY')).toBe('10 元')
  expect(billingBalanceLabel('10.500000', 'USD')).toBe('$ 10.5')
  expect(billingBalanceLabel('-9.995', 'USD')).toBe('-$ 10')
  expect(billingBalanceLabel('0.005', 'USD')).toBe('$ 0.01')
  expect(billingBalanceLabel('-0.0049', 'CNY')).toBe('0 元')
  expect(billingBalanceLabel('9007199254740993.995', 'CNY')).toBe('9007199254740994 元')
  expect(billingBalanceLabel('12.345', 'JPY')).toBe('12.35 JPY')
  expect(billingBalanceLabel(undefined, 'CNY')).toBe('—')
})
