import {html,$,$$,select,input,check,notice,makeID,button,options} from './ui.js'
import {open,close,notify} from './sheet.js'
import {request} from './localized-request.js'
import {t} from './i18n.js'
import {enumSelect} from './self-grant.js'
import {sourceName} from './self-editor.js'
import {fromRule,exportParts,importParts} from './self-transfer.js'

const path='/portal/selfservice'
const pending=new Map()
let identity=''
const statusNames={failed:'失败',succeeded:'已生效',skipped:'已跳过',ready:'可以提交',pending:'等待节点确认',rolling_back:'正在回退'}
const formats=[['json','JSON · HopAxis v1'],['txt','TXT · 主机与端口'],['ny','ny / Nyanpass']]
function convert(convertFile,...args){
  try{return convertFile(...args)}
  catch(error){
    if(error instanceof Error)error.message=t(error.message)
    throw error
  }
}
function verify(data){
  if(!data||data.account!==$('#selfservice-portal')?.dataset.account)throw new Error(t('登录状态已变更'))
}
export function resetImports(account){
  if(account!==identity){pending.clear();identity=account}
}
window.addEventListener('session-expired',()=>resetImports(''))
function rowResults(result){
  return html`<div class="self-results">
     <div class="between"><h3>${t('原始行号与结果')}</h3>
      <b>${result.accepted} / ${result.rows.length}</b>
     </div>
     ${result.rows.map(row=>html`<div class="self-result">
        <code>#${row.line} · ${row.port||'—'}</code>
        <span class="${row.state==='failed'?'self-reasons':''}">${t(statusNames[row.state]||row.state)}</span>
        <small>${t(row.message||'')}</small>
     </div>`)}
   </div>`
}

async function preview(data,body,refresh,push=true) {
  verify(data)
  const {account,version,revision}=data
  const original={account,version,revision,key:makeID('batch'),action:'batch',batch:body}
  const plan=await request(path,{...original,preview:true})
  verify(data)
  const errors=plan.rows.filter(row=>row.state==='failed')
  open({title:'逐行核对自助规则',apply:'仅提交通过的规则',wide:true,push,
    body:html`${notice(t('预览不占端口。将按已核准的明细一次提交，节点拒绝时整批回退。'))}
       ${rowResults(plan)}
       ${!!errors.length&&notice(t('失败行不会提交。可保留原始行号和指定端口，仅重试失败行。'),'warn')}`,
    secondary:errors.length&&button('self-review-failures','修正失败行','edit','small'),
    confirm:plan.accepted?async()=>{
      verify(data)
      const result=await request(path,{...original,batch:{...body,ticket:plan.ticket}})
      verify(data)
      pending.delete('correction')
      const failed=new Set(result.rows?.filter(x=>x.state==='failed').map(x=>x.line))
      pending.set('last',body)
      pending.set('retry',body.rows.filter(v=>failed.has(v.line)))
      close()
      notify(t('批量变更已提交，请等待节点确认。'))
      await refresh()
    }:undefined})
  pending.set('correction',{data,body,lines:errors.map(v=>v.line),refresh})
}
function correct(data,body,lines,refresh){
  verify(data)
  const subset=body.rows.filter(row=>lines.includes(row.line))
  if(!subset.length)throw new Error(t('没有可以重试的失败行。'))
  open({title:'修正失败行',apply:'重新预览',wide:true,push:true,
    body:html`${notice(t('保留原始行号。只调整失败行的字段，未选中行不会再次提交。'))}
       <label class="field"><span>JSON</span>
       <textarea rows="12" name="failed_rows" spellcheck="false" data-i18n-skip>${JSON.stringify(subset,null,2)}</textarea></label>`,
    confirm:d=>{
      let fixed
      try{fixed=JSON.parse(d.get('failed_rows'))}catch{throw new Error(t('请核对 JSON 格式。'))}
      if(!Array.isArray(fixed)||!fixed.length||fixed.some(r=>!lines.includes(r.line)))throw new Error(t('只能重试原有失败行。'))
      return preview(data,{version:1,rows:fixed,auto_fill:!!body.auto_fill},refresh)
    }})
}
export function correctPreview(){
  const c=pending.get('correction')
  if(!c)throw new Error(t('预览已过期，请重新导入。'))
  return correct(c.data,c.body,c.lines,c.refresh)
}
export function batchHistory(data,refresh){
  if(!data.batch)return
  const previous=pending.get('last')
  const lines=data.batch.rows.filter(r=>r.state==='failed').map(r=>r.line)
  open({title:'上次批量结果',wide:true,apply:'仅重试失败行',
    body:html`${rowResults(data.batch)}
      ${!!lines.length&&!previous&&notice(t('可对照原始行号重新导入失败内容。'))}`,
    confirm:lines.length&&previous?()=>correct(data,previous,lines,refresh):undefined})
}

