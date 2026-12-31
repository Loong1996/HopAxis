import {html, $, button, tool, input, check, notice, status, size, stamp, title} from './ui.js'
import {ui, request} from './state.js'
import {open,close,notify,report,copyField} from './sheet.js'
import {english} from './i18n-en.js'
import {t} from './console-preferences.js'
import {packageLabels} from './node-packages-en.js'
import {directGitHub,loopback,mirror} from './install-command.js'

Object.assign(english,packageLabels)

const endpoint='/node-packages'
const github=data=>directGitHub(data,data.settings.version)
const githubLabel='从 GitHub 准备'
const arches=['amd64','arm64','armv7']
const actions={prepare:'准备节点安装包',import:'离线导入',test:'测试下载源',verify:'重新核验',clean:'清理缓存'}
const labels={cache:'控制器缓存',local:'本机只读目录',remote:'外部镜像'}
const phases={queued:'已排队',running:'正在核验',uploading:'等待上传',publishing:'正在提交',cancelling:'正在取消',cancelled:'已取消',succeeded:'已完成',failed:'失败',interrupted:'已中断'}
const active=job=>job && ['queued','running','uploading','publishing','cancelling'].includes(job.status)
const text=value=>html`<span data-i18n>${value}</span>`
const code=value=>html`<code translate="no">${value}</code>`
const taskURL=id=>endpoint+'/jobs/'+encodeURIComponent(id)
const problem=message=>notice(text(message),'warn')
const external=url=>url.startsWith('https://github.com/')
const checksum=value=>html`<div class="pkg-digest"><strong>SHA-256</strong>${code(value)}</div>`
let uploading=''
let pollTimer

function view() {
  return html`${title('节点安装包','为新节点核验 Linux 原生程序、Realm 和 GOST 驱动、Docker 离线镜像。',
    html`<div class="page-actions">${button('pkg-settings','分发设置','settings')}<span id="pkg-prepare"></span></div>`)}
    <div id="node-packages"><p role="status" data-i18n>正在读取安装包…</p></div>`
}

function platforms(item){
  const rows=[['原生程序','native'],['Realm + GOST','drivers'],['Docker','docker']]
  return html`<div class="pkg-platform" role="table" aria-label="架构与安装内容">
    <div role="row"><strong role="columnheader" data-i18n>安装内容</strong>${arches.map(a=>html`<strong role="columnheader">${a}</strong>`)}</div>
    ${rows.map(([label,key])=>html`<div role="row"><span role="rowheader" data-i18n>${label}</span>
      ${arches.map(a=>item[key].includes(a)?html`<span role="cell" data-i18n class="pkg-ready">可用</span>`:html`<span role="cell" class="pkg-missing" aria-label="未准备">—</span>`)}</div>`)}
  </div>`
}

function release(item,i){
  const ready=item.native.length+item.docker.length>0
  const versions=item.driver_versions
  return html`<article class="pkg-entry">
    <div class="between"><div class="actions"><h3>${item.version}</h3>
      ${status(labels[item.kind],ready?'ok':'warn')}${versions && html`<small>Realm ${versions.realm} / GOST ${versions.gost}</small>`}</div>
      <div class="actions"><small>${size(item.bytes)}</small>${button('pkg-details','文件详情','eye','small',String(i))}</div></div>
    ${ready?platforms(item):problem('缺少有效安装文件，请查看文件详情后补齐。')}
    ${item.mirrors.length?html`<ol class="pkg-sources">${item.mirrors.map((root,n)=>html`<li><small>${n+1}</small>${code(root)}</li>`)}</ol>`:
      item.allow_official?notice(text('仅可使用管理员授权的官方直连。')):notice(text('默认使用当前面板地址下载。节点无法直连时，可在分发设置中指定下载地址。'))}
    ${checksum(item.digest)}
  </article>`
}

