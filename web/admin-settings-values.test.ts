import { expect, test } from 'bun:test'
import {
  byteSizeInputValue, byteSizeSetting, durationInputValue, durationNanoseconds, durationSetting, settingInteger,
} from './src/admin-settings-values'

function formValue(amount: string, unit: string) {
  const form = new FormData()
  form.set('value', amount)
  form.set('valueUnit', unit)
  return form
}

test('保留时长比较可处理多单位、分数和微秒', () => {
  expect(durationNanoseconds('1h30m0s')).toBe(durationNanoseconds('1.5h'))
  expect(durationNanoseconds('1500ms')).toBe(durationNanoseconds('+1.5s'))
  expect(durationNanoseconds('1us2µs3μs')).toBe(6000n)
  expect(durationNanoseconds('1.9ns')).toBe(1n)
})

test('输入校验拒绝无效或越界的时长与整数', () => {
  expect(durationNanoseconds('2562047h47m16.854775807s')).toBe(9223372036854775807n)
  expect(durationNanoseconds('2562047h47m16.854775808s')).toBeUndefined()
  expect(durationNanoseconds('1d')).toBeUndefined()
  expect(durationNanoseconds('0s')).toBeUndefined()
  expect(settingInteger('9007199254740993', '配额', 0n)).toBe(9007199254740993n)
  expect(() => settingInteger('0', '上限', 1n)).toThrow('上限超出范围')
  expect(() => settingInteger('9223372036854775808', '上限', 1n)).toThrow('上限超出范围')
  expect(() => settingInteger('2147483648', '正文上限', 1n, 2147483647n)).toThrow('正文上限超出范围')
})

test('时长按最大可精确表示的单位回显并还原成纳秒', () => {
  const examples = [
    ['168h0m0s', '7', 'd'],
    ['36h0m0s', '1.5', 'd'],
    ['1h1m', '61', 'm'],
    ['1500ms', '1.5', 's'],
    ['1.23456789s', '1234567.89', 'us'],
    ['999ns', '999', 'ns'],
    ['2562047h47m16.854775807s', '9223372036854775.807', 'us'],
  ]
  for (const [stored, amount, unit] of examples) {
    expect(durationInputValue(stored)).toEqual({amount, unit})
    expect(durationSetting(formValue(amount, unit), 'value', '时长')).toBe(`${durationNanoseconds(stored)}ns`)
  }
})

test('容量使用 1024 进制，精确回显容量和不限额度的零', () => {
  const examples = [
    {bytes: 0n, amount: '0', unit: 'B'},
    {bytes: 1536n, amount: '1536', unit: 'B'},
    {bytes: 1_572_864n, amount: '1.5', unit: 'M'},
    {bytes: 1_048_577n, amount: '1048577', unit: 'B'},
    {bytes: 1n << 30n, amount: '1', unit: 'G'},
    {bytes: 1n << 40n, amount: '1', unit: 'T'},
    {bytes: 9223372036854775807n, amount: '9223372036854775807', unit: 'B'},
  ]
  for (const {bytes, amount, unit} of examples) {
    expect(byteSizeInputValue(bytes)).toEqual({amount, unit})
    expect(byteSizeSetting(formValue(amount, unit), 'value', '容量')).toBe(bytes)
  }
})

test('单位变更按填写数值重新换算并拒绝非整基础单位和越界值', () => {
  expect(durationSetting(formValue('1.5', 'h'), 'value', '时长')).toBe('5400000000000ns')
  expect(durationSetting(formValue('1.5', 's'), 'value', '时长')).toBe('1500000000ns')
  expect(durationSetting(formValue('.001', 'us'), 'value', '时长')).toBe('1ns')
  expect(() => durationSetting(formValue('1.5', 'ns'), 'value', '时长')).toThrow('时长须精确到整纳秒')
  expect(() => durationSetting(formValue('0', 'm'), 'value', '时长')).toThrow('时长超出范围')
  expect(() => durationSetting(formValue('999', 'us'), 'value', '时长', 1_000_000n)).toThrow('时长超出范围')
  expect(() => durationSetting(formValue('9223372036854775808', 'ns'), 'value', '时长')).toThrow('时长超出范围')
  expect(() => durationSetting(formValue('1', 'M'), 'value', '时长')).toThrow('时长单位无效')

  expect(byteSizeSetting(formValue('0', 'T'), 'value', '容量')).toBe(0n)
  expect(byteSizeSetting(formValue('0.00000095367431640625', 'M'), 'value', '容量')).toBe(1n)
  expect(() => byteSizeSetting(formValue('0.1', 'M'), 'value', '容量')).toThrow('容量须精确到整字节')
  expect(() => byteSizeSetting(formValue('2', 'G'), 'value', '容量', 1n, 2147483647n)).toThrow('容量超出范围')
  expect(() => byteSizeSetting(formValue('0', 'B'), 'value', '容量', 1n)).toThrow('容量超出范围')
  expect(() => byteSizeSetting(formValue('9223372036854775808', 'B'), 'value', '容量')).toThrow('容量超出范围')
  expect(() => byteSizeSetting(formValue('-1', 'B'), 'value', '容量')).toThrow('容量须为非负十进制数')
  expect(() => byteSizeSetting(formValue('', 'B'), 'value', '容量')).toThrow('容量须为非负十进制数')
})
