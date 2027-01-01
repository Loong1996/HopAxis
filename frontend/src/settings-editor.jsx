import {open, back, notify} from './sheet.js'
import {approved, approval} from './maintenance-actions.js'
import {catalog, request} from './state.js'
import {t} from './i18n.js'
import {icon, notice} from './ui.js'

const pathFor = id => '/console-settings/' + encodeURIComponent(id)
const privateField = field => ['key', 'secret', 'private-file'].includes(field.type)
const fileField = field => ['file', 'private-file'].includes(field.type)
const changed = id => window.dispatchEvent(new CustomEvent('configuration-saved', {detail: id}))

function Field({field, saved, values, overwrite, update}) {
  const {key, label, type, help, required} = field
  const [clear, setClear] = React.useState(false)
  const [modified, setModified] = React.useState(false)
  const id = React.useId()
  const inherited = saved && !overwrite && !clear && !modified
  const common = {
    id,
    name: 'value-' + key,
    required: required && !inherited,
    'data-config-field': key,
    'data-keep': inherited ? 'yes' : undefined,
    'aria-describedby': help ? id + '-hint' : undefined,
    onChange: e => {
      const el = e.currentTarget
      const value = type === 'check' ? (el.checked ? '1' : '') : el.value
      setModified(!!value)
      if (!privateField(field) && !fileField(field)) update(key, value)
      else if (privateField(field)) update(key, !!value, true)
    },
  }
  const value = values[key] || ''
  function control() {
    if (type === 'check') return <input {...common} type="checkbox" checked={value === '1'} />
    if (type === 'select' || type === 'node') {
      const choices =
        type === 'node'
          ? catalog().nodes.map(n => [n.id, n.name ? n.name + ' · ' + n.id : n.id])
          : field.options.map(o => [o, o])
      return (
        <select {...common} value={value}>
          <option value="">{t(required ? '请选择' : '未指定')}</option>
          {value && !choices.some(([k]) => k === value) && <option value={value}>{value}</option>}
          {choices.map(([code, name]) => (
            <option key={code} translate="no" value={code}>
              {name}
            </option>
          ))}
        </select>
      )
    }
    if (type === 'private-file') return <input {...common} type="file" />
    const prompt = inherited ? t('已保存，留空不变') : ''
    if (type === 'textarea' || type === 'key' || type === 'file') {
      return (
        <textarea
          {...common}
          rows={type === 'file' ? 6 : 3}
          defaultValue={value}
          placeholder={prompt}
          autoComplete="off"
          spellCheck={false}
          autoCapitalize="off"
        />
      )
    }
    const inputType =
      type === 'secret' ? 'password' : ['number', 'url', 'email'].includes(type) ? type : 'text'
    return (
      <input
        {...common}
        type={inputType}
        defaultValue={value}
        placeholder={prompt}
        autoComplete={privateField(field) ? 'new-password' : 'off'}
        spellCheck={false}
        autoCapitalize="off"
      />
    )
  }
  const caption = <span data-i18n="">{label}</span>
  return (
    <div
      className={
        'config-field ' + (['textarea', 'key', 'file', 'private-file', 'check'].includes(type) ? 'full' : '')
      }
    >
      <label htmlFor={id} className={type === 'check' ? 'check' : 'field'}>
        {type === 'check' ? (
          <>
            {control()}
            {caption}
          </>
        ) : (
          <>
            {caption}
            {control()}
          </>
        )}
      </label>
      {help && (
        <small id={id + '-hint'} data-i18n="">
          {help}
        </small>
      )}
      {type === 'file' && (
        <input
          type="file"
          aria-label={t('从文件载入') + ' · ' + t(label)}
          onChange={async e => {
            const el = e.currentTarget,
              file = el.files[0],
              target = document.getElementById(id)
            if (!file) return
            if (file.size > 2 * 1024 * 1024) {
              el.value = ''
              notify(t('文件过大'), true)
              return
            }
            try {
              const text = await file.text()
              if (el.files[0] === file && target?.isConnected) {
                target.value = text
                update(key, text)
              }
            } catch {
              notify(t('无法读取文件'), true)
            }
          }}
        />
      )}
      {saved &&
        !modified &&
        (overwrite ? (
          <small className="config-issue" data-i18n="">
            目标已更改，原凭据不会沿用。
          </small>
        ) : required ? (
          <small data-i18n="">已保存，留空不变</small>
        ) : (
          <label className="check">
            <input type="checkbox" checked={clear} onChange={e => setClear(e.target.checked)} />
            <span data-i18n="">移除已保存的凭据</span>
          </label>
        ))}
    </div>
  )
}

