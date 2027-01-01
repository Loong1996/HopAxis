import {english} from './i18n-en.js'
const additions = {
  '请选择供应商并确认模型设置，再启用分析。':
    'Choose a provider and confirm the model before enabling analysis.',
  '只读取服务的模型列表，不发送运维数据。': 'Fetch the model list without sending operational data.',
  模型供应商: 'Model providers',
  添加供应商: 'Add provider',
  编辑供应商: 'Edit provider',
  删除供应商: 'Delete provider',
  '支持多个 OpenAI 兼容服务。仅默认模型可用于分析，添加或保存配置不会主动联系服务。':
    'Add multiple OpenAI-compatible services. Only the default model is used for analysis. Saving settings does not contact a provider.',
  '还没有模型。可直接填写兼容接口，服务不需要 API Key 时留空。':
    'Add a compatible endpoint. Leave the API key blank for services without authentication.',
  '环境配置的地址和凭据由部署者管理。可以调整模型参数，面板配置不会覆盖环境凭据。':
    'Deployment endpoints and keys remain under operator control. You can adjust the generation settings here.',
  '环境配置未生效。可检查部署参数，也可以在此单独添加供应商。':
    'No deployment provider is available. Review its settings or add a provider here.',
  默认模型: 'Default model',
  环境配置: 'Environment',
  面板配置: 'Dashboard',
  已设置密钥: 'Key saved',
  未使用密钥: 'No key',
  设为默认: 'Make default',
  设为默认模型: 'Set as default model',
  验证模型: 'Test model',
  仅本次验证: 'Test once',
  '将向该服务发送固定的 OK 测试消息，不含业务数据。服务商可能收取少量费用。':
    'Send a fixed OK message without operational data. The provider may charge for this request.',
  模型验证通过: 'Model test passed',
  自定义兼容接口: 'Custom endpoint',
  阿里云百炼: 'Alibaba Cloud Model Studio',
  服务类型: 'Provider type',
  接口地址: 'API endpoint',
  'API Key（可选）': 'API key (optional)',
  本机模型: 'Local service',
  '留空保留当前目标。更换地址时须同时更换或清除原密钥。':
    'Leave blank to keep the endpoint. When changing it, replace or clear the saved key.',
  '填写受信任的 HTTPS 根地址、API 基地址或完整的 /chat/completions 地址。':
    'Enter a trusted HTTPS origin, API base URL, or full /chat/completions endpoint.',
  '仅限控制器所在环境的 127.0.0.1 或 [::1]，需显式填写 1024 以上端口。':
    'Use 127.0.0.1 or [::1] in the controller network namespace. Include port 1024 or above.',
  '已加密保存，留空保留。密钥无法回看。':
    'The encrypted key cannot be viewed. Leave this field blank to keep it.',
  '服务无需认证时留空。只使用此服务的独立密钥。':
    'Use a dedicated key. Leave blank if authentication is unnecessary.',
  '清除已保存的 API Key': 'Clear saved API key',
  '请只选择更换密钥或清除密钥。': 'Choose either replace or clear.',
  '请填写完整的模型服务地址。': 'Enter the full model endpoint.',
  获取模型列表: 'Fetch models',
  清除密钥: 'Clear key',
  使用新密钥: 'Use new key',
  保留密钥: 'Keep key',
  '此项是默认模型。保存后需重新授权 AI 分析。':
    'This is the default model. Re-enable AI analysis after saving.',
  '切换后会关闭 AI 分析，必须重新授权。': 'Switching turns off AI analysis until you re-enable it.',
  '仅在控制器保存设置。保存不会发送测试请求或开启分析。':
    'Save settings on the controller without contacting the provider or enabling analysis.',
  '删除会同时移除该档案的密钥。删除默认模型后不会自动切换。':
    'The key will also be removed. Deleting the default leaves no model selected.',
  我已核对本次变更和授权范围: 'I reviewed this change and its permissions',
  我信任该地址并同意本次访问: 'I trust this endpoint and authorize this request',
  'MCP 接入设置': 'MCP access',
  允许接入: 'Access allowed',
  已登记客户端: 'Registered clients',
  旧版环境令牌: 'Legacy environment token',
  '允许只读 MCP 接入': 'Allow read-only MCP access',
  允许旧版环境令牌: 'Allow legacy environment token',
  '创建独立限期客户端即可使用。只读 MCP 不会调用模型，也不需要模型密钥。':
    'Issue a separate expiring credential per client. Read-only MCP never calls a model or requires a model key.',
  '关闭后立即阻止新请求。保留原工具选择和客户端，到期时间不变。':
    'Block new requests immediately. Tool choices, clients and expiry dates are preserved.',
  '建议逐个签发独立令牌，然后停用旧版共用令牌。':
    'Issue individual credentials before disabling the shared token.',
  调整授权并换发: 'Edit and rotate',
  换发客户端凭据: 'Rotate client credential',
  '换发后旧令牌立即失效。请保存新令牌并更新客户端。':
    'The previous token stops working immediately. Save the new one and update your client.',
  确认换发: 'Rotate token',
  我同意使旧令牌失效: 'Invalidate the previous token',
  '示例 · 自用模型': 'Example · My model',
}
for (const [k, v] of Object.entries(additions)) if (!Object.hasOwn(english, k)) english[k] = v
