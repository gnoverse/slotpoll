// Behaviour every page shares: the viewer's timezone, notices and copy buttons.
'use strict'

const zoneMenu = document.getElementById('tz')

// useZone stores the timezone the server renders times in and reports whether
// the browser accepted the cookie.
function useZone(zone) {
  const secure = location.protocol === 'https:' ? '; Secure' : ''
  document.cookie = `tz=${zone}; Path=/; Max-Age=31536000; SameSite=Lax${secure}`
  return document.cookie.split('; ').includes(`tz=${zone}`)
}

// reloading tells other scripts to leave the page alone: it is about to be
// replaced by the same one with the right times.
let reloading = false
if (zoneMenu) {
  const shown = zoneMenu.value
  const known = document.cookie.split('; ').some((c) => c.startsWith('tz='))
  const own = Intl.DateTimeFormat().resolvedOptions().timeZone
  if (!known && useZone(own) && own !== shown) {
    reloading = true
    location.reload()
  }
  const zones = new Set(['UTC', own, shown, ...Intl.supportedValuesOf('timeZone')])
  zoneMenu.replaceChildren(...[...zones].map((z) => new Option(z, z, z === shown, z === shown)))
  zoneMenu.addEventListener('change', () => {
    if (isUnsaved() && !confirm('Changing the timezone loads the page again. Lose your unsaved changes?')) {
      zoneMenu.value = shown
      return
    }
    leaving = true
    // Unlike a reload, this does not send again a form that led to this page.
    if (useZone(zoneMenu.value)) location.assign(location.pathname)
  })
}

// ---- Unsaved changes

const guarded = [] // for each guarded form, a function telling if it changed
let leaving = false // on purpose: nothing to warn about
const isUnsaved = () => !leaving && guarded.some((changed) => changed())

// guard warns before leaving the page with changes in a form. It returns a
// function telling if there are any.
function guard(form) {
  const content = () => new URLSearchParams(new FormData(form)).toString()
  const saved = 'unsaved' in form.dataset ? null : content()
  const changed = () => content() !== saved
  guarded.push(changed)
  form.addEventListener('submit', () => (leaving = true))
  return changed
}
addEventListener('beforeunload', (event) => {
  if (isUnsaved()) event.preventDefault()
})
for (const form of document.querySelectorAll('[data-guard]')) guard(form)

// ---- Notices and copying

// A notice is about what was just done: reloading does not repeat it.
if (!reloading && location.search) history.replaceState(null, '', location.pathname + location.hash)

document.addEventListener('click', async (event) => {
  const button = event.target.closest('[data-copy]')
  if (!button) return
  const field = document.getElementById(button.dataset.copy)
  field.select()
  const label = button.textContent
  try {
    await navigator.clipboard.writeText(field.value)
    button.textContent = 'Copied'
  } catch {
    button.textContent = 'Press Ctrl+C to copy'
  }
  setTimeout(() => (button.textContent = label), 2000)
})
