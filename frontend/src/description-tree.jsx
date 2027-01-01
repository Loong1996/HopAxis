function leaf(node, depth = 0) {
  if (!node || depth > 16) return ''
  const content = node.children?.map(n => leaf(n, depth + 1)) || []
  switch (node.tag) {
    case 'text':
      return node.text || ''
    case 'plain':
      return <div className="plan-plain">{node.text}</div>
    case 'p':
      return <p>{content}</p>
    case 'em':
      return <em>{content}</em>
    case 'strong':
      return <strong>{content}</strong>
    case 'code':
      return <code>{content}</code>
    case 'pre':
      return <pre>{content}</pre>
    case 'br':
      return <br />
    case 'h1':
    case 'h2':
      return <h4>{content}</h4>
    case 'h3':
    case 'h4':
      return <h5>{content}</h5>
    case 'h5':
    case 'h6':
      return <h6>{content}</h6>
    case 'ol':
      return <ol>{content}</ol>
    case 'ul':
      return <ul>{content}</ul>
    case 'li':
      return <li>{content}</li>
    case 'blockquote':
      return <blockquote>{content}</blockquote>
    case 'table':
      return (
        <div className="plan-table" tabIndex="0">
          <table>{content}</table>
        </div>
      )
    case 'caption':
      return <caption>{content}</caption>
    case 'thead':
      return <thead>{content}</thead>
    case 'tbody':
      return <tbody>{content}</tbody>
    case 'tfoot':
      return <tfoot>{content}</tfoot>
    case 'th':
      return <th scope="col">{content}</th>
    case 'tr':
      return <tr>{content}</tr>
    case 'td':
      return <td>{content}</td>
    case 'a': {
      let u
      try {
        u = new URL(node.url)
      } catch {
        return content
      }
      if (u.protocol !== 'https:' || u.username || u.password || u.port) return content
      return (
        <>
          {' '}
          <a href={u.href} target="_blank" rel="noopener noreferrer nofollow" referrerPolicy="no-referrer">
            {content}
          </a>
          <small>
            {' ('}
            {u.hostname})
          </small>
        </>
      )
    }
    default:
      return ''
  }
}
export function descriptionTree(tree) {
  return tree?.length ? (
    <article className="plan-copy" translate="no">
      {tree.map(n => leaf(n))}
    </article>
  ) : (
    ''
  )
}
