import {mountRegion} from './react-root.js'
import {$, input, select, check, button, notice} from './ui.js'
import {open, close, ask, notify} from './sheet.js'
import {request} from './commerce-request.js'
import {channels, titleFor} from './pay-common.js'

const kinds = [
  ...Object.keys(channels),
  ...'tron ethereum binance polygon plasma aptos solana'.split(' ').map(n => 'usdt_' + n),
]
const label = kind => titleFor({kind, live: true, network: kind.startsWith('usdt_') ? kind.slice(5) : ''})
export function merchantCard(c) {
  return (
    <>
      {' '}
      <small>
        {c.local ? '本机加密' : '主机文件'}
        {' · 商户 '}
        {c.merchant} {c.bridge ? '· 受信桥接' : ''} {c.cid ? '· CID ' + c.cid : ''}
      </small>
      <div className="actions">
        {button('payment-test', '只读自检', 'refresh', 'small', c.kind)}
        {button('payment-merchant', '替换凭据', 'key', 'small plain', c.kind)}
        {c.local && button('payment-forget', '移除面板凭据', 'close', 'small plain', c.kind)}
      </div>
    </>
  )
}
function fields(kind) {
  const gm = kind.startsWith('usdt_')
  const rsa = ['alipay', 'wechat', 'epay'].includes(kind)
  const liveOnly = gm || kind === 'epay' || kind === 'wechat'
  const secret = {required: true, type: 'password', autoComplete: 'new-password', maxLength: '512'}
  return (
    <>
      {' '}
      <div className="fields">
        {input(
          '面板公开 HTTPS 源站',
          'origin',
          '',
          {required: true, type: 'url', placeholder: 'https://panel.example.org'},
          '不带路径、查询参数和末尾斜杠',
        )}
        {input('商户编号', 'merchant', '', {required: true, maxLength: '128', spellCheck: 'false'})}
        {(gm || kind === 'epay') &&
          input(
            '网关 HTTPS 源站',
            'endpoint',
            '',
            {type: 'url', required: true},
            '仅公网域名 443 端口。只使用已核对的商户网关。',
          )}
        {['alipay', 'wechat', 'paypal'].includes(kind) &&
          input(kind === 'paypal' ? 'Client ID' : 'App ID', 'app', '', {required: true, maxLength: '128'})}
        {kind === 'epay' && (
          <>
            {' '}
            {select(
              '收款方式',
              'method',
              [
                ['alipay', '支付宝'],
                ['wxpay', '微信支付'],
              ],
              'alipay',
            )}
            {input(
              '指定渠道 CID',
              'cid',
              '',
              {inputMode: 'numeric', pattern: '[1-9][0-9]{0,9}'},
              '选填，须与商户后台一致，用于跳转和 API 下单。',
            )}
          </>
        )}
        {kind === 'wechat' && (
          <>
            {' '}
            {input('商户证书序列号', 'merchant_serial', '', {required: true})}
            {input('微信支付公钥 ID', 'platform_key_id', '', {required: true})}
          </>
        )}
        {(!rsa || kind === 'wechat') &&
          input(
            gm
              ? 'GMPay 商户 API 密钥'
              : kind === 'wechat'
                ? 'API v3 密钥'
                : kind === 'stripe'
                  ? 'Stripe 服务端密钥'
                  : 'Client Secret',
            'secret',
            '',
            secret,
          )}
        {['stripe', 'paypal'].includes(kind) &&
          input(kind === 'stripe' ? 'Webhook 签名密钥' : 'Webhook ID', 'webhook', '', secret)}
      </div>
      {rsa && (
        <>
          {' '}
          <label className="field">
            商户 RSA 私钥（PEM）
            <textarea
              required
              spellCheck="false"
              autoComplete="off"
              name="private_pem"
              rows="4"
              maxLength="16384"
            ></textarea>
          </label>
          <label className="field">
            平台 RSA 公钥（PKIX PEM）
            <textarea
              required
              spellCheck="false"
              autoComplete="off"
              name="public_pem"
              rows="4"
              maxLength="16384"
            ></textarea>
          </label>
        </>
      )}
      {gm && notice('只接受 GMPay v2 签名回调，须包含 network。请勿填写钱包私钥或助记词。', 'warn')}
      {(gm || kind === 'epay') &&
        check(
          '受信桥接模式',
          'bridge',
          false,
          '仅用于已部署签名桥接的商户。回调须另经商户查单核实，旧版弱签名不会入账。',
        )}
      {liveOnly
        ? notice('该渠道只支持正式商户。保存后仍须另行授权收款。', 'warn')
        : check('正式商户', 'live', false, '未勾选时仅接受测试凭据，测试单不入账。')}
      {check('已核对收款方、密钥和回调源站，确认替换本渠道全部凭据', 'confirm', false)}
    </>
  )
}
export function merchantActions(mount) {
  return {
    'payment-merchant': async initial => {
      const data = await request('/payments')
      const first = kinds.includes(initial) ? initial : kinds[0]
      open({
        title: '本机加密保存商户',
        wide: true,
        apply: '保存并停用该渠道',
        body: (
          <>
            {' '}
            {notice('仅主管理员可更改。不会回显现有密钥，保存将替换整组凭据。切换渠道会清除未保存输入。')}
            {select(
              '渠道',
              'kind',
              kinds.map(k => [k, label(k)]),
              first,
            )}
            <div id="merchant-inputs">{fields(first)}</div>
          </>
        ),
        confirm: async d => {
          if (!d.has('confirm')) throw new Error('请先确认渠道和凭据。')
          const kind = d.get('kind')
          const channel = {
            live: d.has('live') || kind === 'wechat' || kind === 'epay' || kind.startsWith('usdt_'),
            bridge: d.has('bridge'),
          }
          for (const k of [
            'merchant',
            'app',
            'secret',
            'webhook',
            'merchant_serial',
            'platform_key_id',
            'method',
            'cid',
            'endpoint',
            'private_pem',
            'public_pem',
          ]) {
            if (d.has(k)) channel[k] = d.get(k).trim()
          }
          if (kind.startsWith('usdt_')) channel.callback_version = 2
          await request('/payments/merchants/' + kind, {
            revision: data.revision,
            origin: d.get('origin').trim(),
            channel,
            confirm: true,
          })
          close()
          notify('已保存，请自检并重新授权收款。')
          await mount()
        },
      })
      $('#sheet [name=kind]').addEventListener('change', e => {
        mountRegion($('#merchant-inputs'), fields(e.target.value))
      })
    },
    'payment-forget': async kind => {
      const data = await request('/payments')
      ask(
        '移除 ' + label(kind) + ' 面板凭据',
        notice('将停止该渠道新单，恢复同名主机文件配置后也需重新授权。', 'warn'),
        '确认移除',
        async () => {
          await request('/payments/merchants/' + kind, {revision: data.revision, remove: true, confirm: true})
          close()
          await mount()
        },
      )
    },
    'payment-test': async kind => {
      const data = await request('/payments')
      const result = await request('/payments/merchants/' + kind + '/test', {revision: data.revision})
      open({
        title: label(kind) + ' · 只读自检',
        body: (
          <>
            {' '}
            {notice(result.summary)}
            <p>本次未建单、扣款或更改授权。仍需在商户侧核对回调地址与产品权限。</p>
          </>
        ),
      })
    },
  }
}

