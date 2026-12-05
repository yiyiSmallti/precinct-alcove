// Record only the runtime identity, even when launched with sensitive arguments.
const fs = require('node:fs')
const path = require('node:path')
const entry = process.argv[1]
if (entry && fs.existsSync(entry)) {
  const actual = fs.realpathSync(entry).split(path.sep).join('/')
  const index = fs.readFileSync(path.join(__dirname, 'index-path'), 'utf8')
  let kind = 'other'
  if (/(?:^|\/)@deepseek-ai\/dsh\/|(?:^|\/)dsh(?:\.[cm]?js)?$/i.test(actual)) kind = 'dsh'
  else if (actual === fs.realpathSync(index).split(path.sep).join('/')) kind = 'index'
  fs.appendFileSync(path.join(__dirname, 'node-starts'), kind + '\n', { mode: 0o600 })
}
