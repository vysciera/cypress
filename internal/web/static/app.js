// Confirmations, live job events, and a page refresh when a watched job ends.
document.addEventListener('submit', (event) => {
  const message = event.target.dataset.confirm
  if (message && !window.confirm(message)) event.preventDefault()
})

function editing() {
  const active = document.activeElement
  return active && ['INPUT', 'TEXTAREA', 'SELECT'].includes(active.tagName)
}

const events = document.getElementById('events')
if (events && events.dataset.active === 'true') {
  const job = events.dataset.job
  let after = 0
  for (const line of events.querySelectorAll('[data-id]')) after = Math.max(after, Number(line.dataset.id))
  const poll = async () => {
    try {
      const response = await fetch(`/jobs/${job}/events.json?after=${after}`, { cache: 'no-store' })
      if (!response.ok) return setTimeout(poll, 5000)
      const body = await response.json()
      for (const e of body.events) {
        const span = document.createElement('span')
        span.className = e.level
        span.textContent = `[${e.stage}] ${e.message}\n`
        events.appendChild(span)
        after = Math.max(after, e.id)
      }
      if (body.events.length) events.scrollTop = events.scrollHeight
      document.getElementById('job-status').textContent = body.job.status
      document.getElementById('job-stage').textContent = body.job.stage
      document.getElementById('job-message').textContent = body.job.error || body.job.message
      if (['queued', 'running'].includes(body.job.status)) setTimeout(poll, 1500)
      else window.location.reload()
    } catch { setTimeout(poll, 5000) }
  }
  setTimeout(poll, 1500)
}

const watched = document.querySelector('[data-watch-job]')
if (watched) {
  const job = watched.dataset.watchJob
  const check = async () => {
    try {
      const response = await fetch(`/jobs/${job}/events.json?after=999999999`, { cache: 'no-store' })
      const body = await response.json()
      if (!['queued', 'running'].includes(body.job.status)) {
        if (!editing()) return window.location.reload()
      } else {
        watched.firstChild.textContent = `${body.job.kind} is ${body.job.status}: ${body.job.stage} — `
      }
    } catch {}
    setTimeout(check, 3000)
  }
  setTimeout(check, 3000)
}
