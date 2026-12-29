import type { Backend } from '@/types'

export function isRouterBackend(backend?: Backend): backend is Backend {
  return backend?.type === 'clash' && backend.host === location.hostname && !backend.secondaryPath &&
    backend.protocol + ':' === location.protocol &&
    backend.port === (location.port || (location.protocol === 'https:' ? '443' : '80'))
}

export function returnToLogin() {
  history.replaceState(null, '', location.pathname + '#/setup')
  location.reload()
}

window.addEventListener('pageshow', event => {
  if (event.persisted && !localStorage.getItem('setup/active-uuid')) returnToLogin()
})

async function restoreLogin() {
  const uuid = localStorage.getItem('setup/active-uuid')
  if (!uuid) return
  let saved: Backend | undefined
  try {
    const backends: Backend[] = JSON.parse(localStorage.getItem('setup/api-list') || '[]')
    saved = backends.find(item => item.uuid === uuid)
  } catch {
    // An invalid saved list cannot establish a same-origin session.
  }
  if (!isRouterBackend(saved)) {
    localStorage.removeItem('setup/active-uuid')
    return
  }

  // A configuration switch can briefly take the API offline. Only reject explicit auth failures.
  for (let attempt = 0; attempt < 2; attempt++) {
    if (attempt) await new Promise(resolve => setTimeout(resolve, 1000))
    const response = await fetch('/version', {
      headers: { Authorization: `Bearer ${saved.password}` },
      redirect: 'error', cache: 'no-store', signal: AbortSignal.timeout(4000),
    }).catch(() => null)
    if (response?.ok) return
    if (response?.status === 401 || response?.status === 403) {
      if (localStorage.getItem('setup/active-uuid') === uuid) localStorage.removeItem('setup/active-uuid')
      return
    }
  }
}

// The stock session watcher starts requests as soon as the dashboard module loads.
restoreLogin().catch(() => {}).then(() => import('./dashboard'))