function allocation() {
  return html`${input('入口端口列表或范围（可选）','batch_ports','',html`placeholder="20001,20005-20009" maxlength="4096"`,
     '先处理逐行指定的端口，再按列表顺序补齐空白行。指定端口冲突不会自动替换。')}
   ${check('对剩余未指定端口的行自动分配','auto_fill',false,'仍须每个授权允许自动分配。')}`
}
export function bulkEdit(data,rows,refresh) {
  if(!rows.length)throw new Error(t('请先选择可操作的规则。'))
  if(rows.length>500)throw new Error(t('每批最多 500 条，请分批操作。'))
  const sources=[...new Set(rows.map(v=>v.source))]
  const source=data.sources.find(s=>s.id===sources[0])
  const items=[['start','启用'],['stop','停用'],['restart','重启'],['copy','复制规则'],['delete','删除'],
    ['target','更换目标'],['ports','调整入口端口']]
  if(sources.length===1&&source?.valid)items.push(['template','更换已授权模板'])
  open({title:t('批量操作')+' · '+rows.length,apply:'逐行预览',wide:true,
    body:html`${enumSelect('操作','bulk_action',items,'stop')}
      <section data-bulk-target>
        ${enumSelect('落地模式','bulk_mode',[['custom','自定义落地'],...(sources.length===1&&source?.grant.destinations?.length?[['fixed','固定落地']]:[])],'custom')}
        <div class="fields" data-bulk-custom>${input('目标 IP 或获准域名','bulk_host','',html`maxlength="253"`)}
          ${input('目标端口','bulk_port','',html`type="number" min="1" max="65535"`)}</div>
        <div data-bulk-fixed>${select('固定落地','bulk_destination',(source?.grant.destinations||[]).map(v=>[v.id,v.label]))}</div>
      </section>
      <section data-bulk-template>${select('线路模板','bulk_template',(source?.templates||[]).map(v=>[v.id,v.label]))}
        ${notice(t('只在当前授权来源内更换模板，已用流量和计费来源保留。'))}</section>
      <section data-bulk-alloc>${allocation()}</section>
      ${notice(t('修改或删除可能中断连接。重启不会唤醒暂停规则，删除后无法恢复。'),'warn')}`,
    confirm:d=>{
      const op=d.get('bulk_action')
      const batch={version:1,rows:[]}
      if(['ports','copy'].includes(op))Object.assign(batch,{auto_fill:d.has('auto_fill'),ports:d.get('batch_ports').trim()})
      batch.rows=rows.map((v,i)=>{
        const row={line:i+1,rule:{action:op,id:v.id}}
        if(['target','template','ports','copy'].includes(op)){
          const rule={...fromRule(v),id:v.id,action:op==='copy'?'copy':'update'}
          if(op==='copy'||op==='ports')delete rule.port
          if(op==='copy'){
            rule.name=(rule.name+' '+t('副本')).slice(0,60)
            row.groups=v.groups||[]
            row.paused=!!v.disabled
          }
          if(op==='template')rule.template=d.get('bulk_template')
          if(op==='target'){
            delete rule.targets;delete rule.destination;delete rule.target_host;delete rule.target_port
            rule.destination_mode=d.get('bulk_mode')
            if(rule.destination_mode==='custom'){
              rule.target_host=d.get('bulk_host').trim();rule.target_port=+d.get('bulk_port')
            }else rule.destination=d.get('bulk_destination')
          }
          row.rule=rule
        }
        return row
      })
      return preview(data,batch,refresh)
    }})
  const sync=()=>{
    const op=$('#sheet [name=bulk_action]').value
    $('#sheet [data-bulk-target]').hidden=op!=='target'
    $('#sheet [data-bulk-custom]').hidden=$('#sheet [name=bulk_mode]').value!=='custom'
    $('#sheet [data-bulk-fixed]').hidden=!$('#sheet [data-bulk-custom]').hidden
    $('#sheet [data-bulk-template]').hidden=op!=='template'
    $('#sheet [data-bulk-alloc]').hidden=!['ports','copy'].includes(op)
  }
  $('#sheet form').addEventListener('change',sync)
  sync()
}

