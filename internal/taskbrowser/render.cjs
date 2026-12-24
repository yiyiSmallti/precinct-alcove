const fs = require('node:fs')
const lines = require('node:readline').createInterface({ input: process.stdin })[Symbol.asyncIterator]()
const send = value => process.stdout.write(JSON.stringify(value) + '\n')
const receive = async () => {
  const line = await lines.next()
  return line.done ? null : JSON.parse(line.value)
}
const origin = 'https://task.invalid'
const policy = [
  "default-src 'self' data: blob:", "script-src 'self' 'unsafe-inline' 'unsafe-eval' blob:",
  "style-src 'self' 'unsafe-inline'", "connect-src 'self'", "object-src 'none'",
  "base-uri 'self'", "form-action 'self'", "worker-src 'none'",
  'sandbox allow-same-origin allow-scripts allow-forms allow-popups allow-modals'
].join('; ')

// Resolve the trusted browser and driver independently of task files.
async function launch () {
  const paths = process.platform === 'darwin'
    ? ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
       '/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge',
       '/Applications/Chromium.app/Contents/MacOS/Chromium',
       '/Applications/Brave Browser.app/Contents/MacOS/Brave Browser']
    : ['/usr/bin/google-chrome-stable', '/usr/bin/google-chrome', '/usr/bin/chromium',
       '/usr/bin/chromium-browser', '/usr/bin/microsoft-edge', '/usr/bin/brave-browser']
  const executablePath = paths.find(p => fs.existsSync(p))
  if (!executablePath) throw Error('需要安装 Chrome、Edge 或 Chromium 才能在隔离任务中截图')
  const { chromium } = require(process.argv[1])
  return chromium.launch({
    executablePath, headless: true, chromiumSandbox: true, timeout: 15000,
    args: ['--host-resolver-rules=MAP * ~NOTFOUND', '--proxy-server=http://127.0.0.1:0',
      '--proxy-bypass-list=<-loopback>', '--force-webrtc-ip-handling-policy=disable_non_proxied_udp']
  })
}

// Only the process is reused. Each request has its own storage, cache,
// routes, pages and windows, even when two tasks have identical URLs.
async function render (browser, q) {
  const context = await browser.newContext({
    viewport: { width: q.width, height: q.height }, deviceScaleFactor: 1,
    offline: true, serviceWorkers: 'block', acceptDownloads: false
  })
  let queue = Promise.resolve()
  let closing = false
  try {
    context.setDefaultTimeout(7000)
    // Serialize pipe requests so simultaneous fetches cannot swap replies.
    await context.route('**/*', async route => {
      const req = route.request()
      const url = new URL(req.url())
      if (url.protocol !== 'https:' || url.origin !== origin || req.method() !== 'GET') return route.abort()
      let resource
      try { resource = decodeURIComponent(url.pathname.slice(1)) } catch { return route.abort() }
      if (!resource || closing) return route.abort()
      const reply = queue.then(() => { send({ resource }); return receive() })
      queue = reply.catch(() => {})
      const {data, type} = await reply
      if (data == null && req.isNavigationRequest()) return route.abort()
      if (data == null) return route.fulfill({ status: 404, body: 'Not found' })
      await route.fulfill({ body: Buffer.from(data, 'base64'), contentType: type,
        headers: { 'Content-Security-Policy': policy, 'X-Content-Type-Options': 'nosniff' } })
    })
    let page = await context.newPage()
    const entry = origin + '/' + q.page.split('/').map(encodeURIComponent).join('/')
    const response = await page.goto(entry)
    if (!response?.ok()) throw Error('页面加载失败')
    const check = () => {
      if (!page.url().startsWith(origin + '/')) throw Error('只能访问当前任务内的页面')
    }
    for (const step of q.steps || []) {
      check()
      const { action, value, popup } = step
      if (!value) throw Error('操作缺少目标')
      if (action === 'wait_ms' && Number.isInteger(+value) && +value > 0 && +value <= 5000) {
        await page.waitForTimeout(+value)
      } else if (action === 'wait_for') {
        await page.locator('css=' + value).waitFor({ state: 'visible' })
      } else if (action === 'click' || action === 'click_text') {
        const target = action === 'click' ? page.locator('css=' + value) : page.getByText(value, { exact: true })
        if (popup) {
          const [next] = await Promise.all([page.waitForEvent('popup'), target.click()])
          page = next
        } else await target.click()
        await page.waitForLoadState('load')
      } else throw Error('无效的页面操作或等待时间')
    }
    check()
    const title = (await page.title()).slice(0, 256)
    const text = await page.locator('body').evaluate(body => body.innerText.slice(0, 2048))
    const png = await page.screenshot({ type: 'png', animations: 'disabled' })
    check()
    return { title, text, png: png.toString('base64') }
  } finally {
    // Finish outstanding resource replies before the next request reads
    // stdin. Closing the context also disposes of popups and late timers.
    closing = true
    await context.close()
    await queue
  }
}

// This Node process supervises just one disposable Chromium. Playwright's
// exit handler reaps its browser process group if graceful teardown hangs
// (Edge on macOS can wait for the keychain until its shutdown watchdog).
process.once('SIGINT', () => process.exit(1))
process.stdin.once('end', () => {
  setTimeout(() => process.exit(0), 400).unref()
})
async function main () {
  const browser = await launch()
  browser.once('disconnected', () => process.stdin.destroy())
  try {
    for (;;) {
      const q = await receive()
      if (!q) break
      try {
        send(await render(browser, q))
      } catch (err) {
        send({ error: err.message.slice(0, 600) })
        break
      }
    }
  } finally {
    await browser.close()
  }
}
main().catch(err => send({ error: err.message.slice(0, 600) }))
