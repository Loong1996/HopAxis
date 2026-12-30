// Package xlsx writes trusted statement layouts and untrusted cell values
// without formulas, hyperlinks, shared-string caches or external relationships.
package xlsx

import (
	"archive/zip"
	"bufio"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	ns          = "http://schemas.openxmlformats.org/spreadsheetml/2006/main"
	rels        = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
	packageRels = "http://schemas.openxmlformats.org/package/2006/relationships"
	header      = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`
	maxRows     = 1048576
)

type Cell struct {
	Value     string `json:"v"`
	Numeric   bool   `json:"n,omitempty"`
	Precision int    `json:"p,omitempty"`
}

func Text(value string) Cell { return Cell{Value: value} }

var decimal = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?$`)

// Excel has a 15-digit precision ceiling. Preserve longer amounts as
// exact decimal text. Identifiers are always explicit inline strings.
func Amount(value string, precision int) Cell {
	if !decimal.MatchString(value) || precision < 0 || precision > 18 || len(strings.TrimLeft(strings.ReplaceAll(value, ".", ""), "-0")) > 15 {
		return Text(value)
	}
	return Cell{Value: value, Numeric: true, Precision: precision}
}

type Book struct {
	archive            *zip.Writer
	names              []string
	stream             *bufio.Writer
	name               string
	titles             []string
	maxRows, row, part int
}

