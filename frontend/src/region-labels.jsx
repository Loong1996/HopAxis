import {english} from './i18n-en.js'
import {t} from './console-preferences.js'

const provinces = {
  BJ: '北京',
  TJ: '天津',
  HE: '河北',
  SX: '山西',
  NM: '内蒙古',
  LN: '辽宁',
  JL: '吉林',
  HL: '黑龙江',
  SH: '上海',
  JS: '江苏',
  ZJ: '浙江',
  AH: '安徽',
  FJ: '福建',
  JX: '江西',
  SD: '山东',
  HA: '河南',
  HB: '湖北',
  HN: '湖南',
  GD: '广东',
  GX: '广西',
  HI: '海南',
  CQ: '重庆',
  SC: '四川',
  GZ: '贵州',
  YN: '云南',
  XZ: '西藏',
  SN: '陕西',
  GS: '甘肃',
  QH: '青海',
  NX: '宁夏',
  XJ: '新疆',
}
Object.assign(english, {
  北京: 'Beijing',
  天津: 'Tianjin',
  河北: 'Hebei',
  山西: 'Shanxi',
  内蒙古: 'Inner Mongolia',
  辽宁: 'Liaoning',
  吉林: 'Jilin',
  黑龙江: 'Heilongjiang',
  上海: 'Shanghai',
  江苏: 'Jiangsu',
  浙江: 'Zhejiang',
  安徽: 'Anhui',
  福建: 'Fujian',
  江西: 'Jiangxi',
  山东: 'Shandong',
  河南: 'Henan',
  湖北: 'Hubei',
  湖南: 'Hunan',
  广东: 'Guangdong',
  广西: 'Guangxi',
  海南: 'Hainan',
  重庆: 'Chongqing',
  四川: 'Sichuan',
  贵州: 'Guizhou',
  云南: 'Yunnan',
  西藏: 'Tibet',
  陕西: 'Shaanxi',
  甘肃: 'Gansu',
  青海: 'Qinghai',
  宁夏: 'Ningxia',
  新疆: 'Xinjiang',
  离线地址库: 'Offline address index',
  数据与许可: 'Data and licensing',
  库版本: 'Index version',
  '主索引包含国家或地区、省级编码和 ASN。内置展示索引另含部分城市和 AS 名称。':
    'The primary index holds country, province codes and ASNs. The built-in display index adds available cities and AS names.',
})
export const provinceName = key => t(provinces[key] || key)
export function attribution() {
  return (
    <small>
      <a target="_blank" rel="noopener noreferrer" referrerPolicy="no-referrer" href="https://db-ip.com">
        IP Geolocation by DB-IP
      </a>
      {' · CC BY 4.0 · '}
      <a target="_blank" rel="noopener noreferrer" referrerPolicy="no-referrer" href="https://iptoasn.com">
        IPtoASN
      </a>
      {' · PDDL 1.0'}
    </small>
  )
}
export function offlineData(data) {
  return (
    <>
      {' '}
      <details className="geo-data">
        <summary>
          {t('数据与许可')}
          {' · '}
          {data?.version || '—'}
        </summary>
        <p>{t('主索引包含国家或地区、省级编码和 ASN。内置展示索引另含部分城市和 AS 名称。')}</p>
        <b>
          {t('离线地址库')}
          {' · SHA-256'}
        </b>
        <code>{data?.sha256 || '—'}</code>
        {(data?.sources || []).map((value, i) => (
          <React.Fragment key={i}>
            {' '}
            <b>{['DB-IP IPv4', 'DB-IP IPv6', 'IPtoASN'][i]}</b>
            <code>{value}</code>
          </React.Fragment>
        ))}
      </details>
      {attribution()}
    </>
  )
}
