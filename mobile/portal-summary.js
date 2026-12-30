// Bundled in the two native clients. No page-to-native handler, cookie
// extraction, URL argument or caller-supplied notification data.
(async function portalSummary(origin, checkOnly) {
  if (location.origin !== origin || location.pathname !== '/portal' || location.search ||
      document.hidden || document.querySelector('#portal[data-support], #portal-login')) return 'denied'
  const signedIn = () => document.querySelector('#portal:not([data-support]) #portal-content')
  const panel = signedIn()
  // A refresh may complete HTML navigation before the initial state request.
  if (!panel) return 'loading'
  if (checkOnly) return 'present'
  const abort = new AbortController()
  const timer = setTimeout(() => abort.abort(), 10000)
  try {
    const response = await fetch('/api/v2/portal/mobile', {
      method:'GET', credentials:'same-origin', mode:'same-origin', redirect:'error',
      referrerPolicy:'no-referrer', cache:'no-store', signal:abort.signal,
      headers:{Accept:'application/json', 'X-HopAxis-Portal':'1'}
    })
    if (response.status === 401 || response.status === 403) return 'denied'
    if (response.status === 404) return 'legacy'
    if (response.status !== 200 || response.redirected ||
        !/^application\/json(?:;|$)/i.test(response.headers.get('content-type'))) return 'error'
    const reader = response.body.getReader()
    const data = new Uint8Array(512)
    let offset = 0
    while (true) {
      const {done, value} = await reader.read()
      if (done) break
      if (offset + value.length > data.length) { abort.abort(); return 'error' }
      data.set(value, offset)
      offset += value.length
    }
    const json = new TextDecoder('utf-8', {fatal:true}).decode(data.subarray(0, offset))
    const {session, now, active, expires, remaining, quota, incomplete} = JSON.parse(json)
    if (location.origin !== origin || location.pathname !== '/portal' || location.search ||
        document.hidden || signedIn() !== panel) return 'denied'
    if (typeof session !== 'string' || !/^[a-f0-9]{32}$/.test(session) ||
        typeof incomplete !== 'boolean' ||
        ![now, active, expires, remaining, quota].every(n => Number.isSafeInteger(n) && n >= 0))
      return 'error'
    return [session, now, active, expires, remaining, quota, Number(incomplete)].join(':')
  } catch {
    return 'error'
  } finally {
    clearTimeout(timer)
  }
})