export function importRules(data,refresh){
  const sources=data.sources.filter(s=>s.valid&&s.remaining>0)
  if(!sources.length)throw new Error(t('没有可用的授权名额，请先核对权限。'))
  open({title:'批量导入个人规则',apply:'逐行预览',wide:true,
    body:html`<section class="self-import">
      ${enumSelect('文件格式','import_type',formats,'txt')}
      <div class="fields" data-mapping>
        ${select('授权来源','import_source',sources.map(s=>[s.id,sourceName(s)]))}
        ${select('线路模板','import_template',[])}${select('协议','import_protocol',[])}
      </div>
      <label class="field"><span data-i18n>文件（可选择多个 JSON 分片）</span>
        <input name="import_files" type="file" multiple accept=".txt,.json,.ndjson,.jsonl"></label>
      <label class="field"><span data-i18n>或粘贴规则</span><textarea rows="6" name="import_text" spellcheck="false" placeholder="20001:[2606:4700::1]:443" data-i18n-skip></textarea></label>
      <small data-i18n>总计最多 4 MiB、5000 条，每批预览和提交至多 500 条。多个 JSON 分片按原始顺序组合。</small>
      <div data-import-ny>${notice(t('ny 仅导入安全映射的目标、入口和发送方式，所有新规则保存为停用。'))}</div>
      ${allocation()}
    </section>`,
    confirm:async d=>{
      const files=d.getAll('import_files').filter(f=>f.name)
      if(files.length>10||files.reduce((n,f)=>n+f.size,0)>4*1024*1024)throw new Error(t('文件总计最多 4 MiB，最多 10 片。'))
      const raw=d.get('import_text').trim()
      if(files.length&&raw)throw new Error(t('请选择文件或粘贴内容其中一种。'))
      const input=files.length?await Promise.all(files.map(f=>f.text())):[raw]
      const chunks=convert(importParts,input,d.get('import_type'),{source:d.get('import_source'),template:d.get('import_template'),protocol:d.get('import_protocol')})
      const next=index=>preview(data,{rows:chunks[index],version:1,auto_fill:d.has('auto_fill'),ports:d.get('batch_ports').trim()},refresh)
      if(chunks.length===1)return next(0)
      pending.set('import',{chunks,auto:d.has('auto_fill')})
      open({title:'选择批次',apply:'逐行预览',push:true,body:html`${select('原始行范围','part',chunks.map((rows,i)=>[String(i),rows[0].line+'–'+rows.at(-1).line]))}
        ${notice(t('每片单独核对。前一片完成后，使用继续导入选择下一片。'))}`,
        confirm:part=>next(+part.get('part'))})
    }})
  const box=$('#sheet .self-import')
  const field=name=>$('[name="'+name+'"]',box)
  const sync=event=>{
    const src=sources.find(s=>s.id===field('import_source').value)
    if(!event||event.target.name==='import_source')
      field('import_template').innerHTML=html`${options(src.templates.map(v=>[v.id,v.label]))}`
    if(!event||['import_source','import_template'].includes(event.target.name)){
      const tpl=src.templates.find(v=>v.id===field('import_template').value)
      field('import_protocol').innerHTML=html`${options((tpl?.protocols||[]).map(v=>[v,v.toUpperCase()]))}`
    }
    $('[data-mapping]',box).hidden=field('import_type').value==='json'
    $('[data-import-ny]',box).hidden=field('import_type').value!=='ny'
  }
  box.addEventListener('change',sync)
  sync()
}
export function canContinue(){return pending.has('import')}
export function continueImport(data,refresh){
  const item=pending.get('import')
  if(!item)return
  open({title:'继续导入',apply:'逐行预览',body:html`${select('原始行范围','part',item.chunks.map((rows,i)=>[String(i),rows[0].line+'–'+rows.at(-1).line]))}${allocation()}`,
    confirm:d=>preview(data,{version:1,rows:item.chunks[+d.get('part')],auto_fill:d.has('auto_fill'),ports:d.get('batch_ports').trim()},refresh)})
}

export function exportRules(data,rows) {
  verify(data)
  if(!rows.length)throw new Error(t('请先选择可操作的规则。'))
  open({title:t('导出本人规则')+' · '+rows.length,apply:'生成文件',body:html`
    ${enumSelect('文件格式','export_type',formats,'json')}
    ${notice(t('JSON 保留授权引用、分组和规则选项。TXT 只含入口端口与单目标地址。ny 不保存个人分组及其他高级设置。'))}
    <div id="self-download"></div>`,confirm:async d=>{
      const snapshot=await request(path+'?account='+encodeURIComponent(data.account))
      verify(snapshot)
      if(snapshot.version!==data.version||snapshot.revision!==data.revision)throw new Error(t('规则已经变化，请刷新。'))
      const ids=new Set(rows.map(r=>r.id))
      const authorized=snapshot.rules.filter(r=>ids.has(r.id)&&!r.readonly)
      if(authorized.length!==rows.length)throw new Error(t('部分规则已无权导出。'))
      const output=convert(exportParts,authorized,d.get('export_type'),snapshot.sources,makeID('transfer'))
      const box=$('#self-download')
      box.innerHTML=html`${output.map((f,i)=>html`<button type="button" class="btn" data-piece="${i}">${t('下载')} ${f.name}</button>`)}`
      box.onclick=event=>{
        const btn=event.target.closest('[data-piece]')
        if(!btn||$('#selfservice-portal')?.dataset.account!==data.account)return
        const item=output[+btn.dataset.piece]
        const link=document.createElement('a')
        link.href=URL.createObjectURL(new Blob([item.body],{type:'text/plain;charset=utf-8'}))
        link.download=item.name;link.click()
        setTimeout(()=>URL.revokeObjectURL(link.href),3000)
      }
    }})
}
