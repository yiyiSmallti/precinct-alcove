// Property tests for the bridge's DSML repair. Run: cd bridge && node --test
// (fast-check is a devDependency; npm pack ships only lib/index.js).
import { test } from 'node:test'
import assert from 'node:assert/strict'
import fc from 'fast-check'
import { leakedDsml, repairDsmlArguments } from './index.js'

const M = '｜DSML｜'
// Ordinary text: may hold <, >, quotes, the word parameter, but no marker.
const text = fc.array(fc.constantFrom('cd /app && make', ' ', '\n', '<b>', 'a > b', '"x"', 'parameter', '你好', '|DSML|', '='), { maxLength: 4 }).map(a => a.join(''))
const sp = fc.constantFrom('', ' ')
const pname = fc.constantFrom('command', 'path', 'description', 'x')

// A DSML document written as content: function_calls > invoke > parameter,
// every tag closed, spacing as models and docs write it.
const param = fc.tuple(sp, pname, text, sp).map(([s, n, v, s2]) => `<${s}${M}${s}parameter name="${n}" string="true">${v}</${s2}${M}${s2}parameter>`)
const invoke = fc.tuple(sp, fc.array(param, { maxLength: 3 }), text).map(([s, ps, t]) => `<${s}${M}invoke name="bash">${t}${ps.join('\n')}</${s}${M}invoke>`)
const doc = fc.tuple(sp, fc.array(invoke, { maxLength: 2 })).map(([s, is]) => `<${s}${M}function_calls>\n${is.join('\n')}\n</${s}${M}function_calls>`)

// bf94b49: DSML written on purpose (a parser fixture, protocol notes) is a
// value like any other; repair touches only markup that is out of place.
test('TestProp_WellFormedDsmlIsLeftAlone', () => {
  fc.assert(fc.property(text, fc.array(doc, { minLength: 1, maxLength: 2 }), text, pname, (before, docs, after, key) => {
    const value = before + docs.join('\n') + after
    assert.equal(leakedDsml(value), false, value)
    assert.equal(repairDsmlArguments({ [key]: value, other: 'keep' }), undefined, value)
  }))
})

// e63d2b7 (and kept by bf94b49): a value that swallowed the rest of its call
// (its own closing tag, however mangled, then the next parameters) is cut at
// the first tag and the parameters that followed come back, existing
// arguments untouched.
test('TestProp_LeakedParametersAreRestored', () => {
  const plain = fc.array(fc.constantFrom('make', ' && ', 'ls -la', '"q"', '你好', 'a>b'), { minLength: 1, maxLength: 4 }).map(a => a.join(''))
  const close = fc.constantFrom(`</${M}parameter>`, `</${M} parameter>`, `</ ${M}parameter>`, `</${M} parameter`)
  const next = fc.uniqueArray(fc.tuple(fc.constantFrom('description', 'timeout', 'path'), plain), { selector: ([n]) => n, maxLength: 3 })
  fc.assert(fc.property(plain, close, next, (cmd, end, rest) => {
    const value = cmd + end + '\n' + rest.map(([n, v]) => `<${M}parameter name="${n}" string="true">${v}</${M}parameter>`).join('\n') + `\n</${M}invoke>`
    const out = repairDsmlArguments({ command: value, keep: 1 })
    assert.ok(out, value)
    assert.equal(out.command, cmd)
    assert.equal(out.keep, 1)
    // trailing whitespace before the next tag is the markup's, not the value's
    for (const [n, v] of rest) assert.equal(out[n], v.replace(/\s+$/, ''), `${n} from ${value}`)
  }))
})