function Row({config, previous, index, remove}) {
  const original = config.rows[previous - 1] || {}
  const [values, setValues] = React.useState(original)
  const [secretsChanged, setSecretsChanged] = React.useState({})
  const overwrite = config.secret_binding?.some(
    k => secretsChanged[k] || (original[k] || '') !== (values[k] || '').trim(),
  )
  const kept = config.kept[previous - 1] || {}
  return (
    <fieldset data-config-row={previous} className="config-row">
      {config.limit > 1 && (
        <legend>
          {index + 1}　{values.name || values.id || t('配置项')}
        </legend>
      )}
      {config.fields.map(field => (
        <Field
          key={field.key}
          field={field}
          saved={kept[field.key]}
          values={values}
          overwrite={overwrite}
          update={(key, value, privateValue) =>
            (privateValue ? setSecretsChanged : setValues)(before => ({...before, [key]: value}))
          }
        />
      ))}
      {remove && (
        <button type="button" className="btn small plain red" onClick={remove}>
          {icon('trash')}
          {t('移除此项')}
        </button>
      )}
    </fieldset>
  )
}

function Editor({config, onReset}) {
  const [rows, setRows] = React.useState(() =>
    config.rows.length ? config.rows.map((_, i) => ({key: i, previous: i + 1})) : [{key: 0, previous: 0}],
  )
  const next = React.useRef(rows.length)
  const add = () => {
    const key = next.current++
    setRows(list => [...list, {key, previous: 0}])
  }
  return (
    <section className="config-editor" data-config={config.id}>
      <p className="hint" data-i18n="">
        {config.info}
      </p>
      {config.local && notice(t('已有部署配置。还原面板设置后将继续使用部署配置。'))}
      {rows.map(({key, previous}, i) => (
        <Row
          key={key}
          config={config}
          previous={previous}
          index={i}
          remove={rows.length > 1 ? () => setRows(old => old.filter(v => v.key !== key)) : undefined}
        />
      ))}
      <div className="actions">
        {rows.length < config.limit && (
          <button className="btn small" onClick={add} type="button">
            {icon('add')}
            {t('再添加一项')}
          </button>
        )}
        {config.configured > 0 && (
          <button className="btn small plain red" onClick={onReset} type="button">
            {t('还原面板设置')}
          </button>
        )}
      </div>
      <section className="config-auth">{approval('我已核对配置及影响范围')}</section>
    </section>
  )
}

async function readRows(form) {
  const rows = []
  for (const row of form.querySelectorAll('[data-config-row]')) {
    const item = {previous: Number(row.dataset.configRow), values: {}, keep: []}
    for (const input of row.querySelectorAll('[data-config-field]')) {
      const key = input.dataset.configField
      if (input.dataset.keep) {
        item.keep.push(key)
        continue
      }
      if (input.type === 'file') {
        const file = input.files[0]
        if (!file) continue
        if (file.size > 1536 * 1024) throw new Error(t('文件过大'))
        const raw = new Uint8Array(await file.arrayBuffer())
        let text = ''
        for (let n = 0; n < raw.length; n += 8192) text += String.fromCharCode(...raw.subarray(n, n + 8192))
        item.values[key] = btoa(text)
        raw.fill(0)
      } else item.values[key] = input.type === 'checkbox' ? (input.checked ? '1' : '') : input.value
    }
    rows.push(item)
  }
  return rows
}

export async function editSetting(id) {
  const path = pathFor(id)
  const config = await request(path)
  const reset = () =>
    open({
      title: '还原面板设置',
      push: true,
      danger: true,
      apply: '确认还原',
      body: (
        <>
          {notice(
            config.local
              ? '移除网页中保存的配置和凭据，重新使用部署配置。'
              : '移除网页中保存的配置和凭据，恢复初始状态。',
            'warn',
          )}
          <p>
            <strong data-i18n="">{config.name}</strong>
          </p>
          {approval('我已核对配置及影响范围')}
        </>
      ),
      confirm: async (d, form) => {
        await approved(path, {revision: config.revision, reset: true}, d, form)
        back()
        back()
        changed(id)
        notify(t('已还原面板设置'))
      },
    })
  open({
    title: t(config.name),
    wide: true,
    push: !!document.querySelector('#sheet[open]'),
    body: <Editor config={config} onReset={reset} />,
    apply: '保存设置',
    confirm: async (d, form) => {
      let rows
      try {
        rows = await readRows(form)
        await approved(path, {revision: config.revision, rows}, d, form)
      } finally {
        form.elements.password.value = ''
        form.elements.otp.value = ''
      }
      back()
      changed(id)
      notify(t('设置已保存'))
    },
  })
}
