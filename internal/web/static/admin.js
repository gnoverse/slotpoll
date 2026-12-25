// The slot picker and the rows of a custom valset.
'use strict'

// ---- Slot picker

const picker = document.getElementById('picker')
if (picker) {
  // The picker's state is hidden fields, sent with the form.
  const picked = document.getElementById('picked')
  const list = document.getElementById('slots')
  const zone = picker.querySelector('[name=zone]')

  const values = (name) => [...picked.querySelectorAll(`[name=${name}]`)].map((field) => field.value)
  const remove = (name, matches) => {
    for (const field of picked.querySelectorAll(`[name=${name}]`)) if (matches(field.value)) field.remove()
  }
  const add = (name, value) => {
    if (values(name).includes(value)) return
    const field = document.createElement('input')
    Object.assign(field, { type: 'hidden', name, value })
    picked.append(field)
  }

  // The server converts times and lists the slots. Only the last answer counts.
  let latest = 0
  const refresh = async () => {
    draw()
    const request = ++latest
    const body = new URLSearchParams({ zone: zone.value })
    for (const name of ['day', 'time', 'keep', 'drop']) for (const value of values(name)) body.append(name, value)
    let html
    try {
      const response = await fetch('/admin/slots', { method: 'POST', body })
      if (response.ok) html = await response.text()
    } catch {
      // Unreachable server: handled below like a refused request.
    }
    if (request !== latest) return
    if (html === undefined) list.textContent = 'The list of slots cannot be shown. Reload the page.'
    else list.innerHTML = html // rendered and escaped by our own server
  }

  const dayName = new Intl.DateTimeFormat('en-GB', { dateStyle: 'full', timeZone: 'UTC' })
  const monthName = new Intl.DateTimeFormat('en-GB', { month: 'long', year: 'numeric', timeZone: 'UTC' })
  const iso = (date) => date.toISOString().slice(0, 10)
  const now = new Date()
  const today = iso(new Date(Date.UTC(now.getFullYear(), now.getMonth(), now.getDate())))
  let month = new Date(Date.UTC(now.getFullYear(), now.getMonth(), 1))

  const button = (text, label, data) => {
    const b = document.createElement('button')
    Object.assign(b, { type: 'button', textContent: text, ariaLabel: label })
    Object.assign(b.dataset, data)
    return b
  }

  function draw() {
    const focused = document.activeElement?.dataset.day
    const year = month.getUTCFullYear()
    const index = month.getUTCMonth()
    const days = values('day')
    document.getElementById('month').textContent = monthName.format(month)
    const cells = ['Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat', 'Sun'].map((name) => {
      const head = document.createElement('span')
      head.textContent = name
      return head
    })
    for (let i = 0; i < (month.getUTCDay() + 6) % 7; i++) cells.push(document.createElement('i'))
    for (let day = 1; day <= new Date(Date.UTC(year, index + 1, 0)).getUTCDate(); day++) {
      const date = new Date(Date.UTC(year, index, day))
      const cell = button(day, dayName.format(date), { day: iso(date) })
      cell.ariaPressed = days.includes(iso(date))
      cell.disabled = iso(date) < today && !days.includes(iso(date))
      cells.push(cell)
    }
    const calendar = document.getElementById('calendar')
    calendar.replaceChildren(...cells)
    if (focused) calendar.querySelector(`[data-day="${focused}"]`)?.focus()

    document.getElementById('times').replaceChildren(
      ...values('time').sort().map((time) => {
        const chip = document.createElement('li')
        const cross = button('×', `Remove ${time} from every day`, { time })
        cross.className = 'x'
        chip.append(time, cross)
        return chip
      })
    )
  }

  const turn = (step) => () => {
    month = new Date(Date.UTC(month.getUTCFullYear(), month.getUTCMonth() + step, 1))
    draw()
  }
  document.getElementById('previous').addEventListener('click', turn(-1))
  document.getElementById('next').addEventListener('click', turn(1))

  // Turning a day or a time on brings back its slots removed one by one.
  const time = document.getElementById('time')
  const addTime = () => {
    if (!time.value) return
    remove('drop', (entry) => entry.endsWith(`|${time.value}`))
    add('time', time.value)
    refresh()
  }
  document.getElementById('add-time').addEventListener('click', addTime)
  time.addEventListener('keydown', (event) => {
    if (event.key !== 'Enter') return
    event.preventDefault() // it would send the whole form
    addTime()
  })
  zone.addEventListener('change', refresh)

  document.addEventListener('click', (event) => {
    const { day, time, drop } = event.target.closest('button')?.dataset ?? {}
    if (day) {
      if (values('day').includes(day)) {
        remove('day', (value) => value === day)
      } else {
        remove('drop', (entry) => entry.startsWith(`${day}|`))
        add('day', day)
      }
    } else if (time) {
      remove('time', (value) => value === time)
    } else if (drop) {
      for (const entry of drop.split(' ')) add('drop', entry)
    } else {
      return
    }
    refresh()
  })
  draw()
}

// ---- Custom valset

const rows = document.getElementById('rows')
if (rows) {
  document.getElementById('add-row').addEventListener('click', () => {
    rows.append(document.getElementById('blank-row').content.cloneNode(true))
    rows.lastElementChild.querySelector('[name=moniker]').focus()
  })
  rows.addEventListener('click', (event) => {
    if (event.target.closest('[data-remove-row]')) event.target.closest('.line').remove()
  })
}
