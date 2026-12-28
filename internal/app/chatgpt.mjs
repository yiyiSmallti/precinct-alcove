// Run only in the bundled Node, separate from workspaces and tool processes.
// The only channel carrying credentials is the parent's anonymous pipes.
import { pathToFileURL } from 'node:url'
import { readFileSync } from 'node:fs'

import { registerHooks } from 'node:module'

// pi-ai 1.8 has no page option. Replace only its two presentation functions
// in this short-lived process, keeping the SDK's callback server and PKCE.
function callbackPage (ok) {
  const title = ok ? '已收到 ChatGPT 授权' : 'ChatGPT 授权未完成'
  const message = ok ? '请返回 Alcove 查看连接结果。现在可以关闭此页。' : '请返回 Alcove 重新登录。'
  return `<!doctype html><html lang="zh-CN"><head>
    <meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
    <meta name="referrer" content="no-referrer">
    <meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; base-uri 'none'">
    <title>${title} · Alcove</title>
    <script>history.replaceState(null, '', location.pathname)</script>
    <style>
      :root{color-scheme:light dark}
      body{margin:0;display:grid;place-items:center;min-height:100svh;font:16px/1.6 system-ui,sans-serif;text-align:center}
      main{padding:24px}svg{width:56px;display:block;margin:0 auto 12px}
      strong{font-size:18px}h1{font-size:clamp(22px,5vw,28px);margin:24px 0 8px}
      p{opacity:.75;margin:0}
    </style></head><body><main>
    <svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 72 72"><rect width="72" height="72" rx="18" fill="#172027"/><g transform="translate(17 17.5) scale(1.58333)" fill="none" stroke="#FCFDFD" stroke-linecap="round" stroke-linejoin="round"><path d="M7.7 20.5v-9.3a4.3 4.3 0 0 1 8.6 0v9.3z" fill="#FCFDFD" fill-opacity=".13" stroke="none"/><path d="M5.5 20.5V11a6.5 6.5 0 0 1 13 0v9.5M3 20.5h18" stroke-width="1.35"/><path d="M7.7 20.5v-9.3a4.3 4.3 0 0 1 8.6 0v9.3M12 4.5v2.4M7.4 6.4l1.56 1.76M16.6 6.4l-1.56 1.76" stroke-width=".8"/><circle cx="12" cy="15.6" r="2.7" fill="#7AAEE4" fill-opacity=".22" stroke="none"/><circle cx="12" cy="15.6" r="1.55" fill="#7AAEE4" stroke="none"/><circle cx="9.9" cy="12.9" r=".5" fill="#7AAEE4" stroke="none"/><circle cx="14.2" cy="12.3" r=".42" fill="#7AAEE4" stroke="none"/><circle cx="12.7" cy="10.5" r=".34" fill="#7AAEE4" stroke="none"/></g></svg>
    <strong>Alcove</strong><h1>${title}</h1><p>${message}</p>
    </main></body></html>`
}

const secret = readFileSync(0, 'utf8')
if (!secret) {
  registerHooks({
    load (url, context, nextLoad) {
      if (!url.endsWith('/@earendil-works/pi-ai/dist/utils/oauth-page.js')) return nextLoad(url, context)
      return {
        format: 'module',
        shortCircuit: true,
        source: `export const oauthSuccessHtml = () => ${JSON.stringify(callbackPage(true))}
                 export const oauthErrorHtml = () => ${JSON.stringify(callbackPage(false))}`
      }
    }
  })
}

const { openaiCodexOAuth } = await import(pathToFileURL(process.argv[1]).href)
const signal = AbortSignal.timeout(secret ? 25000 : 300000)
const send = data => process.stdout.write(JSON.stringify(data) + '\n')
// Use the same ChatGPT workspace and proxy as Index. Only forward model
// metadata, never the JWT claims or a server error body.
async function listModels (access) {
  const claims = JSON.parse(Buffer.from(access.split('.')[1], 'base64url').toString())
  const account = claims['https://api.openai.com/auth']?.chatgpt_account_id
  if (typeof account !== 'string' || !account) throw Error('Missing account')
  // Codex catalog protocol version, independent of Alcove's release number.
  const response = await fetch('https://chatgpt.com/backend-api/codex/models?client_version=0.178.0', {
    signal,
    redirect: 'error',
    headers: { Authorization: 'Bearer ' + access, 'ChatGPT-Account-Id': account, originator: 'alcove' }
  })
  if (!response.ok) throw Error('Catalog unavailable')
  const { models } = await response.json()
  return models.filter(m => m.visibility === 'list' && typeof m.slug === 'string')
    .map(({ slug, context_window, max_context_window, supported_reasoning_levels }) => ({
      id: slug, context_window, max_context_window, supported_reasoning_levels
    }))
}

async function authenticate (refresh) {
  return refresh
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
}

try {
  if (process.argv[2] === 'models') send(await listModels(secret))
  else send({ auth: await authenticate(secret) })
} catch {
  // SDK errors may contain the token endpoint's raw response.
  process.exitCode = 1
}
