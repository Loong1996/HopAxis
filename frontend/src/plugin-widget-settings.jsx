import {notice, select, input, check, details} from './ui.js'
import {request} from './state.js'
import {openLiveSettings} from './live-settings.js'
import {open, close, notify, guarded} from './sheet.js'
import {english} from './i18n-en.js'
import {t} from './console-preferences.js'

Object.assign(english, {
  'Crisp 在线客服': 'Crisp live support',
  'Live2D 看板组件': 'Live2D companion',
  '用户同意后才在独立窗口加载 Crisp。仅允许配置工作区 Website ID、位置、主题与展示页面。':
    'Load Crisp in an isolated frame after user consent. Only the Website ID, placement, color and pages are configurable.',
  '使用管理员独立授权并核对摘要的本地运行时和模型。用户点击同意后在隔离窗口显示，默认在手机上隐藏。':
    'A locally licensed, digest-pinned runtime and model run in an isolated frame after consent. Hidden on mobile by default.',
  配置组件: 'Configure widget',
  显示入口: 'Show launcher',
  展示页面: 'Pages',
  公开首页: 'Public homepage',
  桌面和手机: 'Desktop and mobile',
  仅桌面: 'Desktop only',
  手机显示: 'Mobile visibility',
  在用户中心展示: 'Show in the customer portal',
  在公开首页展示: 'Show on the public homepage',
  '工作区 Website ID': 'Workspace Website ID',
  左下: 'Bottom left',
  右下: 'Bottom right',
  按钮颜色: 'Button color',
  蓝: 'Blue',
  青: 'Teal',
  紫: 'Purple',
  灰: 'Gray',
  已获授权的本地素材: 'Licensed local assets',
  '组件将使用第三方 Crisp 服务。用户点击同意后，Crisp 才能收到其 IP 和浏览器信息。请在隐私政策中说明。':
    'Crisp is an external service. It receives the visitor’s IP and browser information after consent. Disclose this in your privacy policy.',
  '只使用在控制器本地授权并固定摘要的运行时与素材。省流量或减少动画模式下隐藏。':
    'Only locally licensed, digest-pinned assets are supported. Hidden when data saving or reduced motion is requested.',
  '我已确认素材及运行时许可，并披露资源加载方式。':
    'I have verified the runtime and asset licenses and disclosed how they load.',
  '我已获准使用此工作区，并已披露第三方隐私条款。':
    'I am authorized to use this workspace and have disclosed third-party privacy terms.',
  '请先确认授权声明。': 'Confirm the authorization statement before proceeding.',
  '组件设置已更新。': 'Widget settings updated.',
  '仅此页面入口受影响。撤权、停用或卸载时将清空本组件设置。':
    'This controls the launcher. Revocation, disabling or uninstalling clears the widget configuration.',
  '本机未授权该业务协议与端口，或与管理通道冲突':
    'Port not locally authorized or conflicts with management traffic.',
  '入站租约已释放，请重新预览': 'The ingress lease expired. Review the policy again.',
  '仅填写公开的 Website ID，不要粘贴密钥或脚本。':
    'Enter the public Website ID only. Do not paste keys or scripts.',
  '请输入有效的工作区 Website ID。': 'Enter a valid workspace Website ID.',
  清除工作区并隐藏入口: 'Clear workspace and hide launcher',
  '本地预览，不会联系第三方。': 'Local preview. No third-party connection.',
  在线客服: 'Live support',
  看板组件: 'Live2D companion',
  入口已隐藏: 'Launcher hidden',
  '至少选择一个展示页面。': 'Choose at least one page.',
  模型来源: 'Model source',
  授权素材库: 'Licensed local library',
  '原创灯笼示例（无商业引擎）': 'Original lantern demo (no commercial engine)',
  默认角色与服装: 'Default model and outfit',
  图像立绘: 'PNG portrait',
  '素材包或运行时已变化，旧入口已停用。请重新核对授权。':
    'The library or runtime changed. The old launcher is disabled. Review the license again.',
  '本地素材不可用。请用 package_live2d.py 制作 v2 素材库并复核文件、权限和摘要。仍可独立选择原创示例。':
    'Local assets unavailable. Use package_live2d.py to build a v2 library and check files, permissions and digests. The original demo is still available.',
  '全部角色与服装都会发送至用户浏览器。请确认有分发和保存照片的授权。':
    'All models and outfits are delivered to the browser. Verify distribution and photo permissions.',
  运行时摘要: 'Runtime digest',
  素材摘要: 'Asset digest',
  '我已确认加载方式、展示及保存照片的授权。':
    'I have verified the loading policy and permission to display and save photos.',
  请重新核对本地素材与运行时摘要: 'Review the local assets and runtime digests again.',
  组件来源与摘要不一致: 'The source and digest do not match.',
  '组件设置已变化，请重新打开': 'Settings changed. Reopen this panel.',
  '请核对展示位置、工作区和授权声明': 'Check placement, workspace and disclosure.',
})

