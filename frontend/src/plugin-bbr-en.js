import {english} from './i18n-en.js'

const messages = {
  未就绪: 'Not ready',
  '本机已关闭开机持久化，本次只修改运行参数。':
    'Startup changes are disabled on the host. This change only affects the running system.',
  '该节点当前不可写。请核对本机授权和辅助服务，再刷新节点状态。':
    'This node is read-only. Check host permissions and the BBR service, then refresh the node status.',
  '原生节点请升级节点程序和服务文件。Docker 节点请在宿主机安装同版辅助服务。安装本身不会修改网络参数。':
    'Upgrade the binary and service files for native nodes. For Docker, install the matching helper on the host. Installation leaves network settings unchanged.',
  '已升级的 Docker 节点使用 host 网络时，在已核验的同版 Linux 离线包目录执行一次。':
    'For an upgraded Docker node using host networking, run this once in the verified Linux bundle directory for the same version.',
  'Docker 宿主机安装命令': 'Docker host installation command',
  '一键开启 BBR': 'Enable BBR',
  '确认开启 BBR': 'Confirm enabling BBR',
  开机持久化: 'Persist at startup',
  重新检查: 'Check again',
  选择节点后自动检查: 'Choose a node to check it',
  'Docker 宿主机': 'Docker host',
  原生宿主机: 'Linux host',
  节点本机: 'Local node',
  执行位置: 'Applies to',
  '仅接受声明式清单。启用插件不会自动修改节点或宿主机。':
    'Enabling a declarative plugin makes no automatic changes to a node or its host.',
  '支持原生和 Docker 宿主机一键开启 BBR，也可手动配置 TCP 参数或恢复原值。':
    'Enable BBR on native Linux or Docker hosts, customize TCP settings or restore original values.',
  '将使用 BBR + fq，不覆盖手动保存的参数方案。': 'Apply BBR + fq without overwriting your saved plan.',
  '正在检查节点，尚未修改参数…': 'Checking the node. No changes made yet…',
  '预览已失效，请重新检查。': 'Preview expired. Check again.',
  '检查未完成，请查看任务回执。': 'Check incomplete. Review the task receipt.',
  '取消后只修改当前运行值，保留已有启动文件。':
    'Uncheck for a runtime-only change. Existing startup files stay unchanged.',
  '如启动配置冲突，可取消开机持久化后重新预览。':
    'If startup settings conflict, turn off persistence and review again.',
  '需要在线且可写的 Linux 节点。Docker 节点请先核对宿主机 BBR 服务，原生节点请检查服务或系统写权限。':
    'Select a writable Linux node. Check the BBR host service for Docker or the service and system permissions for native nodes.',
  '请确认节点在线、宿主机服务正常、参数可写。手动应用前还需先保存方案。':
    'Check connectivity, host service and write permissions. Manual changes require a saved plan.',
  '应用时同步写入专用文件。节点可通过 HOPAXIS_ALLOW_BBR_PERSIST=0 关闭。':
    'Write a dedicated file. Set HOPAXIS_ALLOW_BBR_PERSIST=0 on the node to disable.',
  '将修改宿主机的 TCP 拥塞控制与默认队列，可能影响其他服务。':
    'This changes the host’s TCP congestion control and default queue. Other services can be affected.',
  '内核尚未列出 BBR，将尝试按需启用。若内核不支持，会核对并回退参数。':
    'BBR is not listed. The kernel will try to enable it on demand. If unsupported, settings will be checked and rolled back.',
  '没有符合条件的节点。请升级 Linux 节点，确认已在线、本机已设置 HOPAXIS_ALLOW_BBR=1 且参数可写。应用前还需保存该节点的方案。':
    'No eligible node. Upgrade the Linux node, verify it is online with HOPAXIS_ALLOW_BBR=1 and writable settings, then save a plan.',
  拥塞控制: 'Congestion control',
  默认队列: 'Default queue',
  实测参数: 'Observed values',
  变更前: 'Before the change',
  可用算法: 'Available algorithms',
  目标方案: 'Target plan',
  还原目标: 'Restore target',
  当前启动配置: 'Current startup settings',
  查看方案和恢复信息: 'View plan and recovery details',
  'TCP 接收缓冲': 'TCP receive buffer',
  'TCP 发送缓冲': 'TCP send buffer',
  'MTU 探测': 'MTU probing',
  保持原值: 'Keep current value',
  检测到黑洞时启用: 'On black hole detection',
  始终启用: 'Always',
  客户端: 'Client',
  服务端: 'Server',
  客户端和服务端: 'Client and server',
  将方案写入启动配置: 'Persist the plan at startup',
  '应用时同步写入专用文件。节点还需授权 HOPAXIS_ALLOW_BBR_PERSIST=1。':
    'Writing a dedicated file also requires HOPAXIS_ALLOW_BBR_PERSIST=1 on the node.',
  '缓冲区留空则保持原值。按最小值、默认值和最大值填写字节数，用空格分隔。':
    'Leave buffers blank to keep current values. Enter the minimum, default and maximum in bytes, separated by spaces.',
  '该节点只能核对算法和队列。请先升级节点再使用扩展参数和启动配置。':
    'This node can only check the algorithm and queue. Upgrade it for TCP options and startup configuration.',
  '请填写 3 个从小到大排列的字节数，每项 4096 至 134217728，可相等。':
    'Enter three nondecreasing values, each between 4096 and 134217728 bytes.',
  移除专用启动文件: 'Remove startup file',
  写入启动配置: 'Save at startup',
  启动配置: 'Startup configuration',
  启动配置未授权: 'Startup configuration is locked',
  无法核验启动配置: 'Unable to verify startup configuration',
  专用启动文件尚未创建: 'No dedicated startup file',
  已核验专用启动文件: 'Verified dedicated startup file',
  '专用文件已被占用、修改或移除，请在节点核查。':
    'The dedicated file is occupied, modified or missing. Check the node.',
  其他启动配置已设置: 'Also defined by other startup files',
  不可读取或超出恢复范围: 'Unreadable or out of the restorable range',
  启动文件: 'Startup file',
  文件操作: 'File action',
  现有启动配置: 'Existing startup settings',
  还原至无专用文件: 'Restore the absence of the dedicated file',
  替换为本次方案中列出的参数: 'Replace with the listed settings only',
  创建专用文件: 'Create the dedicated file',
  确认移除本机管理的启动配置: 'Confirm removal of the managed startup file',
  确认写入本机专用启动配置: 'Confirm writing the dedicated startup file',
  '系统启动时是否加载此文件取决于节点的 sysctl 服务。':
    'Loading at boot depends on the node’s sysctl service.',
  '将修改节点可见的内核运行参数，可能影响同一网络命名空间内的其他服务。':
    'Changing live kernel settings may affect other services in the same network namespace.',
  '本次只修改运行参数，已有启动配置保持不变。':
    'Only runtime values will change. Existing startup files stay untouched.',
  '只核对并保存方案。节点网络和启动配置都不会改变。':
    'Only verify and save this plan. The network and startup files stay untouched.',
  '升级后可选 TCP 参数和启动配置。请先升级节点，原方案需重新核对并保存。':
    'The upgrade adds optional TCP settings and startup configuration. Upgrade nodes first, then verify and save a new plan.',
}
for (const [key, value] of Object.entries(messages)) if (!Object.hasOwn(english, key)) english[key] = value
