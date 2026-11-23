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

test('compares retention durations across units, fractions, and microseconds', () => {
  expect(durationNanoseconds('1h30m0s')).toBe(durationNanoseconds('1.5h'))
  expect(durationNanoseconds('1500ms')).toBe(durationNanoseconds('+1.5s'))
  expect(durationNanoseconds('1us2µs3μs')).toBe(6000n)
  expect(durationNanoseconds('1.9ns')).toBe(1n)
})

test('rejects invalid or out-of-range durations and integers', () => {
  expect(durationNanoseconds('2562047h47m16.854775807s')).toBe(9223372036854775807n)
  expect(durationNanoseconds('2562047h47m16.854775808s')).toBeUndefined()
  expect(durationNanoseconds('1d')).toBeUndefined()
  expect(durationNanoseconds('0s')).toBeUndefined()
  expect(settingInteger('9007199254740993', '\u914D\u989D', 0n)).toBe(9007199254740993n)
  expect(() => settingInteger('0', '\u4E0A\u9650', 1n)).toThrow('\u4E0A\u9650\u8D85\u51FA\u8303\u56F4')
  expect(() => settingInteger('9223372036854775808', '\u4E0A\u9650', 1n)).toThrow('\u4E0A\u9650\u8D85\u51FA\u8303\u56F4')
  expect(() => settingInteger('2147483648', '\u6B63\u6587\u4E0A\u9650', 1n, 2147483647n)).toThrow('\u6B63\u6587\u4E0A\u9650\u8D85\u51FA\u8303\u56F4')
})

test('shows the largest exact duration unit and restores nanoseconds', () => {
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
    expect(durationSetting(formValue(amount, unit), 'value', '\u65F6\u957F')).toBe(`${durationNanoseconds(stored)}ns`)
  }
})

test('uses binary capacity units and preserves zero as unlimited', () => {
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
    expect(byteSizeSetting(formValue(amount, unit), 'value', '\u5BB9\u91CF')).toBe(bytes)
  }
})

test('recomputes values after unit changes and rejects fractional base units and overflow', () => {
  expect(durationSetting(formValue('1.5', 'h'), 'value', '\u65F6\u957F')).toBe('5400000000000ns')
  expect(durationSetting(formValue('1.5', 's'), 'value', '\u65F6\u957F')).toBe('1500000000ns')
  expect(durationSetting(formValue('.001', 'us'), 'value', '\u65F6\u957F')).toBe('1ns')
  expect(() => durationSetting(formValue('1.5', 'ns'), 'value', '\u65F6\u957F')).toThrow('\u65F6\u957F\u987B\u7CBE\u786E\u5230\u6574\u7EB3\u79D2')
  expect(() => durationSetting(formValue('0', 'm'), 'value', '\u65F6\u957F')).toThrow('\u65F6\u957F\u8D85\u51FA\u8303\u56F4')
  expect(() => durationSetting(formValue('999', 'us'), 'value', '\u65F6\u957F', 1_000_000n)).toThrow('\u65F6\u957F\u8D85\u51FA\u8303\u56F4')
  expect(() => durationSetting(formValue('9223372036854775808', 'ns'), 'value', '\u65F6\u957F')).toThrow('\u65F6\u957F\u8D85\u51FA\u8303\u56F4')
  expect(() => durationSetting(formValue('1', 'M'), 'value', '\u65F6\u957F')).toThrow('\u65F6\u957F\u5355\u4F4D\u65E0\u6548')

  expect(byteSizeSetting(formValue('0', 'T'), 'value', '\u5BB9\u91CF')).toBe(0n)
  expect(byteSizeSetting(formValue('0.00000095367431640625', 'M'), 'value', '\u5BB9\u91CF')).toBe(1n)
  expect(() => byteSizeSetting(formValue('0.1', 'M'), 'value', '\u5BB9\u91CF')).toThrow('\u5BB9\u91CF\u987B\u7CBE\u786E\u5230\u6574\u5B57\u8282')
  expect(() => byteSizeSetting(formValue('2', 'G'), 'value', '\u5BB9\u91CF', 1n, 2147483647n)).toThrow('\u5BB9\u91CF\u8D85\u51FA\u8303\u56F4')
  expect(() => byteSizeSetting(formValue('0', 'B'), 'value', '\u5BB9\u91CF', 1n)).toThrow('\u5BB9\u91CF\u8D85\u51FA\u8303\u56F4')
  expect(() => byteSizeSetting(formValue('9223372036854775808', 'B'), 'value', '\u5BB9\u91CF')).toThrow('\u5BB9\u91CF\u8D85\u51FA\u8303\u56F4')
  expect(() => byteSizeSetting(formValue('-1', 'B'), 'value', '\u5BB9\u91CF')).toThrow('\u5BB9\u91CF\u987B\u4E3A\u975E\u8D1F\u5341\u8FDB\u5236\u6570')
  expect(() => byteSizeSetting(formValue('', 'B'), 'value', '\u5BB9\u91CF')).toThrow('\u5BB9\u91CF\u987B\u4E3A\u975E\u8D1F\u5341\u8FDB\u5236\u6570')
})
