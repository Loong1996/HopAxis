import {size, notice, details} from './ui.js'
import {open} from './sheet.js'
import {name, request} from './state.js'

export async function budgetDetails(id) {
  const report = await request('/shared-quotas?service=' + encodeURIComponent(id))
  const pair = values => (values[1] ? size(values[0]) + ' / ' + size(values[1]) : size(values[0]))
  open({
    title: '共享额度核销',
    body: (
      <>
        {' '}
        {report.length
          ? report.map((r, index) => (
              <section key={index} className="surface block">
                <h3 data-i18n="">{r.scope === 'rule' ? '跨入口共享总额度' : '授权共享总量'}</h3>
                {details([
                  ['总额度', size(r.quota)],
                  ['已核销', size(r.consumed)],
                  ['剩余', size(r.remaining)],
                  ['已核销及已分配', size(r.held)],
                ])}
                {r.entries?.map(e => (
                  <article className="record">
                    <strong translate="no">{name('nodes', e.node)}</strong>
                    {details([
                      ['已使用原始字节', pair(e.used)],
                      ['含预留原始字节', pair(e.held)],
                    ])}
                    {e.reclaiming && notice('等待节点确认收回份额')}
                    {e.retired && notice('已退回未用份额')}
                  </article>
                ))}
                {r.gap && notice('异常退出时未核实的预留按上限保护，不作为账单。', 'warn')}
              </section>
            ))
          : notice('当前没有活动的共享额度。')}
        {notice('各节点显示扣倍率之前的份额。较大方向分别显示上传和下载，控制器核销后再按倍率换算。')}
      </>
    ),
  })
}
