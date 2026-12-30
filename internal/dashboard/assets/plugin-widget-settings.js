import {html,notice,select,input,check,details} from './ui.js'
import {request} from './state.js'
import {open,close,notify} from './sheet.js'
import {english} from './i18n-en.js'
import {t} from './console-preferences.js'

Object.assign(english,{
 'Crisp 在线客服':'Crisp live support','Live2D 看板组件':'Live2D companion',
 '用户同意后才在独立窗口加载 Crisp。仅允许配置工作区 Website ID、位置、主题与展示页面。':'Load Crisp in an isolated frame after user consent. Only the Website ID, placement, color and pages are configurable.',
 '使用管理员独立授权并核对摘要的本地运行时和模型。用户点击同意后在隔离窗口显示，默认在手机上隐藏。':'A locally licensed, digest-pinned runtime and model run in an isolated frame after consent. Hidden on mobile by default.',
 '配置组件':'Configure widget','显示入口':'Show launcher','展示页面':'Pages','公开首页':'Public homepage',
 '桌面和手机':'Desktop and mobile','仅桌面':'Desktop only','手机显示':'Mobile visibility',
 '在用户中心展示':'Show in the customer portal','在公开首页展示':'Show on the public homepage',
 '工作区 Website ID':'Workspace Website ID','左下':'Bottom left','右下':'Bottom right',
 '按钮颜色':'Button color','蓝':'Blue','青':'Teal','紫':'Purple','灰':'Gray',
 '已获授权的本地素材':'Licensed local assets','组件将使用第三方 Crisp 服务。用户点击同意后，Crisp 才能收到其 IP 和浏览器信息。请在隐私政策中说明。':'Crisp is an external service. It receives the visitor’s IP and browser information after consent. Disclose this in your privacy policy.',
 '只使用在控制器本地授权并固定摘要的运行时与素材。省流量或减少动画模式下隐藏。':'Only locally licensed, digest-pinned assets are supported. Hidden when data saving or reduced motion is requested.',
 '缺少可信的本地运行时与模型。请核对 HOPAXIS_LIVE2D_BUNDLE 和 HOPAXIS_LIVE2D_SHA256 并重启。':'Missing trusted runtime and model. Verify HOPAXIS_LIVE2D_BUNDLE and HOPAXIS_LIVE2D_SHA256 and restart.',
 '我已确认素材及运行时许可，并披露资源加载方式。':'I have verified the runtime and asset licenses and disclosed how they load.',
 '我已获准使用此工作区，并已披露第三方隐私条款。':'I am authorized to use this workspace and have disclosed third-party privacy terms.',
 '请先确认授权声明。':'Confirm the authorization statement before proceeding.',
 '组件设置已更新。':'Widget settings updated.','仅此页面入口受影响。撤权、停用或卸载时将清空本组件设置。':'This controls the launcher. Revocation, disabling or uninstalling clears the widget configuration.',
 '本机未授权该业务协议与端口，或与管理通道冲突':'Port not locally authorized or conflicts with management traffic.',
 '入站租约已释放，请重新预览':'The ingress lease expired. Review the policy again.',
})

export async function configureWidget(binding){
 const crisp=binding.action==='widget.crisp'
 const data=await request('/plugins/widgets/status',binding)
 const current=data.settings
 const unavailable=!crisp&&data.unavailable
 open({title:t(crisp?'Crisp 在线客服':'Live2D 看板组件'),push:true,apply:t('保存设置'),body:html`
   ${notice(t(crisp?'组件将使用第三方 Crisp 服务。用户点击同意后，Crisp 才能收到其 IP 和浏览器信息。请在隐私政策中说明。':'只使用在控制器本地授权并固定摘要的运行时与素材。省流量或减少动画模式下隐藏。'),'warn')}
   ${crisp?input(t('工作区 Website ID'),'widgetWebsite',current.website||'',html`maxlength="36" autocomplete="off" spellcheck="false"`)
   :unavailable?notice(t('缺少可信的本地运行时与模型。请核对 HOPAXIS_LIVE2D_BUNDLE 和 HOPAXIS_LIVE2D_SHA256 并重启。'),'bad'):
   html`${details([[t('已获授权的本地素材'),data.license]])}<code class="plugin-digest">SHA-256 · ${data.bundle_sha256}</code>`}
   ${!unavailable&&check(t('显示入口'),'widgetEnabled',current.enabled)}
   ${check(t('在用户中心展示'),'widgetPortal',current.portal)}
   ${check(t('在公开首页展示'),'widgetPublic',current.public)}
   ${select(t('位置'),'widgetPosition',[['left',t('左下')],['right',t('右下')]],current.position)}
   ${select(t('按钮颜色'),'widgetTheme',[['blue',t('蓝')],['teal',t('青')],['purple',t('紫')],['grey',t('灰')]],current.theme)}
   ${!crisp&&select(t('手机显示'),'widgetMobile',[['hide',t('仅桌面')],['manual',t('桌面和手机')]],current.mobile)}
   ${notice(t('仅此页面入口受影响。撤权、停用或卸载时将清空本组件设置。'))}
   ${!unavailable&&check(t(crisp?'我已获准使用此工作区，并已披露第三方隐私条款。':'我已确认素材及运行时许可，并披露资源加载方式。'),'widgetConsent',false)}`,
   confirm:async form=>{
    const settings={enabled:form.has('widgetEnabled'),portal:form.has('widgetPortal'),public:form.has('widgetPublic'),
      position:form.get('widgetPosition'),theme:form.get('widgetTheme'),mobile:form.get('widgetMobile')||'manual',
      website:String(form.get('widgetWebsite')||'').trim().toLowerCase()}
    const disclosed=form.has('widgetConsent')
    if(settings.enabled&&!disclosed)throw new Error(t('请先确认授权声明。'))
    await request('/plugins/widgets/save',{...binding,settings,expected:data.revision,confirm:true,disclosed})
    close()
    notify(t('组件设置已更新。'))
   }})
}
