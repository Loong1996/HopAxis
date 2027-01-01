// Keep HopAxis' label observer in charge of updating an open sheet when the
// language changes. Filenames, hashes, addresses and user data stay untouched.
export const packageLabels = {
  '新节点能访问 GitHub 时，直接复制接入命令即可。':
    'If your new node can reach GitHub, just copy the join command.',
  新节点安装: 'New node installation',
  跟随面板: 'Match panel',
  手动输入版本号: 'Enter a version',
  安装来源: 'Source',
  安装版本: 'Version',
  正式版本号: 'Release tag',
  自建镜像: 'Private mirror',
  保存选择: 'Save selection',
  '本机限制了官方直连。离线导入和已授权的镜像仍可使用。':
    'This host restricts GitHub access. Use offline imports or an approved mirror.',
  '安装包任务执行中，完成后可切换来源和版本。':
    'You can change the source and version when the current job finishes.',
  '节点直连 GitHub，无需配置下载地址。节点无法访问时，再由面板缓存。':
    'Nodes can download directly from GitHub without a custom URL. Cache packages on the panel if a node cannot reach GitHub.',
  '从电脑选择同版 ZIP 或发布文件。面板核验并缓存后，节点从面板下载。':
    'Select a ZIP or release files for this version. Nodes download the verified files from the panel.',
  '使用本机已授权的镜像。可在分发设置中调整来源和顺序。':
    'Use approved mirrors. Change their order in Distribution settings.',
  '请选择面板版本或填写 v2.x.y 正式版': 'Choose the panel version or enter a v2.x.y release.',
  '高级设置 · 镜像与校验': 'Advanced settings · Mirrors and verification',
  '备用下载地址（可选）': 'Alternate download URL (optional)',
  核验并导入: 'Verify and import',
  '已匹配可信版本，导入时自动核验文件。': 'A trusted record is available. Files will be verified on import.',
  '此版本没有预存摘要。请从独立可信渠道取得，或改选已有记录的正式版。':
    'No trusted digest is available for this release. Obtain one independently or choose a known release.',
  '仅当缓存不含目标机架构时，节点改从 GitHub 下载同版文件。':
    'The node uses GitHub for the matching release only if its architecture is missing from the cache.',
  '从 GitHub 准备': 'Download from GitHub',
  开始下载: 'Start download',
  可直接接入: 'Ready for direct installation',
  '节点直连 GitHub': 'Download directly from GitHub on the node',
  '自动 · 优先面板缓存，其次 GitHub': 'Auto · Controller cache first, then GitHub',
  '驱动、管理代理与下载设置': 'Drivers, management proxy and downloads',
  '节点无法访问 GitHub？准备缓存': 'Node cannot reach GitHub? Cache files',
  '在新机 root 终端粘贴。节点会下载并校验同版文件，无需预先准备安装包。':
    'Paste in the new server’s root terminal. The node downloads and verifies the matching release. No package preparation is required.',
  '运行时读取官方仓库的同版清单摘要并核验。':
    'The installer retrieves the matching manifest digest from the official repository and verifies the release.',
  '节点能访问 GitHub 时，可直接复制接入命令。只有节点下载不便时，才需要面板提前缓存。':
    'If the node can reach GitHub, copy the install command directly. Cache packages here if downloads are difficult on the node.',
  查看清单摘要: 'View manifest digest',
  '尚未缓存。节点可直接从 GitHub 下载。': 'No cache yet. Nodes can download directly from GitHub.',
  '默认使用当前面板地址下载。节点无法直连时，可在分发设置中指定下载地址。':
    'Downloads use the current panel address by default. Set a different address in Distribution settings if necessary.',
  '常规接入无需更改这里的设置。节点可直连 GitHub，面板也可按需缓存。':
    'For a standard install, leave these settings unchanged. The node can download from GitHub or use the controller cache.',
  '控制器从 GitHub 下载所选文件。核验通过后，节点可通过 HTTPS 免登录下载这些公开文件。':
    'The controller downloads the selection from GitHub. Once verified, these public files are served over HTTPS without sign-in.',
  '分发设置已更新，请重新核对': 'Distribution settings changed. Review your selection again.',
  '本机缓存已关闭或不可用。仍可使用只读分发目录和已核验的镜像。':
    'Cache is disabled or unavailable. Read-only packages and verified mirrors are still available.',
  '缓存已启用。只会保存通过清单校验的节点安装文件。':
    'Cache enabled. Only node files verified against a trusted manifest are stored.',
  '自动缓存目录不可用，请检查数据目录下的 .node-packages 或指定独立的 --node-package-dir。':
    'Check .node-packages in the data directory or specify a separate --node-package-dir.',
  '尚未选择在线源。已有同版发布文件可直接离线导入，或在分发设置中选择获准的镜像。':
    'No online source selected. Import matching release files offline or select an authorized mirror in Distribution settings.',
  节点安装包: 'Node packages',
  准备节点安装包: 'Prepare node packages',
  分发设置: 'Distribution settings',
  离线导入: 'Import offline',
  测试下载源: 'Test sources',
  重新核验: 'Verify again',
  清理缓存: 'Clear cache',
  控制器缓存: 'Controller cache',
  本机只读目录: 'Read-only directory',
  外部镜像: 'External mirror',
  已排队: 'Queued',
  正在核验: 'Verifying',
  等待上传: 'Waiting for upload',
  正在提交: 'Publishing',
  正在取消: 'Cancelling',
  已取消: 'Cancelled',
  已完成: 'Completed',
  失败: 'Failed',
  已中断: 'Interrupted',
  '为新节点核验 Linux 原生程序、Realm 和 GOST 驱动、Docker 离线镜像。':
    'Verify native Linux binaries, Realm and GOST drivers, and offline Docker images for new nodes.',
  '正在读取安装包…': 'Reading packages…',
  原生程序: 'Native',
  架构与安装内容: 'Architectures and components',
  安装内容: 'Components',
  可用: 'Available',
  未准备: 'Unavailable',
  文件详情: 'File details',
  '缺少有效安装文件，请查看文件详情后补齐。':
    'Required installation files are missing or invalid. Open file details to check them.',
  '仅可使用管理员授权的官方直连。': 'Only direct downloads from the approved official source are available.',
  '未指定节点可达的 HTTPS 下载地址，请在分发设置中填写。':
    'Set an HTTPS download address reachable by the node in Distribution settings.',
  正在上传: 'Uploading',
  继续上传: 'Resume upload',
  取消任务: 'Cancel task',
  重试任务: 'Retry task',
  任务进度: 'Task progress',
  已复用的文件数: 'Files reused',
  下载失败记录: 'Download failures',
  可用于接入: 'Ready to install',
  尚未就绪: 'Not ready',
  仅使用指定镜像: 'Use specified mirrors only',
  允许官方直连: 'Official downloads allowed',
  '请先在分发设置中填写从可信渠道独立取得的清单摘要。':
    'Enter a manifest digest from an independent trusted channel in Distribution settings first.',
  '安装文件已核验。请确认新节点能访问下载地址并信任下载站证书。':
    'Files verified. Check that the new node can reach the download address and trusts its TLS certificate.',
  接入节点: 'Enroll node',
  '选择受信镜像准备安装包，或从管理机离线导入。只读分发目录由控制器本机授权。':
    'Prepare packages from an approved mirror or import files from your computer. The controller host authorizes the read-only directory.',
  '本机未配置 --node-package-dir，不能写入缓存。已有只读目录和通过测试的镜像仍可使用。':
    'The host has no --node-package-dir configured. Read-only releases and tested mirrors are still available.',
  可用安装包: 'Available packages',
  '未找到匹配此版本和摘要的安装包。': 'No packages match this version and digest.',
  其他版本或摘要: 'Other versions or digests',
  镜像优先级: 'Mirror priority',
  '检测会从控制器逐项下载并校验所选文件，不写入缓存。新节点的网络和 CA 信任可能不同。':
    'The controller downloads and verifies the selected files without caching them. The new node may have different network access or trusted CAs.',
  检测通过: 'Test passed',
  不可用: 'Unavailable',
  未检测: 'Untested',
  '未选择外部镜像。请用 --node-package-sources 在控制器本机授权 HTTPS 根地址，再到分发设置中选择。':
    'No external mirror selected. Authorize HTTPS roots on the host with --node-package-sources and select them in Distribution settings.',
  缓存占用: 'Cache usage',
  '暂无缓存。': 'Cache is empty.',
  暂存: 'Staged',
  '暂时无法读取任务进度，正在重试。': 'Progress is temporarily unavailable. Retrying.',
  保存设置: 'Save settings',
  固定发布版本: 'Pinned release version',
  '与要安装的发布包一致。开发版只能使用严格镜像或离线导入。':
    'Match the release to install. Development builds require strict mirrors or offline import.',
  'SHA256SUMS 文件的 SHA-256': 'SHA-256 of SHA256SUMS',
  '请从独立可信渠道取得。不要把未验证镜像同时提供的文件和摘要作为信任依据。':
    'Use an independent trusted source for the digest. An unverified mirror cannot establish trust in its own files.',
  '节点可达的 HTTPS 下载基地址': 'HTTPS download base reachable by nodes',
  '仅供面板缓存和只读目录使用。留空时自动选择面板地址，直连 GitHub 无需填写。不要加版本号或文件名。':
    'Used only for the panel cache and read-only directory. Leave blank for automatic selection or GitHub downloads. Omit versions and filenames.',
  使用当前面板地址: 'Use current panel address',
  '回环地址只适用于新节点上已配置的下载隧道。远程节点请填写可访问的面板地址。':
    'Use loopback only for a download tunnel on the new node. Otherwise, use a panel URL the node can reach.',
  授权镜像与回源策略: 'Authorized mirrors and fallback',
  '用箭头调整优先级。只允许控制器本机通过 --node-package-sources 授权的根地址。':
    'Use the arrows to change priority. Only roots allowed by --node-package-sources on the controller are available.',
  上移: 'Move up',
  下移: 'Move down',
  '本机尚未授权外部镜像。': 'No external mirrors are authorized on this host.',
  优先使用通过检测的外部镜像: 'Prefer tested external mirrors',
  '关闭时优先选择控制器已核验的本地文件。': 'When off, use verified files on the controller first.',
  '禁止回退到 GitHub。关闭此项须控制器本机明确授权，仅限正式版。':
    'Prevents fallback to GitHub. Disabling requires explicit host authorization and a stable release.',
  '本机未授权官方直连。': 'The host has not authorized official downloads.',
  '我已核对发布版本、独立摘要和公开下载地址':
    'I checked the release version, independent digest and public download address',
  '请核对分发设置并确认。': 'Review and confirm the distribution settings.',
  分发设置已保存: 'Distribution settings saved',
  清单摘要: 'Manifest digest',
  下载根地址: 'Download root',
  '以下文件未准备或核验失败。仅需补齐目标架构与部署方式需要的文件。':
    'These files are missing or failed verification. Only the files for your chosen architecture and deployment are required.',
  已核验文件: 'Verified files',
  选择离线安装文件: 'Select offline installation files',
  '选择同级 SHA256SUMS 和所需文件，或选择包含这些文件的单个 ZIP。ZIP 上限 4 GiB，不能包含子目录。':
    'Select SHA256SUMS and the required files, or a single ZIP containing them at the top level. ZIP limit is 4 GiB with no subdirectories.',
  '无法读取本机文件，请重新选择。': 'Cannot read the local file. Select it again.',
  '请选择没有重名项的发布文件。': 'Select release files with unique names.',
  '请等待当前任务结束或先取消任务。': 'Wait for the current task to finish or cancel it first.',
  '控制器尚未授权写入。请在本机指定 --node-package-dir 独立空目录，或使用本机只读分发目录。':
    'The controller has no write authorization. Set --node-package-dir to an empty dedicated directory on the host, or use a read-only release directory.',
  '缓存列表已改变，请刷新后重试。': 'The cache has changed. Refresh and try again.',
  '请先选择本机已授权的 HTTPS 镜像。': 'Select an HTTPS mirror approved by the host first.',
  预览操作: 'Preview action',
  'Linux 架构': 'Linux architectures',
  选择安装内容: 'Select components',
  'Linux 原生 · systemd': 'Native Linux · systemd',
  '同时安装外置 Realm 和 GOST': 'Include external Realm and GOST',
  '优先使用对应架构的小包。旧版本会使用包含驱动和许可证的完整离线归档。':
    'Prefer the smaller architecture-specific package. Older releases use a full offline archive with drivers and licenses.',
  'Docker 离线镜像': 'Offline Docker image',
  'Compose 和独立 Docker 使用同一镜像归档。': 'Compose and standalone Docker share the same image archive.',
  '控制器将复用已核验的文件，缺失文件按镜像顺序下载。':
    'The controller reuses verified files and downloads missing files in mirror priority order.',
  '请选择不超过 1 MiB 的 SHA256SUMS 和安装文件，或选择 ZIP 包。':
    'Select SHA256SUMS (up to 1 MiB) and installation files, or a ZIP archive.',
  核对分发操作: 'Review distribution action',
  '将删除此版本和摘要的公开缓存及暂存文件。旧安装命令可能失效，已安装节点不受影响。':
    'Remove cached and staged files for this version and digest. Earlier installation commands may stop working. Installed nodes are unaffected.',
  '重新核验控制器缓存和本机只读目录中的文件，不访问网络。':
    'Verify the controller cache and local read-only directory without accessing the network.',
  '仅上传下列文件。服务端会检查独立清单和所有选定制品。':
    'Only these files will be uploaded. The controller checks the independently pinned manifest and all selected assets.',
  '镜像不可用时允许控制器访问官方发布站。':
    'The controller can reach the official release site if mirrors are unavailable.',
  '核验通过后，所选公开安装文件可直接通过 HTTPS 下载，无需登录。请确认分发许可。':
    'After verification, selected files are publicly downloadable over HTTPS without a login. Check redistribution rights.',
  已核对操作范围和影响: 'I reviewed the scope and impact',
  '请核对操作范围和影响。': 'Review the scope and impact first.',
  '请重新选择原始文件，文件名和大小须一致。':
    'Select the original files again with matching names and sizes.',
  '镜像返回重定向，请使用 HTTPS 文件直链': 'The mirror returned a redirect. Use direct HTTPS file URLs.',
  '未找到完整且通过校验的镜像，请检查各源的检测结果':
    'No mirror passed all checks. Review the result for each source.',
  '控制器已重启，未自动继续。请核对源配置后重试，已核验文件可以复用。':
    'The controller restarted. Check source settings and retry. Verified files can be reused.',
  '未发现完整的本地安装包，请查看缺失文件并重新准备':
    'No complete local packages found. Check missing files and prepare again.',
}
