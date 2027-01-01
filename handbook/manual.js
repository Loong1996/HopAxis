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
  byId('main').inert=open
  if(open)nav.querySelector('[aria-current],.chapter')?.focus({preventScroll:true})
}
controls.onclick = () => menu(!nav.classList.contains('expanded'))
nav.addEventListener('click', e => { if(e.target.closest('a'))menu(false) })
matchMedia('(max-width:800px)').addEventListener('change', () => menu(false))
const apple = /Mac|iPhone|iPad/.test(navigator.platform)
if (!apple) document.querySelector('kbd').textContent = 'Ctrl K'
const languageOf = file => file.startsWith('reference/') ? 'ref' : file.startsWith('en/') ? 'en' : 'zh'
function matches() {
  if (!window.HopAxisTopics) return
  const terms = search.value.trim().toLowerCase().split(/\s+/).filter(Boolean)
  const rows = []
  for (const [href, title, fields, toc=[]] of window.HopAxisTopics) {
    const haystack = (href+' '+title+' '+fields).toLowerCase()
    if (!terms.every(t => haystack.includes(t))) continue
    const language = languageOf(href)
    let rank = language === (zh ? 'zh' : 'en') ? 3 : language === 'ref' ? 1 : 0
    if (terms.every(t => title.toLowerCase().includes(t))) rank += 6
    if (title.toLowerCase() === search.value.toLowerCase()) rank += 4
    const match = terms.length && !terms.every(t => title.toLowerCase().includes(t))
      ? toc.find(([section])=>terms.every(t=>section.toLowerCase().includes(t))) : null
    rows.push({href,title,language,rank,match})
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
    link.href = root.dataset.base + row.href + (row.match ? '#'+row.match[1] : '')
    link.textContent = row.title
    if (row.match) {
      const context = document.createElement('div')
      context.className = 'match'
      context.textContent = row.match[0]
      link.append(context)
    }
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
  if(e.defaultPrevented||e.isComposing||document.querySelector('dialog[open]:not(#lookup)'))return
  if (((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') || (e.key === '/' && !dialog.open && !e.target.matches('input,textarea'))) {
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
for(const heading of headings){
  const anchor=document.createElement('a')
  anchor.className='anchor'
  anchor.href='#'+heading.id
  anchor.setAttribute('aria-label',words('链接到','Link to')+' '+heading.textContent)
  anchor.textContent='#'
  heading.append(anchor)
}
results.addEventListener('click',e=>{if(e.target.closest('a'))dialog.close()})
const contents=document.querySelector('.contents')
contents?.addEventListener('click',e=>{if(e.target.closest('a'))contents.open=false})
const filter=byId('filter')
if(filter){
  const entries=[...document.querySelectorAll('.catalog li')]
  const data=entries.map(el=>el.textContent.toLowerCase())
  const update=()=>{
    const words=filter.value.trim().toLowerCase().split(/\s+/)
    let count=0
    entries.forEach((el,i)=>{
      el.hidden=!words.every(word=>data[i].includes(word))
      if(!el.hidden)count++
    })
    byId('count').textContent=count+' / '+entries.length
  }
  filter.addEventListener('input',update)
  filter.addEventListener('keydown',e=>{
    if(e.key==='Enter')document.querySelector('.catalog li:not([hidden]) a')?.click()
  })
  update()
}
for(const img of document.querySelectorAll('article img')){
  if(img.closest('a'))continue
  const visual=img.closest('picture')||img
  const zoom=document.createElement('a')
  zoom.className='image-link'
  zoom.href=img.src
  zoom.setAttribute('aria-label',words('放大','Enlarge')+' '+img.alt)
  visual.replaceWith(zoom)
  zoom.append(visual)
  zoom.addEventListener('click',event=>{
    if(event.ctrlKey||event.metaKey||event.shiftKey||event.altKey)return
    event.preventDefault()
    const photo=document.createElement('dialog')
    photo.id='photo'
    photo.setAttribute('aria-label',img.alt||words('截图','Screenshot'))
    const header=document.createElement('div')
    header.className='cap'
    const label=document.createElement('small')
    label.textContent=img.alt
    const close=document.createElement('button')
    close.type='button'
    close.textContent=words('关闭','Close')
    close.onclick=()=>photo.close()
    const full=document.createElement('img')
    full.alt=img.alt
    full.src=img.currentSrc||img.src
    photo.onclick=e=>{if(e.target===photo)photo.close()}
    header.append(label,close)
    photo.append(header,full)
    document.body.append(photo)
    photo.onclose=()=>{photo.remove();zoom.focus({preventScroll:true})}
    photo.showModal()
  })
}
const links = [...document.querySelectorAll('aside a')]
function current() {
  let active = 0
  for (const [i, h] of headings.entries()) if (h.getBoundingClientRect().top <= 121) active = i
  links.forEach((link, i) => link.classList.toggle('on', i === active))
}
current()
addEventListener('scroll', current, {passive:true})