export async function configureWidget(binding, replace = false) {
  const crisp = binding.action === 'widget.crisp'
  const data = await request('/plugins/widgets/status', binding)
  const current = data.settings
  const sources = [['demo', t('原创灯笼示例（无商业引擎）')]]
  if (!data.unavailable) sources.unshift(['local', t('授权素材库')])
  const looks = (data.looks || []).map((v, i) => [
    String(i),
    v.character + ' · ' + v.costume + ' · ' + (v.cubism ? 'Cubism 4' : t('图像立绘')),
  ])
  const showTitle = t(crisp ? '在线客服' : '看板组件')
  const validWebsite = value =>
    /^[a-f0-9]{8}-(?:[a-f0-9]{4}-){3}[a-f0-9]{12}$/.test(value) && /[1-9a-f]/.test(value)
  open({
    title: t(crisp ? 'Crisp 在线客服' : 'Live2D 看板组件'),
    push: !replace,
    replace,
    apply: t('保存设置'),
    body: (
      <>
        {' '}
        {notice(
          t(
            crisp
              ? '组件将使用第三方 Crisp 服务。用户点击同意后，Crisp 才能收到其 IP 和浏览器信息。请在隐私政策中说明。'
              : '只使用在控制器本地授权并固定摘要的运行时与素材。省流量或减少动画模式下隐藏。',
          ),
          'warn',
        )}
        {crisp ? (
          <>
            {' '}
            {input(
              t('工作区 Website ID'),
              'widgetWebsite',
              current.website || '',
              {maxLength: '64', autoComplete: 'off', spellCheck: 'false'},
              t('仅填写公开的 Website ID，不要粘贴密钥或脚本。'),
            )}
            <button className="btn small" type="button" data-clear-widget="">
              {t('清除工作区并隐藏入口')}
            </button>
          </>
        ) : (
          <>
            {' '}
            <button
              className="btn small"
              type="button"
              data-live-settings=""
              onClick={() => guarded(() => openLiveSettings(() => configureWidget(binding, true)))}
            >
              {t('管理看板素材')}
            </button>
            {data.changed && notice(t('素材包或运行时已变化，旧入口已停用。请重新核对授权。'), 'bad')}
            {data.unavailable &&
              notice(
                t(
                  '本地素材不可用。请用 package_live2d.py 制作 v2 素材库并复核文件、权限和摘要。仍可独立选择原创示例。',
                ),
              )}
            {select(t('模型来源'), 'widgetSource', sources, current.source || sources[0][0])}
            {!data.unavailable && (
              <section data-local-art="" className="block">
                {select(t('默认角色与服装'), 'widgetLook', looks, String(current.look || 0))}
                {details([[t('已获授权的本地素材'), data.license]])}
                <p>
                  {t('素材摘要')}
                  {' · SHA-256'}
                </p>
                <code className="plugin-digest">{data.bundle_sha256}</code>
                {data.runtime_sha256 && (
                  <>
                    {' '}
                    <p>
                      {t('运行时摘要')}
                      {' · SHA-256'}
                    </p>
                    <code className="plugin-digest">{data.runtime_sha256}</code>
                  </>
                )}
                {notice(t('全部角色与服装都会发送至用户浏览器。请确认有分发和保存照片的授权。'), 'warn')}
              </section>
            )}
          </>
        )}
        {check(t('显示入口'), 'widgetEnabled', current.enabled)}
        {check(t('在用户中心展示'), 'widgetPortal', current.portal)}
        {check(t('在公开首页展示'), 'widgetPublic', current.public)}
        {select(
          t('位置'),
          'widgetPosition',
          [
            ['left', t('左下')],
            ['right', t('右下')],
          ],
          current.position,
        )}
        {select(
          t('按钮颜色'),
          'widgetTheme',
          [
            ['blue', t('蓝')],
            ['teal', t('青')],
            ['purple', t('紫')],
            ['grey', t('灰')],
          ],
          current.theme,
        )}
        {select(
          t('手机显示'),
          'widgetMobile',
          [
            ['hide', t('仅桌面')],
            ['manual', t('桌面和手机')],
          ],
          current.mobile,
        )}
        <section className="block">
          <strong>{t('本地预览，不会联系第三方。')}</strong>
          <canvas width="224" height="64" data-widget-preview="" role="img"></canvas>
          <div role="status" data-widget-summary=""></div>
        </section>
        {notice(t('仅此页面入口受影响。撤权、停用或卸载时将清空本组件设置。'))}
        {check(
          t(
            crisp
              ? '我已获准使用此工作区，并已披露第三方隐私条款。'
              : '我已确认加载方式、展示及保存照片的授权。',
          ),
          'widgetConsent',
          false,
        )}
      </>
    ),
    confirm: async form => {
      const settings = {
        enabled: form.has('widgetEnabled'),
        portal: form.has('widgetPortal'),
        public: form.has('widgetPublic'),
        position: form.get('widgetPosition'),
        theme: form.get('widgetTheme'),
        mobile: form.get('widgetMobile'),
        website: String(form.get('widgetWebsite') || '')
          .trim()
          .toLowerCase(),
      }
      const disclosed = form.has('widgetConsent')
      if (settings.enabled && !disclosed) throw new Error(t('请先确认授权声明。'))
      if (settings.enabled && !settings.portal && !settings.public)
        throw new Error(t('至少选择一个展示页面。'))
      if (crisp && (settings.enabled || settings.website) && !validWebsite(settings.website))
        throw new Error(t('请输入有效的工作区 Website ID。'))
      const command = {...binding, settings, expected: data.revision, confirm: true, disclosed}
      if (!crisp) {
        settings.source = form.get('widgetSource')
        if (settings.source === 'local') {
          settings.look = Number(form.get('widgetLook'))
          command.bundle_sha256 = data.bundle_sha256
          command.runtime_sha256 = data.runtime_sha256
        }
      }
      try {
        await request('/plugins/widgets/save', command)
      } catch (error) {
        error.message = t(error.message)
        throw error
      }
      close()
      notify(t('组件设置已更新。'))
    },
  })
  const form = document.querySelector('#sheet .sheet-form')
  const f = form.elements
  const canvas = form.querySelector('[data-widget-preview]')
  const preview = () => {
    const local = form.querySelector('[data-local-art]')
    if (local) local.hidden = f.widgetSource.value !== 'local'
    const ctx = canvas.getContext('2d')
    const side = f.widgetPosition.value === 'left' ? 6 : 56
    ctx.clearRect(0, 0, 224, 64)
    ctx.fillStyle = '#8294a61a'
    ctx.fillRect(0, 0, 224, 64)
    ctx.fillStyle = {blue: '#2859bf', purple: '#6633b4', teal: '#00756d', grey: '#415362'}[
      f.widgetTheme.value
    ]
    ctx.beginPath()
    ctx.roundRect(side, 12, 162, 40, 20)
    ctx.fill()
    ctx.fillStyle = 'white'
    ctx.font = 'bold 14px system-ui'
    ctx.textAlign = 'center'
    ctx.fillText(showTitle, side + 81, 37, 148)
    canvas.setAttribute(
      'aria-label',
      showTitle +
        ' · ' +
        f.widgetPosition.selectedOptions[0].textContent +
        ' · ' +
        f.widgetTheme.selectedOptions[0].textContent,
    )
    const pages = [f.widgetPortal.checked && t('用户中心'), f.widgetPublic.checked && t('公开首页')].filter(
      Boolean,
    )
    const summary = !f.widgetEnabled.checked
      ? t('入口已隐藏')
      : !pages.length
        ? t('至少选择一个展示页面。')
        : crisp && !validWebsite(f.widgetWebsite.value.trim().toLowerCase())
          ? t('请输入有效的工作区 Website ID。')
          : pages.join(' / ') + ' · ' + f.widgetMobile.selectedOptions[0].textContent
    form.querySelector('[data-widget-summary]').textContent = summary
  }
  form.addEventListener('input', e => {
    if (e.target !== f.widgetConsent) f.widgetConsent.checked = false
    preview()
  })
  if (crisp)
    form.querySelector('[data-clear-widget]').onclick = () => {
      f.widgetWebsite.value = ''
      f.widgetEnabled.checked = f.widgetConsent.checked = false
      preview()
    }
  preview()
}
