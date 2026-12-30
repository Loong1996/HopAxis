'use strict'
const byId = id => document.getElementById(id)
const root = document.documentElement
const zh = root.lang.startsWith('zh')
const words = (cn, en) => zh ? cn : en
const controls = byId('menu'), nav = byId('nav'), dialog = byId('lookup')
const search = byId('query'), results = byId('results')
function style(mode) {
  root.dataset.mode = mode
  byId('mode').setAttribute('aria-pressed', String(mode === 'dark'))
}
let startMode = matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light'
try { startMode = localStorage.getItem('ha-manual-mode') || startMode } catch {}
style(startMode)
byId('mode').onclick = () => {
  style(root.dataset.mode === 'light' ? 'dark' : 'light')
  try { localStorage.setItem('ha-manual-mode', root.dataset.mode) } catch {}
}
function menu(open) {
  nav.classList.toggle('expanded', open)
  controls.setAttribute('aria-expanded', String(open))
}
controls.onclick = () => menu(!nav.classList.contains('expanded'))
nav.addEventListener('click', () => menu(false))
const apple = /Mac|iPhone|iPad/.test(navigator.platform)
if (!apple) document.querySelector('kbd').textContent = 'Ctrl K'
const languageOf = file => file.startsWith('reference/') ? 'ref' : file.startsWith('en/') ? 'en' : 'zh'
function matches() {
  if (!window.HopAxisTopics) return
  const terms = search.value.trim().toLowerCase().split(/\s+/)
  const rows = []
  for (const [href, title, fields] of window.HopAxisTopics) {
    const haystack = (href+' '+title+' '+fields).toLowerCase()
    if (!terms.every(t => haystack.includes(t))) continue
    const language = languageOf(href)
    let rank = language === (zh ? 'zh' : 'en') ? 3 : language === 'ref' ? 1 : 0
    if (terms.every(t => title.toLowerCase().includes(t))) rank += 6
    if (title.toLowerCase() === search.value.toLowerCase()) rank += 4
    rows.push({href,title,language,rank})
  }
  results.replaceChildren()
  if (!rows.length) {
    const p = document.createElement('p')
    p.textContent = words('没有找到匹配的章节，请尝试节点、套餐或环境变量名。','No results. Try a chapter or a variable name.')
    results.append(p)
    return
  }
  for (const row of rows.sort((a,b) => b.rank-a.rank).slice(0,32)) {
    const link = document.createElement('a')
    link.href = root.dataset.base + row.href
    link.textContent = row.title
    const hint = document.createElement('small')
    hint.textContent = (row.language === 'ref' ? words('中文参考','Chinese reference') : row.language === 'zh' ? '中文' : 'English')+' · '+row.href.split('/').pop().replace(/\.html$/,'')
    link.append(hint)
    results.append(link)
  }
  results.scrollTop = 0
}
function openSearch() {
  menu(false)
  if (!dialog.open) dialog.showModal()
  search.focus()
  search.select()
  if (window.HopAxisTopics) return matches()
  const topics = document.createElement('script')
  topics.src = root.dataset.base + 'topics.js'
  topics.onload = matches
  topics.onerror = () => { results.textContent = words('索引未加载，请打开参考手册。','Open the reference library to browse without search.') }
  document.head.append(topics)
}
byId('search').onclick = openSearch
byId('dismiss').onclick = () => dialog.close()
dialog.addEventListener('click', e => {
  const b = dialog.getBoundingClientRect()
  if (e.target.closest('a') || e.clientX<b.left || e.clientX>b.right || e.clientY<b.top || e.clientY>b.bottom) dialog.close()
})
search.oninput = matches
document.addEventListener('keydown', e => {
  if (((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') || (e.key === '/' && !dialog.open)) {
    e.preventDefault()
    openSearch()
  } else if (dialog.open) {
    if (e.key === 'Escape') {
      e.preventDefault()
      dialog.close()
      return
    }
    if (e.key === 'Enter' && e.target === search) results.firstElementChild?.click()
    if (['ArrowDown','ArrowUp'].includes(e.key)) {
      e.preventDefault()
      const link = results.contains(e.target) ? e.target : null
      if (e.key === 'ArrowDown') (link?.nextElementSibling || results.querySelector('a'))?.focus()
      else (link?.previousElementSibling || search).focus()
    }
  } else if (e.key === 'Escape' && nav.classList.contains('expanded')) {
    menu(false)
    controls.focus()
  }
})
for (const block of document.querySelectorAll('.snippet')) {
  const copy = document.createElement('button')
  const code = block.querySelector('code')
  copy.className = 'copy'
  copy.textContent = words('复制','Copy')
  copy.onclick = async () => {
    try {
      await navigator.clipboard.writeText(code.textContent.replace(/\n$/,''))
      copy.textContent = words('已复制','Copied')
    } catch {
      const range = document.createRange()
      range.selectNodeContents(code)
      const selection = window.getSelection()
      selection.removeAllRanges()
      selection.addRange(range)
      copy.textContent = words('已选中','Selected')
    }
    setTimeout(() => { copy.textContent = words('复制','Copy') }, 1800)
  }
  block.append(copy)
}
const headings = [...document.querySelectorAll('article h2')]
const links = [...document.querySelectorAll('aside a')]
function current() {
  let active = 0
  for (const [i, h] of headings.entries()) if (h.getBoundingClientRect().top <= 121) active = i
  links.forEach((link, i) => link.classList.toggle('on', i === active))
}
current()
addEventListener('scroll', current, {passive:true})