function jobView(job){
  if(!job)return ''
  const p=job.progress || {}, busy=active(job)
  const upload=job.status==='uploading'
  const files=job.uploads||[]
  const total=upload?files.reduce((n,f)=>n+f.size,0):p.total
  const current=upload?files.reduce((n,f)=>n+f.offset,0):p.bytes
  return html`<section class="surface block pkg-stack" id="pkg-job" aria-live="polite">
    <div class="between"><div class="actions"><h2 data-i18n>${actions[job.action]}</h2>
      ${status(upload && uploading===job.id?'正在上传':phases[job.status],job.status==='succeeded'?'ok':job.status==='failed'?'bad':'warn')}</div>
      <div class="actions"><small>${stamp(job.updated)}</small>
        ${upload && uploading!==job.id && button('pkg-resume','继续上传','up','small',job.id)}
        ${['queued','running','uploading'].includes(job.status) && button('pkg-cancel','取消任务','close','small red',job.id)}
        ${['failed','interrupted','cancelled'].includes(job.status) && job.action!=='clean' && button('pkg-retry','重试任务','refresh','small',job.id)}
      </div></div>
    ${busy && html`<div class="between">${code(p.file || job.version)}<small>${size(current||0)}${total>0?' / '+size(total):''}</small></div>
      ${total>0?html`<progress aria-label="任务进度" class="pkg-progress" value="${current}" max="${total}"></progress>`:
        html`<progress aria-label="任务进度" class="pkg-progress"></progress>`}
      ${p.url&&code(p.url)}`}
    ${job.reused>0 && html`<small>${text('已复用的文件数')}　${job.reused}</small>`}
    ${job.error && problem(job.error)}
    ${job.failures?.length>0 && html`<details class="fold"><summary>下载失败记录</summary>
      ${job.failures.map(f=>html`<p>${code(f.url)} ${code(f.file)} ${text(f.error)}</p>`)}</details>`}
  </section>`
}

