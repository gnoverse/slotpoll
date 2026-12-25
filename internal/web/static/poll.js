// The poll page and its password page.
'use strict'

// ---- Private link

// A private link carries its token after the #, which browsers do not send to
// servers. The token is posted, or kept in the password form until it is sent.
function openPrivateLink() {
  const token = new URLSearchParams(location.hash.slice(1)).get('edit')
  if (!token || reloading) return
  history.replaceState(null, '', location.pathname)
  const waiting = document.getElementById('edit-after-password')
  if (waiting) {
    waiting.value = token
    return
  }
  const form = document.getElementById('edit-link')
  form.elements.token.value = token
  form.submit()
}
openPrivateLink()
addEventListener('hashchange', openPrivateLink)

// A notice is about what was just done: reloading does not repeat it.
if (!reloading && location.search) history.replaceState(null, '', location.pathname + location.hash)

// ---- Answer form

const answer = document.getElementById('answer')
if (answer) {
  const content = () => new URLSearchParams(new FormData(answer)).toString()
  const saved = 'unsaved' in answer.dataset ? null : content()
  const isUnsaved = () => content() !== saved
  const update = () => {
    document.getElementById('unsaved').textContent = isUnsaved() ? 'You have unsaved changes.' : ''
  }
  const warn = (event) => {
    if (isUnsaved()) event.preventDefault()
  }
  update()
  document.addEventListener('input', (event) => {
    if (event.target.form === answer) update()
  })
  addEventListener('beforeunload', warn)
  answer.addEventListener('submit', () => removeEventListener('beforeunload', warn))

  document.getElementById('delete')?.addEventListener('submit', (event) => {
    if (confirm('Delete your answer? Your name and choices are removed from this poll.')) {
      removeEventListener('beforeunload', warn)
    } else {
      event.preventDefault()
    }
  })
}

// ---- Operators of one validator

document.addEventListener('click', (event) => {
  const button = event.target.closest('.more')
  if (!button) return
  const open = button.getAttribute('aria-expanded') !== 'true'
  button.setAttribute('aria-expanded', open)
  button.textContent = open ? '−' : '+'
  for (const row of document.querySelectorAll(`[data-of="${button.dataset.operators}"]`)) row.hidden = !open
})
