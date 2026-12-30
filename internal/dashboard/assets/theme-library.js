import { html } from './ui.js'

const libraryKey='hopaxis-themes-v1'
const maxProfiles=16
export const defaultAccents={light:'#0750aa',dark:'#9ccaff'}
export const themeEnglish={
  '用户中心菜单':'Account menu','账户外观':'Account appearance','关闭界面动效':'Disable animations','以卡片展示节点':'Show nodes as cards',
  '与当前账户同步。系统减弱动效始终优先。':'Synced with this account. System reduced motion always takes precedence.',
  '账户外观已更新，请刷新后重试':'Account settings changed. Refresh and try again.',
  '无法保存账户外观，请重试。':'Could not save appearance. Try again.',
  '线路和操作始终保留在两侧。拖动表头分隔线可调整宽度，双击可恢复。主管理员的调整会同步到账户，其他设置保存在当前浏览器。':'Route and actions stay at the edges. Drag column borders to resize and double-click to reset. Main administrator settings sync across devices. Other settings stay in this browser.',
  '主题直链':'Theme link','从直链导入':'Import from link','已登记的 HTTPS 地址':'Registered HTTPS URL',
  '未登记直链。请在控制器设置 HOPAXIS_THEME_LINKS 后重启。':'No links configured. Set HOPAXIS_THEME_LINKS on the controller and restart.',
  '直链按固定摘要下载，作为本地副本安装。':'The file must match its pinned digest. Installation creates a local copy.',
  '预览截图':'Preview screenshot','可选 PNG，最大 2048 × 2048，160 KiB，仅供管理员预览。':'Optional PNG, up to 2048 × 2048 and 160 KiB. Admin preview only.',
  '页面模板':'Page templates','使用默认值':'Use default','标准宽度':'Standard width','宽屏':'Wide','居中登录':'Centered form','分栏登录':'Split form',
  '并排展示':'Columns','纵向排列':'Stacked','壁纸与动效':'Wallpaper and effects','全站背景':'Site wallpaper',
  '仅登录页使用上传图片':'Upload on sign-in only','全站使用上传图片':'Upload on every page','轨道':'Orbit','晨光':'Dawn',
  '交互动效':'Effects','不启用':'None','点击波纹':'Click ripples','壁纸缓动':'Wallpaper drift','波纹与缓动':'Ripples and drift',
  '全站图片需先在新建主题包时上传登录背景。':'Upload a sign-in background when creating a theme to use it site-wide.',
  '壁纸缓动需要全站背景。':'Wallpaper drift requires a site wallpaper.',
  '受限样式':'Restricted styles','面板内边距':'Panel padding','区块间距':'Block spacing','侧栏宽度':'Sidebar width','圆角半径':'Corner radius',
  '单位为像素。留空继承模板，圆角半径优先于面板圆角。':'Pixels. Leave blank to inherit. A radius overrides the corner preset.',
  'Xboard 布局':'Xboard layout','全站布局':'Site layout','试用动效':'Test effects','已减弱动效':'Reduced motion is on',
  'ZIP 可包含 theme.json、theme.css、preview.png、logo.png 和 login.png 或 login.jpg，最多 1.5 MiB。':'ZIP up to 1.5 MiB with theme.json and optional theme.css, preview.png, logo.png and login.png or login.jpg.',
  '签名主题':'Signed themes','导入 ZIP':'Import ZIP','导出 ZIP':'Export ZIP','新建主题包':'Create theme',
  '主题压缩包':'Theme ZIP','核对主题包':'Review theme','本地文件':'Local file','预览不可用':'Preview unavailable',
  '预览页面':'Preview page','控制台登录':'Console sign-in','客户门户':'Customer portal','收银台':'Checkout','公开状态页':'Public status',
  '站点标志':'Site logo','登录背景':'Sign-in background','登录说明':'Sign-in message','面板圆角':'Panel corners',
  '小圆角':'Small','适中圆角':'Medium','大圆角':'Large','各端配色':'Page colors',
  '未单独设置的页面沿用主题配色。':'Pages without overrides use the theme colors.',
  '会公开显示在控制台和客户门户的登录页。':'Public on the console and customer sign-in screens.',
  '线路详情顺序':'Route section order','订阅页顺序':'Subscription section order','节点卡片字段':'Node fields','线路卡片字段':'Route fields',
  '路径拓扑':'Route map','线路摘要':'Route summary','订阅概览':'Subscription summary','用量说明与选购':'Usage notes and plans',
  '至少保留一个字段。名称、状态和操作始终可见。':'Keep at least one field. Names, status and actions always stay visible.',
  '所有页区都会保留，可调整阅读顺序。':'Use the arrows to reorder sections. All sections stay visible.',
  '请至少选择一个字段。':'Select at least one field.','上移':'Move up','下移':'Move down',
  '文件为空或超出大小限制。':'The file is empty or too large.',
  'PNG，最大 512 × 512，256 KiB。':'PNG up to 512 × 512 and 256 KiB.',
  'PNG 或 JPEG，最大 2048 × 2048，1 MiB。':'PNG or JPEG up to 2048 × 2048 and 1 MiB.',
  '图片可选。发布后，任何人都能看到品牌、图片和登录说明。':'Images are optional. Publishing makes the brand, images and sign-in message public.',
  'ZIP 最大 1.5 MiB。根目录包含 theme.json，可附带 logo.png 和 login.png 或 login.jpg。':'ZIP up to 1.5 MiB with theme.json at the root. Optional images are logo.png and either login.png or login.jpg.',
  '请先核对来源。ZIP 为本地副本，不保留签名身份。':'Check the source first. A ZIP contains a local copy without the publisher’s signature.',
  '登录说明仅支持文字、数字、空格及常用连接符。':'Use letters, numbers, spaces and common separators for the sign-in message.',
  '请选择相同标识的更高版本。':'Choose a newer version with the same package ID.',
  '该主题已绑定签名来源，请从应用市场升级。':'This theme has a signed source. Upgrade it from the marketplace.',
  '在应用市场同步签名目录。安装时控制器会重新核对来源、版本和摘要。':'Sync signed sources in the marketplace. The controller rechecks the source, version and digest on install.',
  '当前签名目录暂无此主题。':'This theme is unavailable in the current signed catalogs.',
  '安装后仍需在「品牌与布局」中发布。':'After installation, publish the theme from Brand and layout.',
  '升级将更新全站配色、图片和未覆盖的布局。':'Upgrading updates site colors, images and the layout unless customized.',

  '主题市场':'Theme market', '安装主题包并统一品牌与导航布局。':'Install themes and set the site brand and navigation layout.',
  '预览浅色与深色外观，统一各端品牌。':'Preview light and dark colors and set site-wide branding.',
  '正在读取主题…':'Loading themes…', '从本地安装':'Install local theme', '全局外观':'Site appearance',
  '侧边导航':'Sidebar', '紧凑布局':'Compact', '顶部导航':'Top navigation', '控制台布局':'Console layout',
  '使用浏览器偏好':'Using browser preferences', '恢复默认外观':'Restore defaults', '使用中':'Active',
  '已安装':'Installed', '可安装':'Available', '预览':'Preview', '品牌与布局':'Brand and layout',
  '主题预览':'Theme preview', '全局发布':'Publish site-wide', '升级主题包':'Upgrade theme',
  '站点已统一品牌与配色，本地方案将在取消统一设置后生效。':'The site sets the brand and colors. Your local choices will return when site branding is removed.',
  '主题设置已更新':'Theme settings updated',
  '发布到控制台、客户门户、收银台和状态页。手机适配触控导航。':'Applies to the console, portal, checkout and status page. Navigation adapts to touch screens.',
  '仅在此预览，不会更改任何设置。':'Preview only. No settings will change.',
  '仅复制方案名与配色。语言、明暗偏好和本地品牌名称均保留在浏览器中。':'Only the theme name and colors are copied. Language, mode and local brand stay in this browser.',
  '正在使用此主题，升级将同步更新全站配色。':'Upgrading this active theme will update colors across the site.',
  '各端将恢复浏览器偏好，已安装主题仍会保留。':'Browser preferences will return on all pages. Installed themes will remain available.',
  '浅色模式强调色':'Light mode accent', '深色模式强调色':'Dark mode accent',
  '对比度不足。浅色模式请选更深的颜色，深色模式请选更亮的颜色。':'Low contrast. Use a deeper color in light mode and a brighter one in dark mode.',
  '主题方案':'Theme library', '本地方案':'Local themes', '方案名称':'Theme name',
  '选择已存方案':'Choose a theme', '存为新方案':'Add theme', '移除方案':'Remove theme',
  '导入 JSON':'Import JSON', '导出 JSON':'Export JSON',
  '方案保存在此浏览器。载入或导入后，点保存应用到当前界面。':'Themes are stored in this browser. Choose or import one, then select Save to apply it.',
  '已载入，请核对后保存。':'Loaded. Review the settings before saving.',
  '方案已存入此浏览器。':'Theme added to this browser.', '已移除本地方案。':'Theme removed from this browser.',
  '从此浏览器移除所选方案？':'Remove the selected theme from this browser?',
  '本机方案库不可用，请检查浏览器存储设置。':'Theme library unavailable. Check browser storage settings.',
  '已有同名方案，请更换名称。':'That name is already in use. Choose another name.',
  '最多可存 16 套主题。':'You can store up to 16 themes.',
  '请填写方案名称。':'Enter a theme name.',
  '方案名和品牌名仅支持文字、数字、空格及常用连接符。':'Use letters, numbers, spaces and common separators in theme and brand names.',
  '请选择不超过 8 KiB 的 JSON 文件。':'Choose a JSON file up to 8 KiB.',
  '主题文件版本或字段无效。':'Invalid theme file version or fields.',
  '对比度':'Contrast', '目标至少为 4.5':'Minimum 4.5',
}
export const accentFields=html`<div id="custom-accents" hidden>
  <label class="field"><span>浅色模式强调色</span><input type="color" name="light"></label>
  <label class="field"><span>深色模式强调色</span><input type="color" name="dark"></label>
  <small id="theme-contrast" role="status"></small>
</div>`
export const libraryFields=html`<fieldset id="theme-account" hidden>
  <legend>账户外观</legend>
  <label class="check"><input type="checkbox" name="reduceMotion"><span>关闭界面动效</span></label>
  <label class="check"><input type="checkbox" name="nodeCards"><span>以卡片展示节点</span></label>
  <small data-i18n>与当前账户同步。系统减弱动效始终优先。</small>
</fieldset><details id="theme-library">
  <summary data-i18n>主题方案</summary>
  <div class="theme-tools">
    <label class="field"><span>本地方案</span><select id="theme-select" translate="no"></select></label>
    <button type="button" class="btn small" id="theme-remove" disabled>移除方案</button>
    <label class="field"><span>方案名称</span><input id="theme-name" maxlength="32" spellcheck="false"></label>
    <button type="button" class="btn small" id="theme-add">存为新方案</button>
  </div>
  <div class="theme-files">
    <button type="button" class="btn small" id="theme-import">导入 JSON</button>
    <button type="button" class="btn small" id="theme-export">导出 JSON</button>
    <input type="file" hidden id="theme-file" accept=".json,application/json">
  </div>
  <small data-i18n>方案保存在此浏览器。载入或导入后，点保存应用到当前界面。</small>
</details>
<small id="theme-result" role="status" hidden></small>`

