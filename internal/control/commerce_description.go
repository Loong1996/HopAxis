package control

import (
	"database/sql"
	"errors"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	dom "golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// Source is editable by administrators. Customers receive only a tree with
// explicitly typed content, never attributes, classes, raw markup or scripts.
type planDescription struct {
	Format string `json:"format"`
	Source string `json:"source"`
}
type descriptionNode struct {
	Tag      string            `json:"tag"`
	Text     string            `json:"text,omitempty"`
	URL      string            `json:"url,omitempty"`
	Children []descriptionNode `json:"children,omitempty"`
}

const maxDescriptionBytes = 16 << 10

func descriptionLink(s string) string {
	if s == "" || len(s) > 1024 || strings.Contains(s, "\\") || strings.IndexFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) || unicode.In(r, unicode.Cf) }) >= 0 {
		return ""
	}
	u, e := url.Parse(s)
	if e != nil || u.Scheme != "https" || u.Host == "" || u.Hostname() == "" || u.Opaque != "" || u.User != nil || u.Port() != "" && u.Port() != "443" {
		return ""
	}
	return u.String()
}

var markdownInline = regexp.MustCompile(`\[[^\[\]\n]{1,256}\]\([^\s()]{1,1000}\)|\*\*[^*\n]{1,512}\*\*|` + "`" + "[^`\\n]{1,512}" + "`" + `|\*[^*\n]{1,512}\*`)
var markdownList = regexp.MustCompile(`^([0-9]{1,4}\.|[-*+])[ \t]+(.+)`)
var markdownHeading = regexp.MustCompile(`^(#{1,6})[ \t]+(.+)`)
var markdownRule = regexp.MustCompile(`^:?-{3,}:?$`)

// Recognize a deliberately small Markdown subset. Escape every text segment
// before constructing the same inert tree used by the HTML importer.
func markdownText(s string) string {
	var b strings.Builder
	prior := 0
	for _, point := range markdownInline.FindAllStringIndex(s, -1) {
		b.WriteString(html.EscapeString(s[prior:point[0]]))
		token := s[point[0]:point[1]]
		switch {
		case token[0] == '[':
			label, link, _ := strings.Cut(token[1:len(token)-1], "](")
			b.WriteString(`<a href="` + html.EscapeString(link) + `">` + html.EscapeString(label) + "</a>")
		case strings.HasPrefix(token, "**"):
			b.WriteString("<strong>" + html.EscapeString(token[2:len(token)-2]) + "</strong>")
		case token[0] == '*':
			b.WriteString("<em>" + html.EscapeString(token[1:len(token)-1]) + "</em>")
		default:
			b.WriteString("<code>" + html.EscapeString(token[1:len(token)-1]) + "</code>")
		}
		prior = point[1]
	}
	b.WriteString(html.EscapeString(s[prior:]))
	return b.String()
}
func markdownCells(s string) []string {
	s = strings.TrimSpace(s)
	if !strings.Contains(s, "|") {
		return nil
	}
	v := strings.Split(strings.Trim(s, "|"), "|")
	if len(v) < 2 || len(v) > 20 {
		return nil
	}
	for i := range v {
		v[i] = strings.TrimSpace(v[i])
	}
	return v
}
func markdownBlocks(s string) string {
	var b strings.Builder
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		if title := markdownHeading.FindStringSubmatch(line); title != nil {
			level := string(rune('0' + len(title[1])))
			b.WriteString("<h" + level + ">" + markdownText(title[2]) + "</h" + level + ">")
			continue
		}
		if marker := markdownList.FindStringSubmatch(line); marker != nil {
			kind := "ul"
			ordered := strings.HasSuffix(marker[1], ".")
			if ordered {
				kind = "ol"
			}
			b.WriteString("<" + kind + ">")
			for {
				b.WriteString("<li>" + markdownText(marker[2]) + "</li>")
				if i+1 == len(lines) {
					break
				}
				marker = markdownList.FindStringSubmatch(strings.TrimSpace(lines[i+1]))
				if marker == nil || strings.HasSuffix(marker[1], ".") != ordered {
					break
				}
				i++
			}
			b.WriteString("</" + kind + ">")
			continue
		}
		if cols := markdownCells(line); len(cols) > 0 && i+1 < len(lines) {
			separator := markdownCells(lines[i+1])
			if len(cols) == len(separator) && !slices.ContainsFunc(separator, func(x string) bool { return !markdownRule.MatchString(x) }) {
				b.WriteString("<table><thead><tr>")
				for _, cell := range cols {
					b.WriteString("<th>" + markdownText(cell) + "</th>")
				}
				b.WriteString("</tr></thead><tbody>")
				i++
				for i+1 < len(lines) {
					row := markdownCells(lines[i+1])
					if len(row) != len(cols) {
						break
					}
					b.WriteString("<tr>")
					for _, cell := range row {
						b.WriteString("<td>" + markdownText(cell) + "</td>")
					}
					b.WriteString("</tr>")
					i++
				}
				b.WriteString("</tbody></table>")
				continue
			}
		}
		b.WriteString("<p>" + markdownText(line) + "</p>")
	}
	return b.String()
}

