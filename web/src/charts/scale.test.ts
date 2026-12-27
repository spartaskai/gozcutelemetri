import assert from 'node:assert/strict'
import test from 'node:test'
import { mean, peak, runs, sum, timeTicks, valueTicks } from './scale.ts'

test('value ticks are round and cover the maximum', () => {
  assert.deepEqual(valueTicks(100), [0, 25, 50, 75, 100])
  assert.deepEqual(valueTicks(7), [0, 2, 4, 6, 8])
  assert.deepEqual(valueTicks(0), [0, 1])
  for (const max of [0.0003, 0.12, 1, 3.3, 99.9, 101, 12345, 6e11]) {
    const ticks = valueTicks(max)
    assert.ok((ticks.at(-1) ?? 0) >= max * 0.999 && ticks.length >= 3 && ticks.length <= 6, `${max}: ${ticks}`)
  }
})

test('time ticks fall on round local times', () => {
  const istanbul = () => 3 * 3600
  const from = Date.UTC(2026, 2, 1, 9, 7) / 1000
  assert.deepEqual(timeTicks(from, from + 3600, 6, istanbul).map((t) => new Date(t * 1000).toISOString().slice(11, 16)), [
    '09:10', '09:20', '09:30', '09:40', '09:50', '10:00',
  ])
  const days = timeTicks(from, from + 7 * 86400, 8, istanbul)
  assert.equal(days.length, 7)
  assert.ok(days.every((t) => (t + 3 * 3600) % 86400 === 0))
})

test('time ticks stay on midnight when the clocks change', () => {
  const change = Date.UTC(2026, 2, 29, 1) / 1000
  const berlin = (t: number) => (t < change ? 3600 : 7200)
  const days = timeTicks(change - 2 * 86400, change + 2 * 86400, 5, berlin)
  assert.deepEqual(days.map((t) => (t + berlin(t)) % 86400), [0, 0, 0, 0])
})

test('a missing value ends a run', () => {
  assert.deepEqual(runs([null, 1, 2, null, 0, null]), [[[1, 1], [2, 2]], [[4, 0]]])
  assert.deepEqual(runs([null]), [])
})

test('missing values are left out, not counted as zero', () => {
  assert.equal(mean([null, 2, 4]), 3)
  assert.equal(mean([null]), null)
  assert.equal(peak([null, -1]), -1)
  assert.deepEqual(sum([[1, null, null], [2, 3, null]], 3), [3, 3, null])
})
