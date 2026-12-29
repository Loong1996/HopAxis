import {english} from './i18n-en.js'

const messages={
 '应用市场':'App marketplace','独立模块':'Independent modules',
 '签名目录中的独立模块和主题。安装后需单独启用或发布。':'Install signed modules and themes, then enable or publish them separately.',
 '返回市场':'Marketplace','导入签名包':'Import signed index','导出签名包':'Export signed index',
 '签名来源与离线导出':'Signed sources and offline export','未同步':'Not synced','公钥指纹':'Key fingerprint',
 '同步镜像':'Sync mirrors','从控制器本机的 HOPAXIS_MARKET_SOURCES 添加可信公钥与 HTTPS 镜像。':'Set HOPAXIS_MARKET_SOURCES on the controller to add trusted keys and HTTPS mirrors.',
 '包标识':'Package ID','控制器版本':'Controller version','模块与主题':'Modules and themes','主题包':'Theme',
 '已保留数据':'Data retained','此包已从当前目录移除。':'This package is no longer listed.',
 '安装到主题市场':'Install in theme market','应用市场已更新':'Marketplace updated','包详情':'Package details',
 '安装后保持停用。重新安装会检查保留记录是否兼容。':'Installed modules start disabled. Reinstalling checks retained records for compatibility.',
 '升级后保留启停状态和数据。已有字段或状态不兼容时将拒绝升级。':'Upgrading preserves data and activation. Incompatible fields or states block the upgrade.',
 '启用后可在此管理业务记录。':'Enable to manage records here.','停用后不能读取或修改模块记录。':'Disabling blocks access to these records.',
 '卸载后保留记录，重新安装后可恢复。':'Reinstall to recover retained records.',
 '将移除模块及全部业务记录。此操作无法撤销。':'This permanently deletes the module and all its records.',
 '卸载保留数据':'Uninstall and keep data','卸载并清理':'Uninstall and erase data',
 '仅授权此模块自己的记录':'Grant access only to this module’s records',
 '输入包标识确认清理':'Enter the package ID to erase all records',
 '签名来源':'Signed source','离线目录文件':'Offline index file','校验并预览':'Verify and preview',
 '导入只更新目录，不会安装或启用模块。':'Import updates the index only. Modules require separate installation and activation.',
 '校验通过':'Signature verified','导入目录':'Import index','已安装相同或更高版本。':'This version or a newer version is already installed.',
 '请到主题市场预览并发布。':'Preview and publish in the theme market.',
 '查看记录':'Read records','新增记录':'Add record','编辑记录':'Edit record','变更状态':'Change status',
 '删除记录':'Delete record','暂无记录':'No records','新增记录后可在这里查看状态与汇总。':'Add a record to track its status and view totals here.',
 '转到':'Move to','记录已更新':'Record updated','请先启用主题市场':'Enable the theme market first',
 '切换时会停用独立模块并保留记录。':'Switching disables independent modules and retains their records.',
}
for(const [key,value] of Object.entries(messages))if(!Object.hasOwn(english,key))english[key]=value
