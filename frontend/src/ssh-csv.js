// Deliberately small CSV dialect. The only supported fields are plain IDs,
// deployment options and a pinned SSH endpoint. No authentication material.
export function sshRows(source, grants) {
  const fail = () => {
    throw new Error('CSV 请使用指定的非敏感列和普通值，每批 1–32 台。请勿导入密码或密钥。')
  }
  if (source.length > 65536 || source.includes('\x00')) fail()
  const lines = source
    .replace(/^\uFEFF/, '')
    .trim()
    .split(/\r\n?|\n/)
    .filter(v => v.trim())
  const fields = line =>
    line.split(',').map(value => {
      const v = value.trim().replace(/^"([^"]*)"$/, '$1')
      if (/["\x00-\x1f\x7f]/u.test(v) || v.length > 253) fail()
      return v
    })
  if (lines.length < 2 || lines.length > 33) fail()
  const header = fields(lines.shift()).join(',')
  const long = header === 'node,host,port,user,fingerprint,jump,mode,drivers'
  if (!long && header !== 'node,target,mode,drivers') fail()
  const seen = new Set()
  return lines.map(line => {
    const row = fields(line)
    if (row.length !== (long ? 8 : 4)) fail()
    const node = row[0],
      mode = row.at(-2),
      drivers = row.at(-1)
    if (
      !/^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$/.test(node) ||
      !['native', 'compose', 'docker'].includes(mode) ||
      !['0', '1'].includes(drivers) ||
      (mode !== 'native' && drivers === '1')
    )
      fail()
    const allowed = grants.filter(
      h =>
        !h.jump_only &&
        (!h.node || h.node === node) &&
        (long
          ? h.host === row[1] &&
            String(h.port) === row[2] &&
            h.user === row[3] &&
            h.fingerprint === row[4] &&
            (h.jump || '') === row[5]
          : h.id === row[1]),
    )
    if (allowed.length !== 1) throw new Error('CSV 主机与本机授权清单不匹配，请核对用户、端口、指纹及跳板。')
    const grant = allowed[0]
    if (seen.has(node) || seen.has(grant.fingerprint))
      throw new Error('同一批次只能选择一次节点或 SSH 主机。')
    seen.add(node)
    seen.add(grant.fingerprint)
    return {node, target: grant.id, mode, drivers: drivers === '1'}
  })
}
