// Run only in the bundled Node, separate from workspaces and tool processes.
// The only channel carrying credentials is the parent's anonymous pipes.
import { pathToFileURL } from 'node:url'

const modulePath = process.argv[1]
const provider = process.argv[2]
const send = data => process.stdout.write(JSON.stringify(data) + '\n')

try {
  const mod = await import(pathToFileURL(modulePath).href)
  const oauth = provider === 'Claude' ? mod.anthropicOAuth : mod.openaiCodexOAuth
  if (!oauth || typeof oauth.login !== 'function') throw Error('Missing OAuth provider')
  const auth = await oauth.login({
    signal: AbortSignal.timeout(300000),
    notify (event) {
      if (event?.type === 'auth_url' && typeof event.url === 'string') send({ url: event.url })
    },
    async prompt ({ type }) {
      if (type === 'select') return 'browser'
      // Only accept the SDK's state-checked loopback callback. Without a
      // callback server the SDK would wait for pasted input forever.
      if (type === 'manual_code') return new Promise(() => {})
      throw Error('Unsupported prompt')
    }
  }, provider === 'Codex' ? { agentName: 'alcove' } : undefined)
  if (!auth || typeof auth.access !== 'string' || typeof auth.refresh !== 'string' || !auth.access || !auth.refresh) {
    throw Error('Invalid login result')
  }
  send({ auth: {
    access: auth.access,
    refresh: auth.refresh,
    expires: typeof auth.expires === 'number' ? auth.expires : 0,
    accountId: typeof auth.accountId === 'string' ? auth.accountId : ''
  } })
} catch {
  // SDK errors may contain the token endpoint's raw response.
  process.exitCode = 1
}
