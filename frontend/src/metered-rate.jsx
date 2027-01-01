import {mountRegion} from './react-root.js'
import {$, input, select} from './ui.js'

export function tariff(rate) {
  const label =
    rate.price_milli != null
      ? '¥' + (rate.price_milli / 100000).toFixed(5)
      : '¥' + (rate.price / 100).toFixed(2)
  return label + ' / ' + (rate.unit || 'GiB') + ' × ' + rate.multiplier_milli / 1000
}
export function carryText(bill) {
  if (!bill.carry_numerator) return ''
  const raw = (BigInt(bill.carry_numerator) * 1000000n) / BigInt(bill.carry_denominator)
  return (
    <p>
      {'未扣尾数 '}
      {raw === 0n ? '不足 0.000001' : (Number(raw) / 1000000).toFixed(6)}
      {' 分 · 跨日结转'}
    </p>
  )
}
export function rateFields(r = {}, name = 'price') {
  return (
    <>
      {' '}
      {input(
        '单价（分）',
        name,
        r.price_milli != null ? r.price_milli / 1000 : (r.price ?? 100),
        {type: 'number', min: '0.001', max: '1000000', step: '0.001', required: true},
        '最低 0.001 分。',
      )}
      {select(
        '计费单位与结算方式',
        'billing_unit',
        [
          ['GiB', 'GiB · 跨日结转尾数'],
          ['GB', 'GB · 跨日结转尾数'],
          ['daily', 'GiB · 每日取整（仅整数分）'],
        ],
        r.price ? 'daily' : r.unit || 'GiB',
      )}
    </>
  )
}
export function readRate(d, multiplier, name = 'price') {
  const raw = d.get(name),
    unit = d.get('billing_unit')
  if (!/^\d+(\.\d{1,3})?$/.test(raw)) throw new Error('单价最多保留三位小数。')
  const [amount, frac = ''] = raw.split('.')
  const n = Number(amount) * 1000 + Number(frac.padEnd(3, '0'))
  if (unit === 'daily' && n % 1000) throw new Error('每日取整只支持整数分，请改用跨日结转。')
  const price = unit === 'daily' ? {price: n / 1000} : {price_milli: n, unit}
  return {...price, multiplier_milli: multiplier}
}

// Use a decoded bitmap, never user-supplied URLs, attributes or HTML.
class ProductCover extends HTMLElement {
  async connectedCallback() {
    try {
      const raw = Uint8Array.from(atob(this.dataset.png), c => c.charCodeAt(0))
      const image = await createImageBitmap(new Blob([raw], {type: 'image/png'}))
      try {
        const canvas = document.createElement('canvas')
        canvas.width = Math.min(image.width, 224)
        canvas.height = Math.max(1, Math.round((image.height * canvas.width) / image.width))
        canvas.getContext('2d').drawImage(image, 0, 0, canvas.width, canvas.height)
        this.replaceChildren(canvas)
      } finally {
        image.close()
      }
    } catch {
      this.textContent = '封面无法显示'
    }
  }
}
if (!customElements.get('hopaxis-cover')) customElements.define('hopaxis-cover', ProductCover)
export const productCover = source =>
  source ? <hopaxis-cover role="img" aria-label="按量产品封面" data-png={source ?? ''}></hopaxis-cover> : ''
export function bindCover(form, current) {
  const field = form.elements.unit_cover,
    preview = $('[data-cover-preview]', form)
  const decode = async file => {
    if (file.size > 32768 || file.type !== 'image/png') throw new Error('请使用 32 KiB 以内的 PNG。')
    const bytes = new Uint8Array(await file.arrayBuffer())
    const view = new DataView(bytes.buffer)
    if (
      bytes.length < 24 ||
      view.getUint32(0) !== 0x89504e47 ||
      view.getUint32(4) !== 0x0d0a1a0a ||
      view.getUint32(16) > 640 ||
      view.getUint32(20) > 320
    )
      throw new Error('请使用不超过 640 × 320 像素的 PNG。')
    const bitmap = await createImageBitmap(file)
    bitmap.close()
    return btoa(String.fromCharCode(...bytes))
  }
  const read = async () =>
    field.files.length ? decode(field.files[0]) : form.elements.remove_cover.checked ? undefined : current
  const update = async () => {
    field.setCustomValidity('')
    try {
      mountRegion(preview, productCover(await read()))
    } catch (e) {
      preview.textContent = e.message
      field.setCustomValidity(e.message)
    }
  }
  field.onchange = () => {
    if (field.files.length) form.elements.remove_cover.checked = false
    update()
  }
  form.elements.remove_cover.onchange = () => {
    if (form.elements.remove_cover.checked) field.value = ''
    update()
  }
  return read
}
