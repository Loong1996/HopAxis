import {html} from './ui.js'

function leaf(node,depth=0){
 if(!node||depth>16)return ''
 const content=node.children?.map(n=>leaf(n,depth+1))||[]
 switch(node.tag){
  case 'text':return node.text||''
  case 'plain':return html`<div class="plan-plain">${node.text}</div>`
  case 'p':return html`<p>${content}</p>`
  case 'em':return html`<em>${content}</em>`
  case 'strong':return html`<strong>${content}</strong>`
  case 'code':return html`<code>${content}</code>`
  case 'pre':return html`<pre>${content}</pre>`
  case 'br':return html`<br>`
  case 'h1':case 'h2':return html`<h4>${content}</h4>`
  case 'h3':case 'h4':return html`<h5>${content}</h5>`
  case 'h5':case 'h6':return html`<h6>${content}</h6>`
  case 'ol':return html`<ol>${content}</ol>`
  case 'ul':return html`<ul>${content}</ul>`
  case 'li':return html`<li>${content}</li>`
  case 'blockquote':return html`<blockquote>${content}</blockquote>`
  case 'table':return html`<div class="plan-table" tabindex="0"><table>${content}</table></div>`
  case 'caption':return html`<caption>${content}</caption>`
  case 'thead':return html`<thead>${content}</thead>`
  case 'tbody':return html`<tbody>${content}</tbody>`
  case 'tfoot':return html`<tfoot>${content}</tfoot>`
  case 'th':return html`<th scope="col">${content}</th>`
  case 'tr':return html`<tr>${content}</tr>`
  case 'td':return html`<td>${content}</td>`
  case 'a':{
   let u
   try{u=new URL(node.url)}catch{return content}
   if(u.protocol!=='https:'||u.username||u.password||u.port)return content
   return html`<a href="${u.href}" target="_blank" rel="noopener noreferrer nofollow" referrerpolicy="no-referrer">${content}</a><small> (${u.hostname})</small>`
  }
  default:return ''
 }
}
export function descriptionTree(tree){
 return tree?.length?html`<article class="plan-copy" translate="no">${tree.map(n=>leaf(n))}</article>`:''
}
