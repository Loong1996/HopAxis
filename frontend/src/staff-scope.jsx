import {emptyRegion} from './react-root.js'
import {close} from './sheet.js'
import {dismissResult} from './feedback.js'
import {mountObserve} from './observe.js'

// 角色预设的勾选仅用于说明。切回自定义时应恢复本次编辑的选择，
// 否则一次预览审计员权限就可能意外开通操作记录。
const drafts = new WeakMap()
function rememberCustom(event) {
  const role = event.target
  if (!role.matches('#sheet select[name="role"]')) return
  const fields = role.form.querySelectorAll('#staff-rights input[type="checkbox"]')
  if (!fields.length) return
  if (role.value === 'custom') {
    const saved = drafts.get(role)
    for (const field of fields) field.checked = saved?.has(field.name) ?? false
  } else if (!fields[0].disabled) {
    drafts.set(role, new Set([...fields].filter(f => f.checked).map(f => f.name)))
  }
}

function identity(state) {
  const staff = state.staff
  return staff
    ? JSON.stringify([staff.username, staff.version, staff.role, staff.permissions, staff.operations])
    : 'admin'
}

// app.js 启动时调用一次。登录页调用 sync(null)，刷新时在替换 ui.state
// 之前调用 if (sync(data)) return。实际权限仍由控制器逐项校验。
export function installStaffScope(ui) {
  document.addEventListener('change', rememberCustom, true)
  return function sync(next) {
    const permissions = next?.staff?.permissions || []
    const root = document.documentElement
    for (const name of ['routes', 'observe', 'usage', 'jobs']) {
      root.classList.toggle('staff-' + name, permissions.includes(name + '.read'))
    }
    const changed = ui.state && next && identity(ui.state) !== identity(next)
    if (next && !changed) return false

    close()
    dismissResult()
    const toast = document.getElementById('toast')
    toast.classList.remove('visible', 'problem')
    emptyRegion(toast)
    emptyRegion(document.getElementById('shell'))
    // 此时监控面板已卸载。使在途响应失效并取消未完成测试的轮询。
    mountObserve()
    if (!changed) return false

    // 另一个标签页替换了会话。重建页面，同时销毁旧模块缓存和异步回调。
    ui.state = null
    location.reload()
    return true
  }
}
