import assert from 'node:assert/strict'
import test from 'node:test'
import { age, byteUnit, durationUnit, number, usage, withUnit } from './format.ts'

test('numbers keep three digits', () => {
  assert.deepEqual([0, 0.001, 0.256, 1.5, 12.34, 123.4, 12345].map(number), ['0', '< 0.01', '0.26', '1.5', '12.3', '123', '12,345'])
})

test('units', () => {
  assert.equal(withUnit(1536, byteUnit(1536)), '1.5 KiB')
  assert.equal(withUnit(1023, byteUnit(1023)), '1,023 B')
  assert.equal(withUnit(250, durationUnit(250)), '250 ms')
  assert.equal(withUnit(250, durationUnit(2500)), '0.25 s')
  assert.equal(usage(4 * 1024 ** 3, 8 * 1024 ** 3), '4 of 8 GiB')
})

test('ages', () => {
  assert.deepEqual([-5, 59_000, 60_000, 3_599_000, 3_600_000, 47 * 3_600_000, 72 * 3_600_000].map(age), ['0 s', '59 s', '1 min', '59 min', '1 h', '47 h', '3 days'])
})