function render(data){
  const cfg=data.settings,cap=data.capabilities,direct=github(data)
  const selected=data.sources.filter(s=>cfg.mirrors.includes(s.url)||external(s.url)&&cfg.allow_official)
  const ready=data.releases.some(item=>item.version===cfg.version && (!cfg.digest||item.digest===cfg.digest) && (item.native.length || item.docker.length))
  const bytes=data.cache.reduce((n,r)=>n+r.bytes+r.partial,0)
  // The API keeps remote records separate so a node can choose them directly.
  // When a local row already lists those roots, show its file matrix only once.
  const distinct=data.releases.filter(r=>r.kind!=='remote'||!data.releases.some(local=>
    local.kind!=='remote' && local.version===r.version && local.digest===r.digest &&
    r.mirrors.every(root=>local.mirrors.includes(root)) && local.allow_official===r.allow_official &&
    Object.keys(local.files).length===Object.keys(r.files).length &&
    Object.keys(local.files).every(name=>local.files[name]===r.files[name])))
  const matched=distinct.filter(item=>item.version===cfg.version&&(!cfg.digest||item.digest===cfg.digest))
  const others=distinct.filter(r=>!matched.includes(r))
  return html`
    ${data.warnings.map(problem)}
    <section class="surface block pkg-stack">
      <div class="between"><div class="actions"><h2>${cfg.version}</h2>
        ${status(ready?'可用于接入':direct?'可直接接入':'尚未就绪',ready||direct?'ok':'warn')}
        ${!direct&&status(cfg.mirror_only?'仅使用指定镜像':'允许官方直连',cfg.mirror_only?'muted':'warn')}</div>
        <div class="actions">${selected.length>0&&button('pkg-action',actions.test,'pulse','small','test')}${cap.cache&&button('pkg-action',actions.import,'up','small','import')}</div></div>
      ${direct?html`<div class="between">
        <p data-i18n>节点能访问 GitHub 时，可直接复制接入命令。只有节点下载不便时，才需要面板提前缓存。</p>
        ${button('page','接入节点','next','primary','resources')}</div>`:
        cfg.digest?checksum(cfg.digest):!ready&&problem('请先在分发设置中填写从可信渠道独立取得的清单摘要。')}
      ${direct?'':ready?html`<div class="between"><p data-i18n>安装文件已核验。请确认新节点能访问下载地址并信任下载站证书。</p>
        ${button('page','接入节点','next','small','resources')}</div>`:
        html`<p data-i18n>选择受信镜像准备安装包，或从管理机离线导入。只读分发目录由控制器本机授权。</p>`}
      ${direct&&cfg.digest&&html`<details class="fold"><summary data-i18n>查看清单摘要</summary>${checksum(cfg.digest)}</details>`}
      ${cap.cache?html`<small data-i18n>缓存已启用。只会保存通过清单校验的节点安装文件。</small>`:
        notice(text('本机缓存已关闭或不可用。仍可使用只读分发目录和已核验的镜像。'))}
    </section>
    <div id="pkg-job-slot">${jobView(data.job)}</div>
    <section class="surface block pkg-stack">
      <div class="between"><h2 data-i18n>可用安装包</h2>${button('pkg-action',actions.verify,'refresh','small','verify')}</div>
      ${matched.length?matched.map(r=>release(r,data.releases.indexOf(r))):html`<p data-i18n>${direct?'尚未缓存。节点可直接从 GitHub 下载。':'未找到匹配此版本和摘要的安装包。'}</p>`}
      ${others.length>0&&html`<details class="fold"><summary>其他版本或摘要</summary>${others.map(r=>release(r,data.releases.indexOf(r)))}</details>`}
    </section>
    ${(!direct||selected.some(s=>s.release||s.error))&&html`<section class="surface block pkg-stack">
      <h2 data-i18n>镜像优先级</h2>
      <p data-i18n>检测会从控制器逐项下载并校验所选文件，不写入缓存。新节点的网络和 CA 信任可能不同。</p>
      ${selected.map((s,i)=>html`<div class="pkg-entry">
        <div class="between"><div class="actions"><strong>${i+1}</strong>${code(s.url)}</div>
        ${status(s.release?'检测通过':s.error?'不可用':'未检测',s.release?'ok':s.error?'bad':'muted')}</div>
        ${s.error && problem(s.error)}
        ${s.checked && !s.checked.startsWith('0001') && html`<small>${stamp(s.checked)}</small>`}
      </div>`)}
      ${!selected.length && html`<p data-i18n>未选择外部镜像。请用 --node-package-sources 在控制器本机授权 HTTPS 根地址，再到分发设置中选择。</p>`}
    </section>`}
    ${cap.cache && html`<section class="surface block pkg-stack">
      <div class="between"><h2 data-i18n>缓存占用</h2><strong>${size(bytes)}</strong></div>
      ${!data.cache.length&&html`<p data-i18n>暂无缓存。</p>`}
      ${data.cache.map(item=>html`<article class="pkg-entry"><div class="between">
        <div class="actions"><h3>${item.version}</h3><small>${size(item.bytes)}</small>
          ${item.partial>0&&html`<small>${text('暂存')} ${size(item.partial)}</small>`}</div>
        ${button('pkg-clean',actions.clean,'trash','small red',item.digest)}</div>
        ${checksum(item.digest)}</article>`)}
    </section>`}`
}

async function mount(){
  clearTimeout(pollTimer)
  const box=$('#node-packages')
  if(!box)return
  const data=await request(endpoint)
  if(!box.isConnected)return
  const primary=$('#pkg-prepare')
  if(primary)primary.innerHTML=data.capabilities.cache?button('pkg-action',github(data)?githubLabel:actions.prepare,'package','primary','prepare'):''
  box.innerHTML=render(data)
  box.packages=data
  if(active(data.job))watch(box,data.job.id)
}

function watch(box,id){
  clearTimeout(pollTimer)
  pollTimer=setTimeout(async()=>{
    if(!box.isConnected || ui.page!=='node-packages')return
    try {
      const job=await request(taskURL(id))
      if(!box.isConnected)return
      if(!active(job))return await mount()
      $('#pkg-job-slot',box).innerHTML=jobView(job)
      watch(box,id)
    } catch(err){
      if(!box.isConnected)return
      if(err.status===401)return window.dispatchEvent(new Event('session-expired'))
      if(err.status===404)return mount().catch(report)
      $('#pkg-job-slot',box).innerHTML=problem('暂时无法读取任务进度，正在重试。')
      watch(box,id)
    }
  },1200)
}

