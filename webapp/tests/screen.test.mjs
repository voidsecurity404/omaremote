// The screens are captured from Claude Code 2.1.358, 48 columns wide.
import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import { readScreen, sameAsk } from '../src/claudeScreen.ts'

const read = n => readScreen(fs.readFileSync(new URL(`screens/${n}.txt`, import.meta.url), 'utf8').split('\n'))
const labels = n => read(n).ask?.options.map(o => `${o.n} ${o.label}`)

test('permission', () => {
  const { ask } = read('bash.ask')
  assert.equal(ask.title, 'Do you want to proceed?')
  assert.deepEqual(ask.options.map(o => o.n), [1, 2, 3, 4])
  assert.deepEqual([ask.options[0].label, ask.options[3].label], ['Yes', 'No'])
  assert.equal(ask.options[1].label, 'Yes, and always allow access to')
  assert.equal(ask.detail, 'Bash command\nCreate hello.txt and list directory contents\ntouch hello.txt && ls -la')
  assert.match(read('edit.ask').ask.detail, /notes\.txt[^]*Third note/)
  assert.equal(ask.at, 0)
  assert.equal(read('bash.down').ask.at, 1)
  assert.ok(sameAsk(ask, read('bash.down').ask))
  assert.ok(!sameAsk(ask, read('edit.ask').ask))
  assert.equal(read('edit.ask').ask.options.length, 3)
  assert.equal(read('plan.ask').ask.options[1].label, 'No')
})
test('a question without numbers', () => {
  const { ask } = read('bash.0')
  assert.deepEqual(labels('bash.0'), ['0 No, exit', '0 Yes, I trust this folder'])
  assert.equal(ask.at, 0)
})
test('questions with several answers', () => {
  assert.deepEqual(labels('ask.ask'), ['1 Red', '2 Green', '3 Blue', '4 Type something else'])
  assert.equal(read('ask.ask').ask.options[0].hint, 'Choose red')
  const { ask } = read('multi.b')
  assert.deepEqual(ask.options.map(o => o.checked), [true, false, false, undefined])
  assert.equal(ask.options[3].label, 'Submit')
})
test('a text field is open: digits would be typed into it', () => {
  const { ask } = read('ask.other')
  assert.ok(ask.enter)
  assert.equal(ask.at, 2)
})
test('choosing a model', () => {
  const { ask } = read('cmds.model')
  assert.ok(ask.enter)
  assert.ok(ask.options.some(o => o.label === 'Haiku 5.5'))
})
test('nothing asked', () => {
  assert.deepEqual(read('busy.a'), { working: true, ask: null })
  for (const n of ['busy.b', 'busy.c', 'cmds.rewind', 'cmds.context']) assert.deepEqual(read(n), { working: false, ask: null }, n)
  assert.deepEqual(readScreen([]), { working: false, ask: null })
  // Text about questions is not a question.
  assert.equal(readScreen(['❯ 1. Yes', '  2. No', 'esc to cancel', '', '────────', '❯ ', '────────', '  ? for shortcuts']).ask, null)
})