func (d *planDescription) render() ([]descriptionNode, error) {
	if d == nil {
		return nil, nil
	}
	if len(d.Source) > maxDescriptionBytes || !utf8.ValidString(d.Source) || strings.ContainsRune(d.Source, 0) {
		return nil, problem(422, "套餐说明须为有效文本，最多 16 KiB")
	}
	raw := d.Source
	switch d.Format {
	case "text":
		if strings.TrimSpace(raw) == "" {
			return nil, nil
		}
		return []descriptionNode{{Tag: "plain", Text: raw}}, nil
	case "markdown":
		raw = markdownBlocks(raw)
	case "html":
	default:
		return nil, problem(422, "请选择纯文本、Markdown 或安全 HTML")
	}
	context := &dom.Node{Type: dom.ElementNode, Data: "div", DataAtom: atom.Div}
	roots, err := dom.ParseFragment(strings.NewReader(raw), context)
	if err != nil {
		return nil, problem(422, "套餐说明格式无效")
	}
	var result []descriptionNode
	budget := 1200
	var appendSafe func(*[]descriptionNode, *dom.Node, int) error
	appendSafe = func(out *[]descriptionNode, n *dom.Node, depth int) error {
		budget--
		if depth > 14 || budget < 0 {
			return problem(422, "套餐说明嵌套过深或元素过多")
		}
		if n.Type == dom.TextNode {
			if n.Data != "" {
				*out = append(*out, descriptionNode{Tag: "text", Text: n.Data})
			}
			return nil
		}
		if n.Type != dom.ElementNode || n.Namespace != "" {
			return nil
		}
		tag := n.Data
		switch tag {
		case "h1", "h2", "h3", "h4", "h5", "h6", "p", "br", "ol", "ul", "li", "code", "pre", "strong", "em", "blockquote", "table", "caption", "thead", "tbody", "tfoot", "tr", "th", "td", "a":
		case "i":
			tag = "em"
		case "b":
			tag = "strong"
		case "div", "span", "section", "article", "main":
			tag = ""
		default:
			return nil
		}
		next := descriptionNode{Tag: tag}
		if tag == "a" {
			for _, attr := range n.Attr {
				if attr.Namespace == "" && attr.Key == "href" {
					next.URL = descriptionLink(attr.Val)
					break
				}
			}
			if next.URL == "" {
				next.Tag = ""
			}
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			if err := appendSafe(&next.Children, child, depth+1); err != nil {
				return err
			}
		}
		if next.Tag == "" {
			*out = append(*out, next.Children...)
		} else if next.Tag == "br" || len(next.Children) > 0 {
			*out = append(*out, next)
		}
		return nil
	}
	for _, n := range roots {
		if err = appendSafe(&result, n, 0); err != nil {
			return nil, err
		}
	}
	return result, nil
}

type descriptionTemplate struct {
	ID   string          `json:"id"`
	Name string          `json:"name"`
	Body planDescription `json:"body"`
}
type descriptionTemplates struct {
	Revision int64                 `json:"revision"`
	Items    []descriptionTemplate `json:"items"`
}

const descriptionStore = "commerce/descriptions/v1"

func readDescriptions(db persist.DB) (descriptionTemplates, error) {
	b := descriptionTemplates{Revision: 1, Items: []descriptionTemplate{}}
	e := persist.Load(db, descriptionStore, &b)
	if errors.Is(e, sql.ErrNoRows) {
		e = nil
	}
	return b, e
}
func init() {
	register(module{App: "commerce", Routes: func(s *Server, m *http.ServeMux) {
		s.adminRoute(m, "POST /commerce/descriptions/preview", func(r *http.Request) (any, error) {
			var input planDescription
			if err := decode(r, &input); err != nil {
				return nil, err
			}
			return input.render()
		})
		s.adminRoute(m, "GET /commerce/descriptions", func(r *http.Request) (any, error) { return readDescriptions(s.db) })
		s.adminRoute(m, "POST /commerce/descriptions", func(r *http.Request) (any, error) {
			var input struct {
				Revision int64               `json:"revision"`
				Delete   bool                `json:"delete"`
				Item     descriptionTemplate `json:"item"`
			}
			if err := decode(r, &input); err != nil {
				return nil, err
			}
			var out descriptionTemplates
			err := s.db.Update(func(tx *sql.Tx) error {
				saved, e := readDescriptions(tx)
				if e != nil {
					return e
				}
				if input.Revision != saved.Revision {
					return problem(409, "模板已变更，请刷新后重新核对")
				}
				item := input.Item
				index := slices.IndexFunc(saved.Items, func(v descriptionTemplate) bool { return v.ID == item.ID })
				if item.ID != "" && index < 0 || input.Delete && index < 0 {
					return problem(404, "未找到说明模板")
				}
				event := "plan_description_save"
				if input.Delete {
					saved.Items = slices.Delete(saved.Items, index, index+1)
					event = "plan_description_remove"
				} else {
					if !commerceText(item.Name, 56) || strings.TrimSpace(item.Body.Source) == "" {
						return problem(422, "请填写模板名称和内容")
					}
					if _, e = item.Body.render(); e != nil {
						return e
					}
					if index < 0 {
						if len(saved.Items) >= 64 {
							return problem(409, "最多保存 64 个说明模板")
						}
						item.ID = identity.Random()
						saved.Items = append(saved.Items, item)
					} else {
						saved.Items[index] = item
					}
				}
				saved.Revision++
				if e = persist.Save(tx, descriptionStore, saved); e != nil {
					return e
				}
				out = saved
				return audit(tx, "admin", event, item.ID)
			})
			return out, err
		})
	}})
}
