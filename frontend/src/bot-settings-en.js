import {english} from './i18n-en.js'
const labels = {
  接入凭据: 'Connection credentials',
  机器人门户地址: 'Bot portal URL',
  设置门户地址: 'Set portal URL',
  回调路径: 'Callback paths',
  个人机器人回调: 'Personal bot webhook',
  管理员机器人回调: 'Administrator bot webhook',
  'Discord 交互端点': 'Discord interactions endpoint',
  未启用或缺少凭据: 'Disabled or missing credentials',
  网页接入设置: 'Web configuration',
  未配置凭据: 'Missing credentials',
  部署环境: 'Deployment environment',
  '在本页配置机器人和门户地址。保存凭据不会主动联系平台，开通接收、私聊投递和业务授权需分别确认。':
    'Configure bots and the portal URL here. Saving credentials does not contact a provider. Confirm inbound, outbound and business permissions separately.',
  '令牌已变化，请重新配置接收方式。': 'The token changed. Configure the receiving mode again.',
  '高位端口可使用长轮询。先配置个人回调密钥与令牌，再选择接收方式。在线自检需要明确确认。':
    'Use long polling on high ports. Set the personal webhook secret and token before choosing the receiving mode. Live checks require confirmation.',
  '授权指定的管理员查询、续期和重置用量': 'Allow the selected administrator to query, renew and reset usage',
}
for (const [k, v] of Object.entries(labels)) if (!Object.hasOwn(english, k)) english[k] = v