async function settings(){
  const data=await request(endpoint),cfg=data.settings
  const mirrors=data.sources.filter(s=>!external(s.url))
  const here=mirror(location.origin,false)
  open({title:'分发设置',wide:true,apply:'保存设置',body:html`
    ${github(data)&&notice(text('常规接入无需更改这里的设置。节点可直连 GitHub，面板也可按需缓存。'))}
    ${input('固定发布版本','version',cfg.version,html`required spellcheck="false" maxlength="12"`,'与要安装的发布包一致。开发版只能使用严格镜像或离线导入。')}
    ${input('SHA256SUMS 文件的 SHA-256','digest',cfg.digest,html`minlength="64" maxlength="64" spellcheck="false" autocomplete="off"`,
      '请从独立可信渠道取得。不要把未验证镜像同时提供的文件和摘要作为信任依据。')}
    ${input('节点可达的 HTTPS 下载基地址','public_url',cfg.public_url,html`spellcheck="false" autocomplete="off" maxlength="512" autocapitalize="off" placeholder="${here||'https://panel.example.com:9800'}"`,
      '仅供面板缓存和只读目录使用。留空时自动选择面板地址，直连 GitHub 无需填写。不要加版本号或文件名。')}
    ${here&&html`<button type="button" class="btn small plain" id="pkg-here" data-i18n>使用当前面板地址</button>`}
    <div id="pkg-loopback" hidden>${problem('回环地址只适用于新节点上已配置的下载隧道。远程节点请填写可访问的面板地址。')}</div>
    <h3 data-i18n>授权镜像与回源策略</h3>
    <p data-i18n>用箭头调整优先级。只允许控制器本机通过 --node-package-sources 授权的根地址。</p>
    <div id="pkg-roots">${mirrors.map(s=>html`<div class="pkg-source-row">
      <label class="check"><input type="checkbox" name="mirrors" value="${s.url}" ${cfg.mirrors.includes(s.url)?'checked':''}><span>${code(s.url)}</span></label>
      ${tool('pkg-up','上移','up')}${tool('pkg-down','下移','down')}</div>`)}
      ${!mirrors.length&&notice(text('本机尚未授权外部镜像。'))}</div>
    ${check('优先使用通过检测的外部镜像','prefer_mirrors',cfg.prefer_mirrors,'关闭时优先选择控制器已核验的本地文件。')}
    ${check('仅使用指定镜像','mirror_only',cfg.mirror_only,'禁止回退到 GitHub。关闭此项须控制器本机明确授权，仅限正式版。')}
    ${!data.capabilities.official&&notice(text('本机未授权官方直连。'))}
    ${check('我已核对发布版本、独立摘要和公开下载地址','confirm',false)}
    `,confirm:async d=>{
      if(!d.has('confirm'))throw new Error(t('请核对分发设置并确认。'))
      const strict=$('#sheet [name=mirror_only]').checked
      await request(endpoint+'/settings',{review:data.review,settings:{
        version:d.get('version').trim(),digest:d.get('digest').trim().toLowerCase(),mirrors:d.getAll('mirrors'),
        public_url:d.get('public_url').trim(),prefer_mirrors:d.has('prefer_mirrors'),mirror_only:strict,allow_official:!strict}})
      close()
      await mount()
      notify(t('分发设置已保存'))
    }})
  const field=$('#sheet [name=public_url]'),useHere=$('#pkg-here')
  const checkAddress=()=>{$('#pkg-loopback').hidden=!loopback(field.value.trim())}
  field.addEventListener('input',checkAddress)
  if(useHere)useHere.onclick=()=>{
    field.value=here
    checkAddress()
    field.focus()
  }
  checkAddress()
  const strict=$('#sheet [name=mirror_only]'),version=$('#sheet [name=version]')
  function sync(){
    strict.disabled=!data.capabilities.official||version.value.trim()==='dev'
    if(strict.disabled)strict.checked=true
  }
  version.addEventListener('input',sync)
  sync()
}
function reorder(el,up){
  const row=el.closest('.pkg-source-row')
  const target=up?row.previousElementSibling:row.nextElementSibling
  if(!target)return
  if(up)target.before(row)
  else target.after(row)
  el.focus()
}

