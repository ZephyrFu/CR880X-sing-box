import type { Backend } from '@/types'

async function restoreLogin() {
  const uuid = localStorage.getItem('setup/active-uuid')
  if (!uuid) return
  const backends: Backend[] = JSON.parse(localStorage.getItem('setup/api-list') || '[]')
  const saved = backends.find(item => item.uuid === uuid)
  if (saved?.type === 'clash' && saved.host === location.hostname && !saved.secondaryPath &&
      saved.protocol + ':' === location.protocol &&
      saved.port === (location.port || (location.protocol === 'https:' ? '443' : '80'))) {
    const response = await fetch('/version', {
      headers: { Authorization: `Bearer ${saved.password}` },
      redirect: 'error', cache: 'no-store', signal: AbortSignal.timeout(8000),
    })
    if (response.ok) return
  }
  localStorage.removeItem('setup/active-uuid')
}

// The stock session watcher starts requests as soon as the dashboard module loads.
restoreLogin().catch(() => localStorage.removeItem('setup/active-uuid')).then(() => import('./dashboard'))