func New(out io.Writer) *Book { return &Book{archive: zip.NewWriter(out), maxRows: maxRows} }
func column(n int) string {
	var buf [5]byte
	i := len(buf)
	for n > 0 {
		n--
		i--
		buf[i] = byte('A' + n%26)
		n /= 26
	}
	return string(buf[i:])
}
func (b *Book) write(name, raw string) error {
	w, e := b.archive.Create(name)
	if e != nil {
		return e
	}
	_, e = io.WriteString(w, header+raw)
	return e
}
func (b *Book) Sheet(name string, titles []string) error {
	if len(titles) == 0 || len(titles) > 16384 || name == "" || utf8.RuneCountInString(name) > 25 || strings.ContainsAny(name, `[]:*?/\'"<> &`) {
		return errors.New("invalid statement layout")
	}
	if e := b.finishSheet(); e != nil {
		return e
	}
	b.name, b.titles, b.part = name, titles, 0
	return b.newPart()
}
func (b *Book) newPart() error {
	b.part++
	title := b.name
	if b.part > 1 {
		title += "-" + strconv.Itoa(b.part)
	}
	b.names = append(b.names, title)
	w, e := b.archive.Create("xl/worksheets/sheet" + strconv.Itoa(len(b.names)) + ".xml")
	if e != nil {
		return e
	}
	b.stream = bufio.NewWriterSize(w, 64*1024)
	b.row = 0
	fmt.Fprintf(b.stream, header+`<worksheet xmlns="%s"><sheetViews><sheetView workbookViewId="0" showGridLines="0"><pane ySplit="1" topLeftCell="A2" activePane="bottomLeft" state="frozen"/></sheetView></sheetViews><sheetFormatPr defaultRowHeight="19"/><cols>`, ns)
	cells := make([]Cell, len(b.titles))
	for i, name := range b.titles {
		cells[i] = Text(name)
		width := max(17, min(38, utf8.RuneCountInString(name)*2+4))
		if i == 0 || strings.Contains(name, "ID") || strings.Contains(name, "编号") || strings.Contains(name, "Reference") {
			width = 33
		}
		if strings.Contains(name, "UTC") {
			width = 24
		}
		if strings.Contains(name, "Note") || strings.Contains(name, "摘要") {
			width = 50
		}
		fmt.Fprintf(b.stream, `<col min="%d" max="%d" width="%d" customWidth="1"/>`, i+1, i+1, width)
	}
	b.stream.WriteString("</cols><sheetData>")
	return b.Row(cells)
}
func (b *Book) Row(cells []Cell) error {
	if b.stream == nil || len(cells) != len(b.titles) {
		return errors.New("statement columns do not match header")
	}
	if b.row == b.maxRows {
		if e := b.finishSheet(); e != nil {
			return e
		}
		if e := b.newPart(); e != nil {
			return e
		}
	}
	b.row++
	w := b.stream
	n := strconv.Itoa(b.row)
	w.WriteString(`<row r="` + n + `"`)
	if b.row == 1 {
		w.WriteString(` ht="30" customHeight="1"`)
	}
	w.WriteByte('>')
	for i, cell := range cells {
		if cell.Value == "" && b.row != 1 {
			continue
		}
		style := 2
		number := cell.Numeric && b.row != 1 && Amount(cell.Value, cell.Precision).Numeric
		if number {
			style = 3 + cell.Precision
		}
		if b.row == 1 {
			style = 1
		} else if b.row%2 == 1 {
			style += 20
		}
		w.WriteString(`<c r="` + column(i+1) + n + `" s="` + strconv.Itoa(style) + `"`)
		if number {
			w.WriteString(` t="n"><v>` + cell.Value + `</v></c>`)
			continue
		}
		w.WriteString(` t="inlineStr"><is><t xml:space="preserve">`)
		if e := xml.EscapeText(w, []byte(cell.Value)); e != nil {
			return e
		}
		w.WriteString("</t></is></c>")
	}
	_, err := w.WriteString("</row>")
	return err
}
func (b *Book) finishSheet() error {
	if b.stream == nil {
		return nil
	}
	fmt.Fprintf(b.stream, `</sheetData><autoFilter ref="A1:%s%d"/><pageMargins left="0.3" right="0.3" top="0.5" bottom="0.5" header="0.2" footer="0.2"/></worksheet>`, column(len(b.titles)), b.row)
	e := b.stream.Flush()
	b.stream = nil
	return e
}
func (b *Book) Close() error {
	if e := b.finishSheet(); e != nil {
		return e
	}
	if len(b.names) == 0 {
		return errors.New("empty statement layout")
	}
	if e := b.write("_rels/.rels", `<Relationships xmlns="`+packageRels+`"><Relationship Id="rId1" Type="`+rels+`/officeDocument" Target="xl/workbook.xml"/></Relationships>`); e != nil {
		return e
	}
	var book, links, types strings.Builder
	fmt.Fprintf(&book, `<workbook xmlns="%s" xmlns:r="%s"><bookViews><workbookView activeTab="0"/></bookViews><sheets>`, ns, rels)
	fmt.Fprintf(&links, `<Relationships xmlns="%s"><Relationship Id="styles" Type="%s/styles" Target="styles.xml"/>`, packageRels, rels)
	types.WriteString(`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/><Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/>`)
	for i, name := range b.names {
		n := i + 1
		fmt.Fprintf(&book, `<sheet name="%s" sheetId="%d" r:id="s%d"/>`, name, n, n)
		fmt.Fprintf(&links, `<Relationship Id="s%d" Type="%s/worksheet" Target="worksheets/sheet%d.xml"/>`, n, rels, n)
		fmt.Fprintf(&types, `<Override PartName="/xl/worksheets/sheet%d.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>`, n)
	}
	for _, file := range [][2]string{
		{"xl/workbook.xml", book.String() + "</sheets></workbook>"},
		{"xl/_rels/workbook.xml.rels", links.String() + "</Relationships>"},
		{"xl/styles.xml", styles()},
		{"[Content_Types].xml", types.String() + "</Types>"},
	} {
		if e := b.write(file[0], file[1]); e != nil {
			return e
		}
	}
	return b.archive.Close()
}
func styles() string {
	var s strings.Builder
	s.WriteString(`<styleSheet xmlns="` + ns + `"><numFmts count="19">`)
	for i := 0; i <= 18; i++ {
		pattern := "#,##0"
		if i > 0 {
			pattern += "." + strings.Repeat("0", i)
		}
		fmt.Fprintf(&s, `<numFmt numFmtId="%d" formatCode="%s;[Red]-%s;%s"/>`, 164+i, pattern, pattern, pattern)
	}
	s.WriteString(`</numFmts><fonts count="2"><font><sz val="11"/><color rgb="FF172A42"/><name val="Calibri"/></font><font><b/><sz val="11"/><color rgb="FFFFFFFF"/><name val="Calibri"/></font></fonts><fills count="4"><fill><patternFill patternType="none"/></fill><fill><patternFill patternType="gray125"/></fill><fill><patternFill patternType="solid"><fgColor rgb="FF163451"/></patternFill></fill><fill><patternFill patternType="solid"><fgColor rgb="FFF1F6FA"/></patternFill></fill></fills><borders count="1"><border><left/><right/><top/><bottom/><diagonal/></border></borders><cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs><cellXfs count="42"><xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0"/><xf numFmtId="0" fontId="1" fillId="2" borderId="0" xfId="0" applyAlignment="1" applyFill="1" applyFont="1"><alignment vertical="center" horizontal="left" indent="1"/></xf>`)
	for _, fill := range []int{0, 3} {
		for i := -1; i <= 18; i++ {
			style, align := 0, "left"
			if i >= 0 {
				style, align = 164+i, "right"
			}
			fmt.Fprintf(&s, `<xf numFmtId="%d" fontId="0" fillId="%d" borderId="0" xfId="0" applyAlignment="1" applyNumberFormat="1" applyFill="1"><alignment vertical="center" horizontal="%s" indent="1"/></xf>`, style, fill, align)
		}
	}
	s.WriteString(`</cellXfs><cellStyles count="1"><cellStyle name="Normal" xfId="0" builtinId="0"/></cellStyles></styleSheet>`)
	return s.String()
}