export function ruleFields(data) {
  const r = data.rules || {}
  return (
    <>
      {' '}
      <div className="fields">
        {input(
          '充值商品名',
          'recharge_product',
          r.recharge_product,
          {maxLength: '96'},
          '留空使用默认名称，最多 96 字节。',
        )}
        {input(
          '直付商品名',
          'plan_product',
          r.plan_product,
          {maxLength: '96'},
          '使用固定名称以保护套餐信息。',
        )}
        {input(
          '每户待付款上限',
          'pending_limit',
          r.pending_limit ?? 0,
          {type: 'number', min: '0', max: '100', required: true},
          '0 不限制笔数，仍执行每分钟 6 笔限制。',
        )}
        {input(
          '充值等待时间（分钟）',
          'recharge_minutes',
          r.recharge_minutes || 30,
          {type: 'number', min: '1', max: '10080', required: true},
          '套餐直付时限在套餐中设置。',
        )}
        {['alipay', 'wechat'].map(key =>
          select(
            channels[key] + '按钮路由',
            'route_' + key,
            [
              ['', '分别展示已启用渠道'],
              ...data.channels.filter(c => c.button === key).map(c => [c.kind, titleFor(c)]),
            ],
            data.routes?.[key] || '',
          ),
        )}
      </div>
      <small data-i18n="">指定路由后只开放选定渠道。停用后该按钮停止接单，请同步调整路由。</small>
    </>
  )
}
export function readRules(d) {
  const rules = {
    recharge_minutes: +d.get('recharge_minutes'),
    pending_limit: +d.get('pending_limit'),
    recharge_product: d.get('recharge_product').trim(),
    plan_product: d.get('plan_product').trim(),
  }
  const routes = {}
  for (const k of ['alipay', 'wechat']) if (d.get('route_' + k)) routes[k] = d.get('route_' + k)
  return {rules, routes}
}
