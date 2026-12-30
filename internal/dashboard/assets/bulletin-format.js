import {html} from './ui.js'

// User input is always interpolated as text. Only these fixed templates
// create elements. No URLs, raw tags, inline styles or attributes.
export function bulletinBody(item){
 if(!item.rich)return item.body
 const inline=line=>line.split(/(\*\*[^*]+\*\*|_[^_]+_|\x60[^\x60]+\x60)/g).map((v,i)=>{
  if(i%2===0)return v
  if(v[0]==='*')return html`<strong>${v.slice(2,-2)}</strong>`
  if(v[0]==='_')return html`<em>${v.slice(1,-1)}</em>`
  return html`<code>${v.slice(1,-1)}</code>`
 })
 return item.body.split('\n').map((line,i)=>html`${i>0&&html`<br>`}${line.startsWith('## ')?html`<strong>${inline(line.slice(3))}</strong>`:line.startsWith('- ')?html`• ${inline(line.slice(2))}`:inline(line)}`)
}
