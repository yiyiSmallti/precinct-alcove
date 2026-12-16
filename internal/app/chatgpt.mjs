// Run only in the bundled Node, separate from workspaces and tool processes.
// The only channel carrying credentials is the parent's anonymous pipes.
import { pathToFileURL } from 'node:url'
import { readFileSync } from 'node:fs'

const { openaiCodexOAuth } = await import(pathToFileURL(process.argv[1]).href)
const refresh = readFileSync(0, 'utf8')
const signal = AbortSignal.timeout(refresh ? 25000 : 300000)
const send = data => process.stdout.write(JSON.stringify(data) + '\n')
try {
  const auth = refresh
    ? await openaiCodexOAuth.refresh({ refresh }, signal)
    : await openaiCodexOAuth.login({
        signal,
        notify (event) {
          if (event.type === 'auth_url') send({ url: event.url })
        },
        async prompt ({ type }) {
          if (type === 'select') return 'browser'
          // Only accept the SDK's state-checked loopback callback. If the
          // port is busy node exits with an unsettled await (exit code 13).
          if (type === 'manual_code') return new Promise(() => {})
          throw new Error('Unsupported prompt')
        }
      }, { agentName: 'alcove' })
  send({ auth })
} catch {
  // SDK errors may contain the token endpoint's raw response.
  process.exitCode = 1
}
