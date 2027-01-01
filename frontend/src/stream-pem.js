// Parse only the container. The controller still validates the entire chain,
// SNI, validity period and certificate/key pair before accepting a version.
export function splitStreamPEM(contents) {
  const fail = () => {
    throw new Error('只接受 PEM 证书链和一份未加密的 PEM 私钥。')
  }
  let certificate = '',
    key = '',
    count = 0
  for (const text of contents) {
    if (typeof text !== 'string' || text.length > 131072) fail()
    let rest = text.trim().replace(/\r\n?/g, '\n')
    if (!rest) fail()
    while (rest) {
      const type = /^-----BEGIN (CERTIFICATE|(?:RSA |EC )?PRIVATE KEY)-----\n/.exec(rest)
      if (!type) fail()
      const end = '-----END ' + type[1] + '-----'
      const pos = rest.indexOf(end)
      if (pos < 0 || rest[pos - 1] !== '\n') fail()
      const payload = rest.slice(type[0].length, pos).replace(/\n/g, '')
      if (!/^[a-zA-Z0-9+/]+={0,2}$/.test(payload) || payload.length % 4) fail()
      const block = rest.slice(0, pos + end.length) + '\n'
      if (type[1] === 'CERTIFICATE') {
        certificate += block
        if (++count > 9 || certificate.length > 98304) fail()
      } else {
        if (key || block.length > 32768) fail()
        key = block
      }
      rest = rest.slice(pos + end.length).trim()
    }
  }
  if (!count && !key) fail()
  return {certificate, key, count}
}
