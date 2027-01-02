package official

import (
	"bytes"
	"encoding/base64"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"net/textproto"
	"strings"

	"github.com/emersion/go-imap"
	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
)

func init() {
	// The IMAP library decodes UTF-8 and US-ASCII headers itself; enable the
	// other common charsets (GBK, Big5, ISO-2022-JP, ...) for subjects and names.
	imap.CharsetReader = func(label string, input io.Reader) (io.Reader, error) {
		return charset.NewReaderLabel(label, input)
	}
}

type mailHeaders interface {
	Get(string) string
}

// decodedMailBody extracts readable text from the beginning of an IMAP message.
// The body may be truncated, so partial transfer encodings and MIME parts are
// decoded as far as the available bytes allow.
func decodedMailBody(headers, body []byte) string {
	if len(bytes.TrimSpace(headers)) == 0 {
		return string(body)
	}
	h := strings.ReplaceAll(string(headers), "\r\n", "\n")
	h = strings.TrimRight(h, "\r\n")
	msg, err := mail.ReadMessage(strings.NewReader(h + "\n\n"))
	if err != nil {
		// A header may have been cut off in the middle of a field. Keep the
		// complete fields before it.
		if i := strings.LastIndexByte(h, '\n'); i >= 0 {
			msg, err = mail.ReadMessage(strings.NewReader(h[:i+1] + "\n"))
		}
		if err != nil {
			return string(body)
		}
	}
	var plain, rich strings.Builder
	recognized := collectMailText(msg.Header, body, "text/plain", &plain, &rich, 0)
	if !recognized && plain.Len() == 0 && rich.Len() == 0 {
		return string(body)
	}
	if s := strings.TrimSpace(plain.String()); s != "" {
		return s
	}
	return strings.TrimSpace(rich.String())
}

func collectMailText(h mailHeaders, body []byte, defaultType string, plain, rich *strings.Builder, depth int) bool {
	if depth > 16 {
		return true
	}
	disposition, dispParams, _ := mime.ParseMediaType(h.Get("Content-Disposition"))
	if depth > 0 && strings.EqualFold(disposition, "attachment") {
		return true
	}
	contentType := h.Get("Content-Type")
	mediaType := defaultType
	params := map[string]string{}
	if strings.TrimSpace(contentType) != "" {
		mt, p, err := mime.ParseMediaType(contentType)
		if err != nil && mt == "" {
			return false
		}
		mediaType = mt
		if p != nil {
			params = p
		}
	}
	if strings.HasPrefix(mediaType, "multipart/") {
		boundary := params["boundary"]
		if boundary == "" {
			return false
		}
		childDefault := "text/plain"
		if mediaType == "multipart/digest" {
			childDefault = "message/rfc822"
		}
		mr := multipart.NewReader(bytes.NewReader(body), boundary)
		for {
			part, err := mr.NextRawPart()
			if err != nil {
				break
			}
			data, _ := io.ReadAll(part)
			collectMailText(textproto.MIMEHeader(part.Header), data, childDefault, plain, rich, depth+1)
		}
		return true
	}

	if mediaType != "text/plain" && mediaType != "text/html" {
		return true // binary content and attached messages are not body text
	}
	// Text files attached to the message are not the message body.
	if depth > 0 && (params["name"] != "" || dispParams["filename"] != "") {
		return true
	}

	encoding := strings.ToLower(strings.TrimSpace(h.Get("Content-Transfer-Encoding")))
	data := body
	switch encoding {
	case "base64":
		data = decodeMailBase64(body)
	case "quoted-printable":
		data, _ = io.ReadAll(quotedprintable.NewReader(bytes.NewReader(trimPartialQP(body))))
	}
	text := mailUTF8(data, params["charset"])
	if mediaType == "text/html" {
		text = mailHTMLText(text)
		if strings.TrimSpace(text) != "" {
			rich.WriteString(text)
			rich.WriteByte('\n')
		}
	} else if strings.TrimSpace(text) != "" {
		plain.WriteString(text)
		plain.WriteByte('\n')
	}
	return true
}

func decodeMailBase64(b []byte) []byte {
	clean := make([]byte, 0, len(b))
	for _, c := range b {
		if c == '=' {
			break
		}
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '+', c == '/':
			clean = append(clean, c)
		}
	}
	if len(clean)%4 == 1 {
		clean = clean[:len(clean)-1]
	}
	out := make([]byte, base64.RawStdEncoding.DecodedLen(len(clean)))
	n, _ := base64.RawStdEncoding.Decode(out, clean)
	return out[:n]
}

// trimPartialQP drops an escape cut off by the partial IMAP fetch.
func trimPartialQP(b []byte) []byte {
	n := len(b)
	if n > 0 && b[n-1] == '=' {
		return b[:n-1]
	}
	if n > 1 && b[n-2] == '=' {
		return b[:n-2]
	}
	return b
}

func mailUTF8(b []byte, label string) string {
	label = strings.ToLower(strings.TrimSpace(label))
	switch label {
	case "", "utf-8", "utf8", "us-ascii", "ascii":
		return strings.ToValidUTF8(string(b), "")
	}
	r, err := charset.NewReaderLabel(label, bytes.NewReader(b))
	if err != nil {
		return strings.ToValidUTF8(string(b), "")
	}
	out, _ := io.ReadAll(r)
	return strings.ToValidUTF8(string(out), "")
}

func mailHTMLText(s string) string {
	z := html.NewTokenizer(strings.NewReader(s))
	var out strings.Builder
	hidden := ""
	for {
		switch z.Next() {
		case html.ErrorToken:
			return strings.Join(strings.Fields(out.String()), " ")
		case html.StartTagToken, html.SelfClosingTagToken:
			name, _ := z.TagName()
			tag := string(name)
			if tag == "body" && (hidden == "head" || hidden == "") {
				hidden = ""
			}
			if hidden == "" && (tag == "script" || tag == "style" || tag == "head" || tag == "title") {
				hidden = tag
			}
			out.WriteByte(' ')
		case html.EndTagToken:
			name, _ := z.TagName()
			tag := string(name)
			if hidden == tag {
				hidden = ""
			}
			out.WriteByte(' ')
		case html.TextToken:
			if hidden == "" {
				out.Write(z.Text())
			}
		}
	}
}