function details(id){
  const item=$('#node-packages')?.packages?.releases[Number(id)]
  if(!item)return
  open({title:'文件详情',wide:true,body:html`
    <div class="between"><h3>${item.version}</h3>${status(labels[item.kind],'muted')}</div>
    ${copyField('pkg-digest-copy','清单摘要',item.digest)}
    ${item.mirrors.map((root,i)=>copyField('pkg-mirror-'+i,'下载根地址',root))}
    ${item.missing?.length>0&&html`${problem('以下文件未准备或核验失败。仅需补齐目标架构与部署方式需要的文件。')}
      ${code(item.missing.join(' · '))}`}
    <h3 data-i18n>已核验文件</h3>
    ${Object.keys(item.files).sort().map(name=>html`<div class="pkg-hash"><strong translate="no">${name}</strong>${code(item.files[name])}</div>`)}
  `})
}

export default {id:'node-packages',label:'节点安装包',group:'节点运维',icon:'package',view,mount,
  actions:{'pkg-settings':settings,'pkg-action':action=>choose(action),'pkg-clean':digest=>choose('clean',digest),
    'pkg-up':(_,el)=>reorder(el,true),'pkg-down':(_,el)=>reorder(el,false),'pkg-details':details,
    'pkg-cancel':id=>changeJob(id,'cancel'),'pkg-retry':id=>changeJob(id,'retry'),'pkg-resume':id=>resume(id)}}

const uploadPicker=html`<label class="field pkg-file"><span>选择离线安装文件</span>
  <input type="file" multiple required name="packages">
  <small>选择同级 SHA256SUMS 和所需文件，或选择包含这些文件的单个 ZIP。ZIP 上限 4 GiB，不能包含子目录。</small></label>`
// Match the controller's distribution.NodeLimit allowlist. The server
// selects only the requested architecture and verifies every uploaded file.
const allowed=/^(?:join-node\.sh|setup-bbr\.sh|install\.sh|install-panel-docker\.sh|load-image\.sh|hopaxis-manage\.sh|hopaxis-manage-linux\.py|hopaxis-node\.service|hopaxis-drivers\.json|hopaxis-linux-(?:amd64|arm64|armv7)|hopaxis-(?:drivers|docker|tools)-linux-(?:amd64|arm64|armv7)\.tar\.gz|hopaxis-(?:forwardxwg|offline|dev)-linux\.tar\.gz)$/
const readBase64=blob=>new Promise((resolve,reject)=>{
  const reader=new FileReader()
  reader.onload=()=>resolve(reader.result.split(',')[1])
  reader.onerror=()=>reject(new Error(t('无法读取本机文件，请重新选择。')))
  reader.readAsDataURL(blob)
})

function selectedFiles(formData){
  const picked=formData.getAll('packages')
  if(picked.length===1&&/\.zip$/i.test(picked[0].name))return new Map([['bundle.zip',picked[0]]])
  const result=new Map()
  for(const file of picked){
    if(file.name!=='SHA256SUMS'&&!allowed.test(file.name))continue
    if(result.has(file.name))throw new Error(t('请选择没有重名项的发布文件。'))
    result.set(file.name,file)
  }
  return result
}

