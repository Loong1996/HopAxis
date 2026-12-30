package control

import (
	"bytes"
	"database/sql"
	"encoding/base64"
	"errors"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

type ticketFile struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Size  int    `json:"size"`
	Reply int    `json:"reply"`
	Note  int    `json:"note,omitempty"`
}

func (m ticketMeta) fileIndex(admin bool) []ticketFile {
	if !admin || len(m.InternalFiles) == 0 {
		return m.Files
	}
	return slices.Concat(m.Files, m.InternalFiles)
}

func (m ticketMeta) attachmentUsage(out map[string]any) {
	total := 0
	for _, file := range m.fileIndex(true) {
		total += file.Size
	}
	out["file_bytes"] = total
	out["file_count"] = len(m.Files) + len(m.InternalFiles)
}

type ticketUpload struct {
	Name string     `json:"name"`
	Data ticketData `json:"data"`
}

// Accept only Base64 strings, never a JSON array of individual byte values.
type ticketData []byte

func (dst *ticketData) UnmarshalJSON(raw []byte) error {
	if len(raw) < 2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return errors.New("expected base64 data")
	}
	encoded := raw[1 : len(raw)-1]
	encoding := base64.StdEncoding.Strict()
	data := make([]byte, encoding.DecodedLen(len(encoded)))
	n, err := encoding.Decode(data, encoded)
	if err != nil {
		return err
	}
	*dst = data[:n]
	return nil
}

const ticketFileLimit = 2 << 20

func ticketAttach(tx *sql.Tx, c ticketCommand, p *ticketPolicy, m *ticketMeta, owner string, n int) error {
	limits := p.limits()
	internal := c.Action == "note"
	if !p.Enabled || internal && !limits.Notes {
		return problem(403, "工单附件未开启")
	}
	if len(c.Files) > 3 || len(m.Files)+len(m.InternalFiles)+len(c.Files) > limits.Count {
		return problem(413, "每次最多 3 个附件，请检查本工单剩余件数")
	}
	total, added := 0, 0
	for _, f := range m.fileIndex(true) {
		total += f.Size
	}
	for _, f := range c.Files {
		if len(f.Data) < 1 || len(f.Data) > ticketFileLimit {
			return problem(413, "单个附件须非空且不超过 2 MiB")
		}
		added += len(f.Data)
	}
	if added > 4<<20 || total+added > limits.Ticket<<20 {
		return problem(413, "每次附件合计最多 4 MiB，请检查本工单剩余容量")
	}
	quota := "ticket-bytes/v1/" + owner
	var used int
	if err := ticketLoad(tx, quota, &used); err != nil {
		return err
	}
	if used < 0 || p.Bytes < 0 || used > (limits.Account<<20)-added || p.Bytes > (limits.Site<<20)-added {
		return problem(413, "附件容量已满，请使用文字回复")
	}
	previousFiles := m.Files
	if internal {
		previousFiles = m.InternalFiles
	}
	for i, f := range c.Files {
		if !validTicketFile(f) {
			return problem(422, "文件名或格式不符合要求，请使用 PNG、JPEG、静态 WebP/GIF、普通 PDF 或 UTF-8 txt/log")
		}
		for _, previous := range c.Files[:i] {
			if strings.EqualFold(previous.Name, f.Name) || bytes.Equal(previous.Data, f.Data) {
				return problem(422, "本次附件名称或内容重复，请移除重复文件")
			}
		}
		for _, previous := range previousFiles {
			if previous.Size != len(f.Data) || !strings.EqualFold(previous.Name, f.Name) {
				continue
			}
			var data []byte
			if err := persist.Load(tx, "ticket-file/v1/"+c.ID+"/"+previous.ID, &data); err != nil {
				return err
			}
			if bytes.Equal(data, f.Data) {
				return problem(422, "此工单已有同名且内容相同的附件，请移除重复文件")
			}
		}
	}
	for _, f := range c.Files {
		id := identity.Random()
		if err := persist.Save(tx, "ticket-file/v1/"+c.ID+"/"+id, f.Data); err != nil {
			return err
		}
		file := ticketFile{ID: id, Name: f.Name, Size: len(f.Data), Reply: n}
		if internal {
			file.Reply = 0
			file.Note = len(m.Notes)
			m.InternalFiles = append(m.InternalFiles, file)
		} else {
			m.Files = append(m.Files, file)
		}
	}
	if err := persist.Save(tx, quota, used+added); err != nil {
		return err
	}
	p.Bytes += added
	return persist.Save(tx, "ticket-files/v1", p)
}

