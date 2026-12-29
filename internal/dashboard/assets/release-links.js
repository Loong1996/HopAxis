import {html,select,notice,details,$} from './ui.js'
import {request} from './state.js'
import {copyField,open} from './sheet.js'

// Never execute server-provided strings. Only a version and two hex digests
// enter the recipe, and the download origin is the browser's current origin.
function snippet(v,kind){
 const script=kind==='docker'?'load-image.sh':'install.sh'
 const pin=v.files[script]
 // v2.0.0 installers predate mirror isolation. Never run a legacy
 // script that can ignore the operator's no-GitHub requirement.
 if(!v.mirror_scripts?.includes(script))return null
 if(!/^(dev|v2\.\d+\.\d+)$/.test(v.version)||![pin,v.digest].every(h=>/^[0-9a-f]{64}$/.test(h))||
   !/^https:\/\/[a-z0-9.:[\]-]+$/i.test(location.origin))return null
 const base=location.origin+'/releases'
 const docker=kind==='docker'
 const compose=v.files['compose.yaml']
 if(docker&&!/^[0-9a-f]{64}$/.test(compose||''))return null
 const lines=['set -eu','umask 077','dir=$(mktemp -d)','cd "$dir"',
   "export HOPAXIS_VERSION='"+v.version+"'","export HOPAXIS_MIRRORS='"+base+"'",
   'export HOPAXIS_MIRROR_ONLY=1',"export HOPAXIS_SUMS_SHA256='"+v.digest+"'"]
 for(const [name,hash] of docker?[[script,pin],['compose.yaml',compose]]:[[script,pin]]){
  lines.push("curl -q -fsS --retry 3 --proto '=https' '"+base+'/'+v.version+'/'+name+"' -o "+name,
    "printf '%s  %s\\n' '"+hash+"' "+name+" | sha256sum -c -")
 }
 lines.push("grep -Fq HOPAXIS_MIRROR_ONLY "+script+" || { echo 'Unsupported installer' >&2; exit 1; }")
 if(docker)lines.push('sh load-image.sh','printf "Compose folder: %s\\n" "$dir"')
 else lines.push('sh install.sh '+kind)
 return lines.join('\n')
}

export async function downloads(){
 const releases=await request('/releases')
 if(!releases.length){
  open({title:'国内下载与离线安装',wide:true,body:html`
   ${notice('当前控制器没有公开下载目录。可在一台能获取发布包的机器上生成镜像目录，再放到国内服务器。')}
   <h3>使用本机分发目录</h3>
   <p>在可信构建机上核对 SHA256SUMS 摘要。将输出的公开目录单独复制到控制器，启动时加 --release-dir /srv/hopaxis/public。只读分发不需要额外端口。</p>
   ${copyField('mirror-prepare','生成镜像目录','hopaxis mirror prepare --from ./dist --to ./public --version "$VERSION" --sha256 "$APPROVED_SHA256"')}
   <h3>完全离线</h3><p>将已验证的 Linux 离线包或 Docker 镜像送至目标机器。无需访问 GitHub 或在线安装插件。</p>`})
  return
 }
 open({title:'国内下载与离线安装',wide:true,body:html`<div class="fields">
  ${select('发布目录','release',releases.map(r=>[r.version,r.version]))}
  ${select('安装类型','role',[['node','转发节点'],['controller','管理面板'],['docker','Docker 离线镜像']])}
 </div><div id="mirror-steps"></div>`})
 const root=$('#mirror-steps'),form=root.closest('form')
 const refresh=()=>{
  const v=releases.find(v=>v.version===form.elements.release.value)
  const kind=form.elements.role.value
  const command=snippet(v,kind)
  root.innerHTML=html`${notice('仅在信任此控制器及其证书的 Linux 机器上使用。核对清单摘要，再以 root 身份执行。命令只安装文件或载入镜像，不启动服务。')}
   ${details([['SHA256SUMS',v.digest]])}
   ${command?copyField('mirror-command','安装命令',command,true):notice('请使用支持镜像隔离的新版脚本，核对安装目录和 HTTPS 地址。','warn')}
   ${v.version==='dev'&&notice('开发版请使用独立测试主机和数据目录。','warn')}
   <p>目标机若不能解析或访问当前控制器，请另用可达的国内 HTTPS 镜像地址和相同的清单。本页不会为不支持镜像隔离的旧脚本生成执行命令。</p>`
 }
 form.addEventListener('change',refresh)
 refresh()
}