async function choose(action,digest){
  const data=await request(endpoint)
  const cfg=data.settings
  if(active(data.job))throw new Error(t('请等待当前任务结束或先取消任务。'))
  if(['import','prepare'].includes(action)&&!data.capabilities.cache){
    return open({title:actions[action],body:problem('本机缓存已关闭或不可用。仍可使用只读分发目录和已核验的镜像。')})
  }
  const req={action,review:data.review}
  if(action==='clean'){
    const item=data.cache.find(r=>r.digest===digest)
    if(!item)throw new Error(t('缓存列表已改变，请刷新后重试。'))
    return preview({...req,version:item.version,digest:item.digest},null,false)
  }
  if(action==='verify')return preview(req,null,false)
  if(action==='prepare'&&cfg.digest&&!cfg.mirrors.length&&!cfg.allow_official){
    return open({title:actions.prepare,body:notice(text('尚未选择在线源。已有同版发布文件可直接离线导入，或在分发设置中选择获准的镜像。')),
      secondary:html`${button('pkg-settings','分发设置','settings','small')}${button('pkg-action',actions.import,'up','primary','import')}`})
  }
  const direct=github(data)&&action!=='import'
  if(!cfg.digest&&!direct||action!=='import'&&!cfg.mirrors.length&&!cfg.allow_official){
    return open({title:actions[action],body:problem(!cfg.digest?'请先在分发设置中填写从可信渠道独立取得的清单摘要。':'请先选择本机已授权的 HTTPS 镜像。'),
      secondary:button('pkg-settings','分发设置','settings','primary')})
  }
  const quick=direct&&action==='prepare'
  open({title:quick?githubLabel:actions[action],apply:quick?'开始下载':'预览操作',body:html`
    <div class="between"><h3>${cfg.version}</h3>${status(cfg.mirror_only?'仅使用指定镜像':'允许官方直连','muted')}</div>
    ${cfg.digest?checksum(cfg.digest):notice(text('运行时读取官方仓库的同版清单摘要并核验。'))}
    <h3 data-i18n>Linux 架构</h3>
    <div class="checks">${arches.map(a=>check(a,a,a==='amd64'))}</div>
    <h3 data-i18n>选择安装内容</h3>
    ${check('Linux 原生 · systemd','native',true)}
    ${check('同时安装外置 Realm 和 GOST','drivers',false,'优先使用对应架构的小包。旧版本会使用包含驱动和许可证的完整离线归档。')}
    ${check('Docker 离线镜像','docker',quick,'Compose 和独立 Docker 使用同一镜像归档。')}
    ${action==='import'?uploadPicker:action==='test'?notice(text('检测会从控制器逐项下载并校验所选文件，不写入缓存。新节点的网络和 CA 信任可能不同。')):
      quick?notice(text('控制器从 GitHub 下载所选文件。核验通过后，节点可通过 HTTPS 免登录下载这些公开文件。')):
      notice(text('控制器将复用已核验的文件，缺失文件按镜像顺序下载。'))}
    `,confirm:async d=>{
      req.selection={architectures:arches.filter(a=>d.has(a)),native:d.has('native'),docker:d.has('docker'),drivers:d.has('drivers')}
      let files
      if(action==='import'){
        files=selectedFiles(d)
        const manifest=files.get('SHA256SUMS')
        if(!files.has('bundle.zip')){
          if(!manifest || manifest.size>1024*1024)throw new Error(t('请选择不超过 1 MiB 的 SHA256SUMS 和安装文件，或选择 ZIP 包。'))
          req.manifest=await readBase64(manifest)
          files.delete('SHA256SUMS')
        } else delete req.manifest
        req.files=Array.from(files,([name,file])=>({name,size:file.size}))
      }
      if(quick){
        // The selection, version, origin and publication scope are all
        // visible in this dialog. Still require the server's single-use
        // approval tied to this session, configuration and exact selection.
        const checked=await request(endpoint+'/preview',req)
        if(checked.job.version!==cfg.version||checked.job.digest!==cfg.digest||
           !checked.settings.allow_official||checked.settings.mirror_only||checked.settings.mirrors.length)
          throw new Error(t('分发设置已更新，请重新核对'))
        await request(endpoint+'/jobs',{...req,approval:checked.approval})
        close()
        await mount()
        return
      }
      await preview(req,files,true)
    }})
  const native=$('#sheet [name=native]'),drivers=$('#sheet [name=drivers]')
  native.onchange=()=>{drivers.disabled=!native.checked;if(drivers.disabled) drivers.checked=false}
}

