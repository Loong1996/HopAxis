import {html, $, input, select, check, details, stamp, status, notice, button} from './ui.js'
import {request, ui, find, name} from './state.js'
import {open, close, notify, copyField} from './sheet.js'

export const quote = value => "'" + String(value).replaceAll("'", "'\\''") + "'"
const endpoint = id => '/onboarding/'+encodeURIComponent(id)
const deployments = [['compose','Docker Compose（推荐）'],['docker','Docker Run（独立）'],['native','Linux · systemd']]
const updateCheck = 'sh ./setup-updates.sh docker node --project hopaxis-node --file /etc/hopaxis/compose-node/compose.yaml'
const digestPattern = /^[a-f0-9]{64}$/
const versionPattern = /^(dev|v2\.\d{1,4}\.\d{1,4})$/
const hostPattern = /^https:\/\/(?:[a-zA-Z0-9_.-]+|\[[a-fA-F0-9:]+\])(?::[0-9]{1,5})?$/

function validOrigin(value) {
  if (!hostPattern.test(value)) return false
  try {
    const u = new URL(value)
    return !!u.hostname && u.port!=='0'
  } catch { return false }
}
function validMirror(value) {
  const [origin,...path] = value.slice(8).split('/')
  return value.startsWith('https://') && validOrigin('https://'+origin) &&
    path.every(part=>/^[a-zA-Z0-9_.~-]+$/.test(part) && part!=='.' && part!=='..') &&
    !/(^|\.)(github\.com|githubusercontent\.com|ghcr\.io)\.*$/i.test(new URL(value).hostname)
}

// This recipe accepts only public installation parameters. A separate hidden
// terminal prompt reads each secret, even on a machine with shell history.
function recipe({id,fingerprint}, address, mode, source, version, mirror, digest, proxy, drivers) {
  if (!validOrigin(address)) throw new Error('管理地址只填 https://主机:端口，请去掉路径、账号和查询参数。')
  if (!/^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$/.test(id) || !digestPattern.test(fingerprint) ||
      !versionPattern.test(version) || !deployments.some(([key])=>key===mode)) throw new Error('请核对节点 ID、控制器指纹与版本。')
  const args = ' --controller '+quote(address)+' --fingerprint '+quote(fingerprint)+' --id '+quote(id)
  const install = mode==='compose'?'docker --compose':mode
  let run = 'sh ./join-node.sh '+install+args+(proxy?' --proxy':'')+(drivers && mode==='native'?' --drivers':'')
  const lines = ['(', 'set -eu', 'umask 077', 'export HOPAXIS_VERSION='+quote(version)]
  if (source==='offline') {
    run += ' --offline .'
  } else {
    const strict = source!=='official'
    if (strict && !validMirror(mirror)) throw new Error('请提供无账号、参数和片段的国内 HTTPS 镜像根目录。')
    if (!strict && version==='dev') throw new Error('开发版仅支持严格镜像或离线目录。')
    if (!digestPattern.test(digest)) throw new Error('请填入可信渠道核对的 SHA256SUMS 文件摘要，须为 64 位十六进制。')
    const base = (strict?mirror:'https://github.com/Loong1996/HopAxis/releases/download')+'/'+version
    lines.push('export HOPAXIS_MIRROR_ONLY='+(strict?1:0),'export HOPAXIS_MIRRORS='+quote(strict?mirror:''),
      'export HOPAXIS_SUMS_SHA256='+quote(digest),'work=$(mktemp -d)',`trap 'rm -rf "$work"' EXIT`,
      'cd "$work"', 'for file in SHA256SUMS join-node.sh; do',
      `  curl -q -fsSL --globoff --proto '=https' --proto-redir '=https' --max-redirs ${strict?0:10} --max-time 90 --max-filesize 4194304 ${quote(base)}/"$file" -o "$file"`,
      'done',`printf '%s  SHA256SUMS\\n' "$HOPAXIS_SUMS_SHA256" | sha256sum -c -`,
      `sum=$(awk '{sub(/^\\*/, "", $2)} $2=="join-node.sh"{if (++n>1 || NF!=2 || length($1)!=64 || $1~/[^0-9a-fA-F]/) exit 1; print $1} END{if(n!=1) exit 1}' SHA256SUMS)`,
      `printf '%s  join-node.sh\\n' "$sum" | sha256sum -c -`)
  }
  lines.push(run,')')
  return {command:lines.join('\n'),args}
}

