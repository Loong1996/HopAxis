import {request as send} from './state.js'

// Match complete, fixed validation messages only. Publisher names, account
// data, URLs and dynamic errors are not candidates for translation.
const validation = {
  '主题设置已更新，请刷新后重试': 'Theme settings changed. Refresh and try again.',
  仅发布时可覆盖站点外观: 'Override site appearance only when publishing.',
  此操作不接受主题包: 'This action does not accept a theme package.',
  自定义主题标识无效: 'Invalid custom theme ID.',
  主题包不存在: 'Theme package not found.',
  主题包字段无效或颜色对比度不足: 'Invalid theme fields or insufficient color contrast.',
  '已安装或已达到 32 套上限': 'Already installed or the 32-theme limit has been reached.',
  '请先安装，升级版本必须高于当前版本': 'Install first. Upgrades require a newer version.',
  主题尚未安装: 'Theme is not installed.',
  请先切换主题或恢复默认外观: 'Switch themes or restore defaults first.',
  请选择有效的已安装主题: 'Choose a valid installed theme.',
  品牌名称或导航布局无效: 'Invalid brand or navigation layout.',
  未知主题操作: 'Unknown theme action.',
  主题图片已达到容量上限: 'The theme image store is full.',
  主题请求超过大小限制: 'The theme request is too large.',
  无效的主题请求或字段: 'Invalid request or theme field.',
  '主题文件需使用标准 Base64 并符合大小限制': 'Use standard Base64 and check file size.',
  '图像无效。标志须为 512 像素内的 PNG，登录背景须为 2048 像素内的 PNG 或 JPEG':
    'Use a PNG logo up to 512 px and a PNG or JPEG background up to 2048 px.',
  '图像重新编码后过大，请缩小尺寸再试': 'Image too large after conversion. Try a smaller image.',
  '预览截图需为 160 KiB 内的 PNG': 'Use a PNG preview up to 160 KiB.',
  'ZIP 仅接受 theme.json、theme.css、preview.png、logo.png 及一张 login.png 或 login.jpg，不允许目录、链接、加密、重复或超限文件':
    'ZIP accepts theme.json, theme.css, preview.png, logo.png and either login.png or login.jpg. No folders, links, encryption, duplicates or oversized files.',
  '主题清单、版本、配色或布局绑定无效': 'Invalid manifest, version, palette or layout binding.',
  '不能同时指定 theme.css 与 styles': 'Use either theme.css or styles.',
  全站背景需要上传图片: 'Upload a background to use it site-wide.',
  主题包字段无效: 'Invalid theme package fields.',
  '签名主题与清单名称、版本、标识或配色不符': 'The signed theme does not match its manifest.',
  签名安装只接受主题标识和清单摘要: 'Signed installation accepts only a theme ID and manifest digest.',
  请刷新扩展目录并核对主题摘要: 'Refresh the catalog and verify the theme digest.',
  '拒绝更换主题来源、版本回退或同版本替换': 'Cannot change sources, downgrade or replace the same version.',
  '同名本地主题已安装，请先卸载': 'Uninstall the conflicting local theme first.',
  签名主题历史已满: 'Signed theme history is full.',
  '已绑定签名来源，请从扩展目录安装或升级': 'Install or upgrade this signed theme in the catalog.',
  '主题标识已由签名目录使用，请更换本地标识或从扩展目录安装':
    'A signed catalog uses this theme ID. Choose another ID or install from the catalog.',
  请刷新后重新导出: 'Refresh and export again.',
  导出只接受已安装主题标识和修订号: 'Export requires an installed ID and revision only.',
  未知主题包操作: 'Unknown package action.',
  不能同时提交主题清单和压缩包: 'Choose either a manifest or a ZIP archive.',
  '主题名称、标识、配色或布局无效': 'Invalid theme name, ID, palette or layout.',
  压缩包外不可附加图片: 'Include images inside the ZIP.',
  '主题内容与预览不一致，请重新核对': 'Theme content changed. Preview it again.',
  '控制器的 HOPAXIS_THEME_LINKS 配置无效': 'Invalid HOPAXIS_THEME_LINKS on the controller.',
  主题来源地址不可用: 'Theme source unavailable.',
  仅可导入控制器登记的主题直链: 'Choose a link registered on the controller.',
  '主题直链读取失败，请检查 HTTPS、文件大小及来源': 'Download failed. Check HTTPS, file size and source.',
  '主题文件与登记的 SHA-256 不一致': 'File does not match the pinned SHA-256.',
  'theme.css 仅支持受限的像素变量，不能重复声明':
    'Only approved pixel variables are allowed once in theme.css.',
}
export async function request(path, ...args) {
  try {
    return await send(path, ...args)
  } catch (error) {
    if (
      path.startsWith('/themes') &&
      document.documentElement.lang === 'en' &&
      Object.hasOwn(validation, error.message)
    ) {
      error.message = validation[error.message]
    }
    throw error
  }
}