async function preview(req,files,push){
  const result=await request(endpoint+'/preview',req)
  const {job,settings:cfg}=result
  const sel=job.selection,remove=req.action==='clean'
  const deploy=[sel.native?'Linux · systemd':'',sel.drivers?'Realm + GOST':'',sel.docker?'Docker':''].filter(Boolean)
  open({title:'核对分发操作',push,danger:remove,apply:actions[req.action],body:html`
    <div class="between"><h3 data-i18n>${actions[req.action]}</h3><strong>${job.version}</strong></div>
    ${job.digest&&checksum(job.digest)}
    ${sel.architectures?.length>0&&html`<p>${sel.architectures.join(' / ')}　${deploy.join(' · ')}</p>`}
    ${remove?problem('将删除此版本和摘要的公开缓存及暂存文件。旧安装命令可能失效，已安装节点不受影响。'):
      req.action==='verify'?notice(text('重新核验控制器缓存和本机只读目录中的文件，不访问网络。')):
      req.action==='import'?html`<p data-i18n>仅上传下列文件。服务端会检查独立清单和所有选定制品。</p>
        ${job.uploads.map(file=>html`<div class="between">${code(file.name)}<small>${size(file.size)}</small></div>`)}`:
      html`<ol class="pkg-sources">${cfg.mirrors.map((root,i)=>html`<li><small>${i+1}</small>${code(root)}</li>`)}</ol>
      ${cfg.allow_official&&problem('镜像不可用时允许控制器访问官方发布站。')}`}
    ${['prepare','import'].includes(req.action)&&notice(text('核验通过后，所选公开安装文件可直接通过 HTTPS 下载，无需登录。请确认分发许可。'))}
    ${check('已核对操作范围和影响','confirm',false)}
    `,confirm:async d=>{
      if(!d.has('confirm'))throw new Error(t('请核对操作范围和影响。'))
      const started=await request(endpoint+'/jobs',{...req,approval:result.approval})
      close()
      if(started.status==='uploading')startUpload(started,files)
      await mount()
    }})
}

function startUpload(job,files){
  if(uploading===job.id)return
  const page=ui.state
  uploading=job.id
  const run=async()=>{
    for(const u of job.uploads){
      const file=files.get(u.name)
      if(u.size===u.offset)continue
      if(!file||file.size!==u.size)throw new Error(t('请重新选择原始文件，文件名和大小须一致。'))
      for(let offset=u.offset;offset<u.size;){
        if(uploading!==job.id || !ui.state || ui.state.staff || page.version!==ui.state.version)return
        const chunk=file.slice(offset,offset+2*1024*1024)
        const data=await readBase64(chunk)
        if(uploading!==job.id)return
        await request(taskURL(job.id)+'/chunk',{name:u.name,offset,data})
        offset+=chunk.size
      }
    }
  }
  run().catch(err=>{
    if(uploading!==job.id)return
    if(err.status===401)window.dispatchEvent(new Event('session-expired'))
    else report(err)
  }).finally(()=>{
    if(uploading===job.id)uploading=''
    if(ui.page==='node-packages' && ui.state)mount().catch(report)
  })
}

async function resume(id){
  const job=await request(taskURL(id))
  if(job.status!=='uploading')return mount()
  open({title:'继续上传',apply:'继续上传',body:html`${uploadPicker}
    ${job.uploads.filter(u=>u.offset<u.size).map(u=>html`<div class="between">${code(u.name)}<small>${size(u.offset)} / ${size(u.size)}</small></div>`)}`,
    confirm:async d=>{
      const files=selectedFiles(d)
      if(job.uploads.some(u=>u.offset!==u.size && files.get(u.name)?.size!==u.size)){
        throw new Error(t('请重新选择原始文件，文件名和大小须一致。'))
      }
      close()
      startUpload(job,files)
      await mount()
    }})
}

async function changeJob(id,action){
  const result=await request(taskURL(id)+'/'+action,{})
  if(action==='cancel'&&uploading===id)uploading=''
  await mount()
  if(result.status==='uploading')return resume(id)
}