const phases = {
  new:['尚未签发','muted'],pending:['等待登记','warn'],expired:['令牌已过期','bad'],
  registered:['已登记，等待首次上报','warn'],offline:['已登记，当前离线','warn'],
  online:['已收到心跳','ok'],revoked:['身份已撤销','muted'],
}
function progress(data) {
  return html`<div class="between">
    <strong>${data.id}</strong>${status(...phases[data.phase])}
    <small>${data.expires_at?'令牌有效至 '+stamp(data.expires_at):data.last_seen?'上次上报 '+stamp(data.last_seen):''}</small>
  </div>
  ${data.online && html`<p>管理连接在线 · ${data.version || '未报告版本'} · 节点配置版本 ${data.revision || 0}。请在节点详情核对驱动和线路可用性。</p>`}
  ${data.issue && notice('节点上次报告了配置或计量问题，请打开节点详情检查。','warn')}`
}

function composeUpdates(version) {
  if (version==='dev') return notice('在终端按回车清空令牌。开发版仅用于测试，换到支持更新中心的正式版后再授权。')
  return html`
    <h3>可选 · 接入更新中心</h3>
    <p>在终端按回车清空令牌。向导部署的 Compose 默认关闭更新权限。仅支持正式版和本机 systemd。</p>
    <p>管理员备份后，用干净的 root 终端进入已核验的同版 Linux 离线包目录。缺少宿主机程序时先运行 <code>sh ./install.sh --offline .</code>。</p>
    ${copyField('join-update-check','只预检，不重建容器',updateCheck)}
    <small>在维护窗口确认授权后，给预检命令追加 --apply。首次授权会重建该节点并断开连接。</small>`
}

// Poll only while this particular dialog is visible. Never infer a heartbeat
// from the installation command, the presence of a certificate or a timer.
function watch(data) {
  const box = $('#join-progress'), secret = $('#join-secret')
  const deploy = $('#join-install [name="deploy"]')
  let refreshed=false
  const poll = async()=>{
    if (!box.isConnected) return
    try {
      if (!document.hidden) {
        const latest = await request(endpoint(data.id))
        if (!box.isConnected) return
        const changed = latest.review!==data.review
        if (changed && !secret) {
          $('button[type="submit"]',box.closest('form')).disabled=true
        }
        if (secret && (latest.phase!=='pending' || changed)) {
          secret.replaceChildren()
          $('#join-install')?.remove()
        }
        box.innerHTML = html`${progress(latest)}
          ${changed && (!secret || latest.phase==='pending') && notice('凭据或目录已改变，请重新打开向导核对。','warn')}
          ${(latest.phase==='expired' || latest.phase==='revoked') && notice('请重新打开向导签发新令牌。','warn')}`
        if (latest.phase==='expired' || latest.phase==='revoked' || latest.phase==='new') return
        if (latest.online && secret && !refreshed) {
          if (deploy?.value==='compose') $('#join-updates').innerHTML=composeUpdates(latest.version)
          await ui.refresh()
          refreshed=true
        }
      }
    } catch (err) {
      if (!box.isConnected) return
      if (err.status===401) return window.dispatchEvent(new Event('session-expired'))
      box.innerHTML = notice('暂时无法读取接入进度，将自动重试。'+err.message,'warn')
      if (err.status===404 || err.status===403) {
        secret?.replaceChildren()
        return
      }
    }
    setTimeout(poll,refreshed?10000:3000)
  }
  setTimeout(poll,2500)
}