var ticketMarkup = regexp.MustCompile(`(?i)^(<(!doctype|svg|html|script|iframe|\?xml)\b|%PDF-)`)
var ticketReservedName = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[0-9]|lpt[0-9])$`)

func validTicketFile(f ticketUpload) bool {
	name, ext, ok := strings.Cut(f.Name, ".")
	if len(f.Data) == 0 || len(f.Data) > ticketFileLimit || !ok || len(f.Name) > 96 || name == "" || strings.TrimSpace(name) != name || ticketReservedName.MatchString(name) {
		return false
	}
	for _, r := range name {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune(" _-", r) {
			return false
		}
	}
	data := f.Data
	switch strings.ToLower(ext) {
	case "txt", "log":
		content := bytes.TrimSpace(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")))
		if !utf8.Valid(data) || !strings.HasPrefix(http.DetectContentType(content), "text/plain") || ticketMarkup.Match(content) {
			return false
		}
		for _, r := range string(data) {
			if unicode.IsControl(r) && !strings.ContainsRune("\n\r\t", r) {
				return false
			}
		}
		return true
	case "webp":
		return ticketWebP(data)
	case "gif":
		return ticketGIF(data)
	case "png", "jpg", "jpeg":
		config, decode := jpeg.DecodeConfig, jpeg.Decode
		if strings.EqualFold(ext, "png") {
			config, decode = png.DecodeConfig, png.Decode
		}
		cfg, err := config(bytes.NewReader(data))
		if err != nil || !ticketImageSize(cfg) {
			return false
		}
		if strings.EqualFold(ext, "png") {
			r := bytes.NewReader(data)
			_, err = decode(r)
			return err == nil && r.Len() == 0
		}
		// The JPEG decoder reads ahead. Supply the terminal marker in a
		// separate Read so a valid image followed by arbitrary data fails.
		if !bytes.HasSuffix(data, []byte{0xff, 0xd9}) || bytes.Count(data, []byte{0xff, 0xda}) > 32 {
			return false
		}
		tail := bytes.NewReader(data[len(data)-2:])
		_, err = decode(io.MultiReader(bytes.NewReader(data[:len(data)-2]), tail))
		return err == nil && tail.Len() == 0
	case "pdf":
		return validTicketPDF(data)
	}
	return false
}

// Accept a conservative PDF subset. Do not decompress or render PDF streams.
// Structural checks are not a malware scan. Always deliver opaque bytes.
var (
	ticketPDFHeader  = regexp.MustCompile(`^%PDF-(1\.[0-7]|2\.0)[\r\n]`)
	ticketPDFEnd     = regexp.MustCompile(`startxref[\r\n ]+([0-9]{1,7})[\r\n ]+%%EOF[\r\n\t ]*$`)
	ticketPDFIndex   = regexp.MustCompile(`^xref\s+[0-9]+\s+[0-9]+\s+[0-9]{10} [0-9]{5} [fn]\b`)
	ticketPDFTrailer = regexp.MustCompile(`(?s)trailer\s*<<.*>>\s*$`)
	ticketPDFRoot    = regexp.MustCompile(`/Root\s+[0-9]+\s+[0-9]+\s+R\b`)
	ticketPDFCatalog = regexp.MustCompile(`/Type\s*/Catalog\b`)
	ticketPDFBlocked = regexp.MustCompile(`(?i)/(JS|JavaScript|AA|OpenAction|Launch|EmbeddedFile[s]?|RichMedia|XFA|SubmitForm|ImportData|Encrypt|ObjStm)\b|/[A-Za-z0-9]*#[A-Fa-f0-9]{2}`)
)

func validTicketPDF(data []byte) bool {
	if !ticketPDFHeader.Match(data) || !ticketPDFCatalog.Match(data) || ticketPDFBlocked.Match(data) {
		return false
	}
	tail := ticketPDFEnd.FindSubmatchIndex(data)
	if tail == nil {
		return false
	}
	offset, err := strconv.Atoi(string(data[tail[2]:tail[3]]))
	if err != nil || offset <= 0 || offset >= tail[0] {
		return false
	}
	xref := data[offset:tail[0]]
	trailer := ticketPDFTrailer.Find(xref)
	return ticketPDFIndex.Match(xref) && ticketPDFRoot.Match(trailer) && bytes.Contains(data[:offset], []byte("endobj"))
}

func (f ticketFile) visible(p ticketPolicy, admin bool) bool {
	if f.Note != 0 {
		return p.Enabled && admin && p.limits().Notes && f.Note > 0 && f.Reply == 0
	}
	return p.Enabled && f.Reply > 0
}

func ticketDownload(tx *sql.Tx, c ticketCommand, p *ticketPolicy, m ticketMeta, actor string) (any, error) {
	if !p.Enabled {
		return nil, problem(403, "工单附件未开启")
	}
	for _, f := range m.fileIndex(actor == "admin") {
		if f.ID != c.FileID || !f.visible(*p, actor == "admin") {
			continue
		}
		var data []byte
		if err := persist.Load(tx, "ticket-file/v1/"+c.ID+"/"+f.ID, &data); err != nil {
			return nil, err
		}
		if len(data) != f.Size || len(data) == 0 || len(data) > ticketFileLimit {
			return nil, problem(409, "附件记录异常，暂停下载")
		}
		return ticketUpload{f.Name, data}, audit(tx, actor, "ticket_download", c.ID+"/"+f.ID)
	}
	return nil, problem(404, "未找到工单附件")
}
