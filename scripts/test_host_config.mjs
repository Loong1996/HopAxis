// Typed deployment exports. This test parses data only and starts no services.
import {strict as assert} from 'node:assert'
import {hostConfig,groupsFor} from '../frontend/src/host-config.js'
const hash='1'.repeat(64)
const valid={
 DATA:'/var/lib/hopaxis/node',MODULE_DIR:'/opt/hopaxis/modules',NODE_ID:'edge.1',NODE_NAME:'广州 01',
 CONTROLLER:'https://[2001:db8::1]:9800',FINGERPRINT:hash,TOKEN_FILE:'/run/secrets/node',ANNOUNCE_ADDRESS:'node.example.org',
 PROXY_FILE:'/run/secrets/proxy',MANAGEMENT_MODE:'direct',MANAGEMENT_CA:'/etc/hopaxis/ca.pem',
 PACKAGE_DIR:'/opt/hopaxis/releases',CACHE_DIR:'/opt/hopaxis/cache',MIRRORS:'https://mirror.example.org/hopaxis',MIRROR_ONLY:'1',
 SUMS_FILE:'/etc/hopaxis/checksums',SUMS_SHA256:hash,SUMS_VERSION:'v2.12.0',RELEASE_KEY:Buffer.alloc(32,1).toString('base64'),
 RELEASE_DIR:'/opt/official',NODE_PACKAGE_DIR:'/var/lib/hopaxis/packages',
 PROFILE:'full',LISTEN:'127.0.0.1:9800',ADVERTISE:'https://panel.example.org',TLS_CERT:'/etc/hopaxis/chain.pem',TLS_KEY:'/etc/hopaxis/key.pem',SSH_TARGETS:'/etc/hopaxis/ssh.json',
 HA_PIN:hash,HA_ID:'panel-2',DB_DRIVER:'postgres',DB_DSN_FILE:'/run/secrets/database',
 INGRESS_DB:'/etc/hopaxis/geo',INGRESS_SHA256:hash,OBSERVE_PORT:'35001',OBSERVE_TRACE:'f1@ix@[2001:db8::1]:35002',
 MANAGED_WG_PEERS:'192.0.2.0/24,2001:db8::1',INGRESS_PORTS:'tcp/30001,udp/30001',
 MIMIC_NETWORK:'example-1',MIMIC_LOCAL:'[2001:db8::1]:32001',MIMIC_INTERFACE:'eth0',
 KERNEL_ACTIONS:'install,upgrade,remove',KERNEL_MANIFEST:hash,FXP_SHA256:hash,FORWARDXWG_SHA256:hash,
}
const total=new Set()
for(const role of ['node','controller']){
 const fields=groupsFor(role).flatMap(g=>g.items),values={}
 for(const {id,kind} of fields){
  total.add(id)
  if(['ADMIN_PASSWORD_FILE','UPDATE_BRIDGE'].includes(id))continue
  const x=valid[id]||({file:'/opt/hopaxis/etc/fixed',grant:id==='ALLOW_KERNELS'?'1':'0',fxp:'no'})[kind]
  assert(x,id);values[id]=x
 }
 const env=hostConfig(role,'systemd',values)
 assert.deepEqual(env.errors,{})
 assert.equal(env.values.size,Object.keys(values).length)
 assert.equal(env.text,hostConfig(role,'env',values).text)
 if(role==='node'){delete values.POWER_OFF_FILE;delete values.ALLOW_UPDATES}
 values.UPDATE_BRIDGE='/run/hopaxis-update'
 const compose=JSON.parse(hostConfig(role,'compose',values).text)
 assert.deepEqual(compose,{services:{[role]:{environment:Object.fromEntries(Object.entries(values).map(([k,v])=>['HOPAXIS_'+k,v]))}}})
}
assert.equal(hostConfig('controller','systemd',{ADMIN_PASSWORD_FILE:'/run/secrets/initial'}).text,'HOPAXIS_ADMIN_PASSWORD_FILE=/run/secrets/initial\n')
assert.throws(()=>hostConfig('node','env',{PATH:'/tmp'}))
assert.throws(()=>hostConfig('node','env',{HA_PIN:hash}))
assert.throws(()=>hostConfig('controller','env',{ADMIN_PASSWORD:'x'}))
assert.throws(()=>hostConfig('node','env',{NODE_ID:['x']}))
assert.throws(()=>hostConfig('node','shell',{}))
for(const x of [
 {MIMIC:'/opt/mimic'},{FXP:'/opt/fxp'},{INGRESS_DB:'/etc/hopaxis/geo'},
 {DATA:'/var/lib/../etc'},{DATA:'/proc/1/environ'},{REALM:'relative'},
 {MANAGEMENT_CA:'/etc/cert\nOTHER=x'},{NGINX:'/tmp/x\u0000'},{WG_FILE:'/tmp/$D/file'},
 {CONTROLLER:'https://secret@example.org'},{CONTROLLER:'https://example.org:9800/'},
 {MIRRORS:'https://name:password@example.org'},{MIRRORS:'https://example.org/path?a=b'},{MIRRORS:'https://github.com',MIRROR_ONLY:'1'},
 {ALLOW_UPDATES:'1'},{UPDATE_BRIDGE:'/tmp/test'},{UPDATE_BRIDGE:'/run/hopaxis-update',ALLOW_UPDATES:'0'},{RELEASE_KEY:'not-a-key'},{MANAGEMENT_MODE:'invalid'},{KERNEL_ACTIONS:'install,unknown'},{OBSERVE_PORT:'9800'},
 {MANAGED_WG_PEERS:'::/0'},{INGRESS_PORTS:'tcp/22'},{INGRESS_PORTS:'tcp/1234,tcp/1234'},
 {OBSERVE_TRACE:'a@b@host:70000'},{ALLOW_STREAM:'2'},{POWER_OFF_FILE:'/run/permit'},
])assert.equal(hostConfig('node','compose',x).text,'',Object.keys(x)[0])
assert.equal(hostConfig('controller','env',{HA_ID:'panel-b',HA_PIN:hash}).text,'')
assert.equal(hostConfig('controller','env',{RELEASE_DIR:'/opt/hopaxis',DATA:'/opt/hopaxis/data'}).text,'')
assert.equal(hostConfig('controller','env',{ADVERTISE:valid.ADVERTISE,HA_ID:'panel-b',HA_PIN:hash,ALLOW_UPDATES:'1'}).text,'')
assert.equal(hostConfig('controller','systemd',{ALLOW_UPDATES:'1'}).text,'HOPAXIS_ALLOW_UPDATES=1\n')
assert.equal(hostConfig('controller','env',{ADVERTISE:valid.ADVERTISE,HA_ID:'panel-b',HA_PIN:hash,ADMIN_PASSWORD_FILE:'/etc/hopaxis/pwd'}).text,'')
console.log('PASS',total.size,'host fields, role isolation, native and Compose export, malformed data and incomplete groups')