async function install(data) {
  const {id,fingerprint} = data
  const address = ui.state.controller || location.origin
  const version = (ui.state.version || '').replace(/^2\./,'v2.')
  let releases=[]
  try { releases = await request('/releases') }
  catch (err) { if (err.status===401) throw err }
  const mirrors = releases.filter(r=>versionPattern.test(r.version) && digestPattern.test(r.digest) &&
    digestPattern.test(r.files?.['join-node.sh']) && validMirror(location.origin+'/releases'))
  const options = [...mirrors.map(r=>[r.version,'控制器国内镜像 · '+r.version]),
    ['offline','已核验的本地发布目录'], ['mirror','自建国内镜像'], ['official','官方发布页']]
  const preferred = mirrors.find(r=>r.version===version)?.version || 'offline'
  open({title:name('nodes',id)+' · 安装与接入',wide:true,body:html`
    <div id="join-progress" aria-live="polite">${progress(data)}</div>
    <div id="join-install" class="field">
      <h3>1　核对管理连接</h3>
      ${input('Node 可达的管理地址','manager',address,html`spellcheck="false" autocomplete="off"`,
        '业务地址 '+find('nodes',id).address+' 用于转发。请用可信的控制器日志核对以下公钥指纹。')}
      <code>${fingerprint}</code>
      <div class="checks">
        ${check('经代理连接管理端','viaProxy',false,'只在 SSH 隐藏提示中输入代理，不影响业务流量。')}
        ${check('安装外置 Realm 和 GOST','withDrivers',false,'Docker 镜像已内置。')}
      </div>
      <h3>2　在新机的 root 终端运行</h3>
      <div class="fields">
        ${select('部署方式','deploy',deployments,'compose')}
        ${select('文件来源','source',options,preferred)}
      </div>
      ${input('发布版本','releaseVersion',version,html`spellcheck="false"`)}
      ${input('镜像根目录','mirrorRoot','',html`placeholder="https://download.example.cn" spellcheck="false"`)}
      ${input('SHA256SUMS 文件的 SHA-256','manifest','',html`spellcheck="false" autocomplete="off"`)}
      <div id="join-command" class="field"></div>
    </div>
    <div id="join-secret" class="field">
      <h3>3　终端提示后单独粘贴令牌</h3>
      ${copyField('join-token','一次性登记令牌',data.token,true)}
      <small>只显示一次，禁止在命令行输入。等待本页显示真实心跳，关闭向导后可重新查看接入状态。</small>
    </div>
    <div id="join-updates"></div>`,secondary:button('revoke','撤销凭据','lock','red',id)})
  delete data.token
  const target = $('#join-command'), form=target.closest('form'), fields=form.elements
  const refresh = ()=>{
    const mode=fields.deploy.value, source=fields.source.value
    const hosted=mirrors.find(r=>r.version===source)
    const manual=source==='mirror' || source==='official'
    fields.mirrorRoot.closest('label').hidden=source!=='mirror'
    fields.manifest.closest('label').hidden=!manual
    fields.releaseVersion.closest('label').hidden=!!hosted
    fields.withDrivers.disabled=mode!=='native'
    const v=hosted?.version || fields.releaseVersion.value.trim()
    const mirror=hosted?location.origin+'/releases':fields.mirrorRoot.value.trim().replace(/\/+$/,'')
    const digest=hosted?.digest || fields.manifest.value.trim().toLowerCase()
    try {
      if (hosted && !hosted.mirror_scripts?.includes(mode==='native'?'install.sh':'load-image.sh')) {
        throw new Error('该目录缺少支持镜像隔离的同版安装器，请选择其他发布目录。')
      }
      const {command,args}=recipe(data,fields.manager.value.trim(),mode,source,v,mirror,digest,fields.viaProxy.checked,fields.withDrivers.checked)
      const image=v==='dev'?'hopaxis:dev':'ghcr.io/loong1996/hopaxis:'+v.slice(1)
      target.innerHTML=html`
        ${mode==='compose' && notice('仅限新机。使用本机 Compose 插件、独立项目和全新数据卷。更新默认关闭，正式版可由管理员授权接入更新中心。')}
        ${mode==='docker' && notice('独立容器使用全新匿名卷。若要接入更新中心，请在新机选择 Docker Compose。')}
        ${source==='offline'?notice('请先核验发布包并进入含 join-node.sh 与 SHA256SUMS 的目录。Docker 还需同目录的 load-image.sh 和对应架构镜像。'):
          notice('核对清单摘要及 HTTPS 下载站。'+(source==='official'?'从官方发布页下载。':'仅使用指定镜像，不回退到 GitHub。'))}
        ${hosted && html`<code>${digest}</code>`}
        ${copyField('join-recipe','安装、校验并启动',command)}
        <details class="fold"><summary>已安装程序或镜像，手动启动</summary>
          <p>先在私有目录创建 0600 的 node.token。Docker 文件属主须为 65532，使用全新数据卷。以下命令只启动已核验的软件，代理另用 --proxy-file 指定私有文件。</p>
          ${copyField('join-linux','Linux 程序','hopaxis node --data /var/lib/hopaxis/node'+args+' --token-file /etc/hopaxis/node.token')}
          ${copyField('join-docker','Linux Docker','docker run --pull never -d --name hopaxis-node --restart unless-stopped --network host --cap-drop ALL --security-opt no-new-privileges --read-only --mount type=volume,dst=/data --mount type=bind,src=/etc/hopaxis/node.token,dst=/run/secrets/token,readonly '+image+' node --data /data'+args+' --token-file /run/secrets/token')}
        </details>`
    } catch (err) { target.innerHTML=notice(err.message,'warn') }
  }
  form.addEventListener('input',refresh)
  refresh()
  watch(data)
}

