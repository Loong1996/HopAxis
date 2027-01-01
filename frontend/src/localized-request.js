// Only literal controller validation messages from this endpoint may be
// translated. Keep unknown errors, customer text, status and cancellation.
import {request as send} from './state.js'
import {t} from './i18n.js'
import {english} from './i18n-en.js'

const scopes = new Map()
export function registerErrors(scope, messages) {
  scopes.set(scope, messages)
  Object.assign(english, messages)
}

function scopeFor(path) {
  const route = path.split('?', 1)[0]
  if (route === '/selfservice' || route === '/portal/selfservice') return 'self'
  if (route === '/observe/carriers') return 'carrier'
  if (route === '/management-relays/preview' || route === '/management-relays/apply') return 'relay'
  if (route === '/portal/network-tests' || route === '/health-probes' || route.startsWith('/health-probes/'))
    return 'health'
}

export async function request(path, ...args) {
  try {
    return await send(path, ...args)
  } catch (error) {
    const messages = scopes.get(scopeFor(path))
    if (messages && error instanceof Error && Object.hasOwn(messages, error.message)) {
      error.message = t(error.message)
    }
    throw error
  }
}