// Check both modes even if the current system uses only one. The light color
// also backs the white primary button. Never insert file contents into CSS.
const hex = v=>typeof v==='string' && /^#[0-9a-f]{6}$/i.test(v)
function luminance(color) {
  const [r,g,b]=[1,3,5].map(i=>parseInt(color.slice(i,i+2),16)/255)
    .map(c=>c<=0.04045?c/12.92:((c+0.055)/1.055)**2.4)
  return 0.2126*r+0.7152*g+0.0722*b
}
function ratios(light,dark) {
  return [(luminance('#f1f5fb')+0.05)/(luminance(light)+0.05),
    (luminance(dark)+0.05)/(luminance('#263950')+0.05)]
}
export function readable(light,dark) {
  return hex(light) && hex(dark) && ratios(light,dark).every(v=>v>=4.5)
}
const badContrast='对比度不足。浅色模式请选更深的颜色，深色模式请选更亮的颜色。'
const invalid='主题文件版本或字段无效。'
const storageError='本机方案库不可用，请检查浏览器存储设置。'
export const safeName=(v,n)=>typeof v==='string' && v.length<=n && v.trim()===v && /^[\p{L}\p{N}\p{M} _·&-]+$/u.test(v)

// Rebuild an allowlisted record for import, local storage and export. Optional
// fields are restricted to the two accent values of a custom palette.
function profile(data,valid) {
  if (!data || typeof data!=='object' || Array.isArray(data) || data.version!==1 || !valid(data)) throw new Error(invalid)
  const {name,brand,language,theme,color,light,dark}=data
  if (!safeName(name,32) || !safeName(brand,24)) throw new Error('方案名和品牌名仅支持文字、数字、空格及常用连接符。')
  const result={version:1,name,brand,language,theme,color}
  if (color==='custom') {
    if (!readable(light,dark)) throw new Error(badContrast)
    Object.assign(result,{light,dark})
  }
  if (Object.keys(data).length!==Object.keys(result).length || Object.keys(data).some(k=>!Object.hasOwn(result,k))) throw new Error(invalid)
  return result
}