function review(data, revokeOnly) {
  const {id,node_key:key} = data
  const action = revokeOnly?'revoke':key?'replace':data.phase==='revoked'?'restore':'rotate'
  const reuse = action==='replace' || action==='restore'
  const apply = {revoke:'确认撤销',replace:'撤销旧身份并换机',restore:'复用配置并签发',rotate:'作废并重新签发'}[action]
  const item = find('nodes',id)
  open({title:name('nodes',id)+' · '+(revokeOnly?'撤销凭据':reuse?'换机恢复':'接入进度'),danger:true,apply,
    body:html`<div id="join-progress" aria-live="polite">${progress(data)}</div>
      ${details([['业务地址',item.address],['配置的监听',ui.state.plan.listeners.filter(l=>l.node_id===id).length],
        ...(key?[['原节点公钥指纹',html`<code>${key}</code>`]]:[])])}
      ${key && notice('撤销会立即拒绝旧证书并取消待处理的维护和插件任务。原机转发仍会继续，请先停机或隔离原机。','warn')}
      ${reuse && notice('新机将继承同一节点 ID、端口和线路配置。请核对新机业务地址、监听、NAT 和驱动。使用全新数据目录，切勿复制原机密钥。','warn')}
      ${!key && !reuse && notice('未使用的令牌只显示一次。若已在终端输入，请等待首次上报。作废后原令牌将无法登记。','warn')}
      ${input('输入节点 ID 确认 · '+id,'confirmID','',html`required autocomplete="off" spellcheck="false"`)}
      ${action!=='restore' && check(key?'我确认撤销原机身份':'我确认作废旧令牌','revoke',false)}
      ${reuse && check('我确认在新机复用此节点 ID 和现有配置','reuse',false)}`,
    secondary:!revokeOnly && data.phase!=='revoked' && button('revoke','只撤销','lock','red',id),
    confirm:async d=>{
      if (d.get('confirmID')!==id || (action!=='restore' && !d.has('revoke')) || (reuse && !d.has('reuse'))) {
        throw new Error('请逐项确认，并准确输入节点 ID。')
      }
      const result=await request(endpoint(id),{action,review:data.review,confirm_id:d.get('confirmID'),revoke:d.has('revoke'),reuse:d.has('reuse')})
      if (!revokeOnly) return install(result)
      close()
      await ui.refresh()
      notify('已撤销「'+name('nodes',id)+'」的接入凭据')
    }})
  watch(data)
}
async function inspectIdentity(id) {
  const data=await request(endpoint(id))
  if (data.catalog!==ui.state.revision) {
    await ui.refresh()
    throw new Error('目录已有更新，请重新核对节点。')
  }
  return data
}
export async function enroll(id) {
  const data=await inspectIdentity(id)
  if (data.phase!=='new') return review(data,false)
  return install(await request(endpoint(id),{action:'issue',review:data.review}))
}
export async function revoke(id) {
  const data=await inspectIdentity(id)
  if (data.phase==='new' || data.phase==='revoked') throw new Error('该节点已无可撤销的身份或令牌。')
  review(data,true)
}
