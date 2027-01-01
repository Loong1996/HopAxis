// User input is always interpolated as text. Only these fixed templates
// create elements. No URLs, raw tags, inline styles or attributes.
export function bulletinBody(item) {
  if (!item.rich) return item.body
  const inline = line =>
    line.split(/(\*\*[^*]+\*\*|_[^_]+_|\x60[^\x60]+\x60)/g).map((v, i) => {
      if (i % 2 === 0) return v
      if (v[0] === '*') return <strong key={i}>{v.slice(2, -2)}</strong>
      if (v[0] === '_') return <em key={i}>{v.slice(1, -1)}</em>
      return <code key={i}>{v.slice(1, -1)}</code>
    })
  return item.body.split('\n').map((line, i) => (
    <React.Fragment key={i}>
      {' '}
      {i > 0 && <br />}
      {line.startsWith('## ') ? (
        <strong>{inline(line.slice(3))}</strong>
      ) : line.startsWith('- ') ? (
        <>
          {' '}
          {'• '}
          {inline(line.slice(2))}
        </>
      ) : (
        inline(line)
      )}
    </React.Fragment>
  ))
}