export function localThemes(valid) {
  try {
    const raw=localStorage.getItem(libraryKey)||'[]'
    if (raw.length>65536) throw new Error()
    const items=JSON.parse(raw)
    if (!Array.isArray(items)||items.length>maxProfiles) throw new Error()
    return items.map(p=>profile(p,valid))
  } catch { throw new Error(storageError) }
}

export function bindThemes(dialog,{t,valid,brandName,save}) {
  const el=id=>dialog.querySelector('#'+id)
  const form=dialog.querySelector('form'), fields=form.elements
  const file=el('theme-file'), name=el('theme-name'), select=el('theme-select')
  const result=el('theme-result'), remove=el('theme-remove')
  let generation=0
  function message(text='',error=false) {
    result.hidden=!text
    result.textContent=t(text)
    result.classList.toggle('bad',error)
    if (text) result.scrollIntoView({block:'nearest'})
  }
  function refreshContrast() {
    const custom=fields.color.value==='custom'
    el('custom-accents').hidden=!custom
    if (!custom) return
    const light=fields.light.value,dark=fields.dark.value
    const status=el('theme-contrast')
    status.textContent=t('对比度')+' '+ratios(light,dark).map(v=>v.toFixed(2)).join(' / ')+' · '+t('目标至少为 4.5')
    status.classList.toggle('bad',!readable(light,dark))
  }
  function fill(p) {
    for(const k of ['language','theme','color']) fields.namedItem(k).value=p[k]
    fields.brand.value=p.brand==='HopAxis'?'':p.brand
    fields.light.value=p.light||defaultAccents.light
    fields.dark.value=p.dark||defaultAccents.dark
    name.value=p.name||''
    refreshContrast()
  }
  function draft() {
    const v={language:fields.language.value,theme:fields.theme.value,color:fields.color.value,brand:brandName(fields.brand.value)}
    if (!valid(v)) throw new Error(invalid)
    if (v.color==='custom') {
      v.light=fields.light.value
      v.dark=fields.dark.value
      if (!readable(v.light,v.dark)) throw new Error(badContrast)
    }
    return v
  }
  const read=()=>localThemes(valid)
  function list(items,selected='') {
    select.replaceChildren()
    select.closest('label').hidden=remove.hidden=!items.length
    if (items.length) select.add(new Option(t('选择已存方案'),''))
    for(const p of items) select.add(new Option(p.name,p.name))
    select.value=selected
    remove.disabled=!select.value
  }
  function persist(items,selected='') {
    try { localStorage.setItem(libraryKey,JSON.stringify(items)) }
    catch { throw new Error(storageError) }
    list(items,selected)
  }
  function guard(action) {
    return event=>{
      event.preventDefault()
      try { action() } catch(error) { message(error.message,true) }
    }
  }
  form.oninput=()=>{ refreshContrast();message() }
  let saveAppearance
  form.onsubmit=async event=>{
    event.preventDefault()
    const submit=form.querySelector('[type=submit]'),turn=generation
    if (submit.disabled) return
    submit.disabled=true
    try {
      const values=draft()
      if (saveAppearance) await saveAppearance()
      if (dialog.open && generation===turn) {save(values);dialog.close()}
    } catch (error) { if (generation===turn) message(error.message,true) }
    finally { submit.disabled=false }
  }
  select.onchange=guard(()=>{
    const item=read().find(p=>p.name===select.value)
    remove.disabled=!item
    if (item) { fill(item);message('已载入，请核对后保存。') }
  })
  el('theme-add').onclick=guard(()=>{
    const label=name.value.trim()
    if (!label) throw new Error('请填写方案名称。')
    const p=profile({version:1,name:label,...draft()},valid)
    const items=read()
    if (items.some(v=>v.name===label)) throw new Error('已有同名方案，请更换名称。')
    if (items.length>=maxProfiles) throw new Error('最多可存 16 套主题。')
    persist([...items,p],label)
    message('方案已存入此浏览器。')
  })
  remove.onclick=guard(()=>{
    if (!select.value || !window.confirm(t('从此浏览器移除所选方案？'))) return
    persist(read().filter(v=>v.name!==select.value))
    message('已移除本地方案。')
  })
  el('theme-export').onclick=guard(()=>{
    const v=draft()
    const p=profile({version:1,name:name.value.trim()||v.brand,...v},valid)
    const url=URL.createObjectURL(new Blob([JSON.stringify(p,null,2)+'\n'],{type:'application/json'}))
    const link=document.createElement('a')
    link.href=url
    link.download='hopaxis-theme.json'
    link.click()
    setTimeout(()=>URL.revokeObjectURL(url),1000)
  })
  el('theme-import').onclick=()=>file.click()
  file.onchange=async()=>{
    const selected=file.files[0], turn=++generation
    file.value=''
    if (!selected) return
    if (!/\.json$/i.test(selected.name) || !selected.size || selected.size>8192) return message('请选择不超过 8 KiB 的 JSON 文件。',true)
    try {
      const data=JSON.parse(new TextDecoder('utf-8',{fatal:true}).decode(await selected.arrayBuffer()))
      if (!dialog.open || generation!==turn) return
      const p=profile(data,valid)
      fill(p)
      select.value=''
      remove.disabled=true
      message('已载入，请核对后保存。')
    } catch (e) {
      if (dialog.open && generation===turn) message(e instanceof SyntaxError || e instanceof TypeError ? invalid : e.message,true)
    }
  }
  dialog.addEventListener('close',()=>{
    generation++
    select.replaceChildren()
  })
  window.addEventListener('storage',event=>{
    if (dialog.open && (event.key===libraryKey || event.key===null)) {
      try { list(read()) } catch { list([]) }
    }
  })
  return prefs=>{
    const turn=++generation
    saveAppearance=null
    el('theme-account').hidden=true
    if (document.querySelector('.console,.portal-shell,#pay-lookup')) {
      import('./theme-account.js').then(async m=>{
        if (turn!==generation) return
        const apply=await m.bindAccount(el('theme-account'),t)
        if (turn===generation) saveAppearance=apply
      }).catch(()=>{if(turn===generation)el('theme-account').hidden=true})
    }
    el('theme-library').open=false
    message()
    fill(prefs)
    try { list(read()) } catch { list([]) }
    form.scrollTop=0
  }
}
