package official

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"mime"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"golang.org/x/net/html/charset"
)

func encodedCharset(t *testing.T, label, s string) []byte {
	t.Helper()
	e, _ := charset.Lookup(label)
	if e == nil {
		t.Fatalf("unknown charset %s", label)
	}
	b, err := e.NewEncoder().Bytes([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func b64mail(b []byte) string {
	return base64.StdEncoding.EncodeToString(b)
}

func TestDecodedMailBody(t *testing.T) {
	gbk := encodedCharset(t, "gbk", "紧急：服务器需要检查")
	full := strings.Repeat("紧急处理邮件内容", 300)
	long := b64mail([]byte(full))
	multipartBody := strings.Join([]string{
		"--outer",
		"Content-Type: text/plain; charset=UTF-8; name=\"notes.txt\"",
		"Content-Disposition: attachment; filename=\"notes.txt\"",
		"Content-Transfer-Encoding: base64",
		"",
		b64mail([]byte("attachment secret")),
		"--outer",
		"Content-Type: multipart/alternative; boundary=\"inner\"",
		"",
		"--inner",
		"Content-Type: text/html; charset=utf-8",
		"Content-Transfer-Encoding: quoted-printable",
		"",
		"<p>HTML version</p>",
		"--inner",
		"Content-Type: text/plain; charset=utf-8",
		"Content-Transfer-Encoding: base64",
		"",
		b64mail([]byte("正文内容 urgent")),
		"--inner--",
		"--outer--",
		"",
	}, "\r\n")

	tests := []struct {
		name, headers, body, want string
	}{
		{"legacy", "", "plain old message", "plain old message"},
		{"plain", "Content-Type: text/plain; charset=utf-8\r\n\r\n", "plain message", "plain message"},
		{"base64", "Content-Type: text/plain;\r\n charset=UTF-8\r\nContent-Transfer-Encoding: BASE64\r\n\r\n", b64mail([]byte("紧急退款申请")), "紧急退款申请"},
		{"quoted printable", "Content-Type: text/plain; charset=utf-8\nContent-Transfer-Encoding: quoted-printable\n\n", "=E7=B4=A7=E6=80=A5 urgent=\r\nmessage", "紧急 urgentmessage"},
		{"gbk", "Content-Type: text/plain; charset=gbk\r\nContent-Transfer-Encoding: base64\r\n\r\n", b64mail(gbk), "紧急：服务器需要检查"},
		{"html", "Content-Type: text/html; charset=utf-8\r\n\r\n", "<html><head><title>hidden</title><style>.x{color:red}</style></head><body><p>Refund &amp; return</p><script>hidden()</script></body></html>", "Refund & return"},
		{"multipart", "Content-Type: multipart/mixed; boundary=outer\r\n\r\n", multipartBody, "正文内容 urgent"},
		{"attachment only", "Content-Type: application/octet-stream\r\nContent-Transfer-Encoding: base64\r\n\r\n", "AAECAw==", ""},
		{"unknown charset", "Content-Type: text/plain; charset=x-unknown\r\nContent-Transfer-Encoding: base64\r\n\r\n", b64mail([]byte("readable")), "readable"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := decodedMailBody([]byte(tc.headers), []byte(tc.body)); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}

	for cut := 3992; cut < 4000; cut++ {
		got := decodedMailBody([]byte("Content-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: base64\r\n\r\n"), []byte(long[:cut]))
		if got == "" || !strings.HasPrefix(full, got) || strings.ContainsRune(got, '\uFFFD') {
			t.Fatalf("cut %d: unexpected decoded text %q", cut, got)
		}
	}
	qp := decodedMailBody([]byte("Content-Transfer-Encoding: quoted-printable\r\n\r\n"), []byte("urgent =E7=B4"))
	if qp != "urgent" {
		t.Errorf("truncated quoted-printable: %q", qp)
	}
	cut := strings.Index(multipartBody, "--inner--")
	got := decodedMailBody([]byte("Content-Type: multipart/mixed; boundary=outer\r\n\r\n"), []byte(multipartBody[:cut-5]))
	if got == "" || !strings.HasPrefix("正文内容 urgent", got) {
		t.Errorf("truncated multipart: %q", got)
	}
}

type fakeMail struct {
	uid                    int
	subject, headers, body string
}

func TestPollIMAPDecodesMail(t *testing.T) {
	gbkWord := func(s string) string {
		return "=?GBK?B?" + b64mail(encodedCharset(t, "gbk", s)) + "?="
	}
	mails := []fakeMail{
		{
			uid: 2, subject: mime.BEncoding.Encode("UTF-8", "通知"),
			headers: "Content-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: base64\r\n\r\n",
			body:    b64mail([]byte("请处理紧急退款")),
		},
		{
			uid: 3, subject: gbkWord("紧急退款通知"),
			headers: "Content-Type: text/plain; charset=gbk\r\nContent-Transfer-Encoding: base64\r\n\r\n",
			body:    b64mail(encodedCharset(t, "gbk", "中文正文")),
		},
		{
			uid: 4, subject: "Other",
			headers: "Content-Type: text/plain; charset=utf-8\r\n\r\n",
			body:    "nothing matching here",
		},
	}
	sender := gbkWord("客服")

	certServer := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	cert := certServer.TLS.Certificates[0]
	pool := x509.NewCertPool()
	pool.AddCert(certServer.Certificate())
	certServer.Close()

	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatal(err)
	}
	oldTLS := TLSConfig
	TLSConfig = func(string) *tls.Config {
		return &tls.Config{RootCAs: pool, ServerName: "127.0.0.1", MinVersion: tls.VersionTLS12}
	}
	var mu sync.Mutex
	var fetches []string
	var conns []net.Conn
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, c)
			mu.Unlock()
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer c.Close()
				fmt.Fprint(c, "* OK [CAPABILITY IMAP4rev1] test server ready\r\n")
				sc := bufio.NewScanner(c)
				for sc.Scan() {
					line := sc.Text()
					parts := strings.SplitN(line, " ", 2)
					if len(parts) != 2 {
						continue
					}
					tag, cmd := parts[0], strings.ToUpper(parts[1])
					literal := func(s string) string { return fmt.Sprintf("{%d}\r\n%s", len(s), s) }
					switch {
					case strings.HasPrefix(cmd, "CAPABILITY"):
						fmt.Fprintf(c, "* CAPABILITY IMAP4rev1\r\n%s OK done\r\n", tag)
					case strings.HasPrefix(cmd, "EXAMINE"), strings.HasPrefix(cmd, "SELECT"):
						fmt.Fprintf(c, "* 4 EXISTS\r\n* OK [UIDVALIDITY 7] valid\r\n* OK [UIDNEXT 5] next\r\n%s OK [READ-ONLY] done\r\n", tag)
					case strings.HasPrefix(cmd, "UID FETCH"):
						mu.Lock()
						fetches = append(fetches, line)
						mu.Unlock()
						for i, m := range mails {
							env := "(" + "NIL " + strconv.Quote(m.subject) + " ((" + strconv.Quote(sender) + " NIL \"sender\" \"example.com\")) NIL NIL NIL NIL NIL NIL NIL)"
							out := fmt.Sprintf("* %d FETCH (UID %d ENVELOPE %s BODY[TEXT]<0> %s", i+2, m.uid, env, literal(m.body))
							if strings.Contains(cmd, "HEADER.FIELDS") {
								out += " BODY[HEADER.FIELDS (CONTENT-TYPE CONTENT-TRANSFER-ENCODING CONTENT-DISPOSITION)]<0> " + literal(m.headers)
							}
							fmt.Fprint(c, out+")\r\n")
						}
						fmt.Fprintf(c, "%s OK done\r\n", tag)
					case strings.HasPrefix(cmd, "LOGOUT"):
						fmt.Fprintf(c, "* BYE\r\n%s OK done\r\n", tag)
						return
					default:
						fmt.Fprintf(c, "%s OK done\r\n", tag)
					}
				}
			}()
		}
	}()
	t.Cleanup(func() {
		ln.Close()
		mu.Lock()
		for _, c := range conns {
			c.Close()
		}
		mu.Unlock()
		wg.Wait()
		TLSConfig = oldTLS
	})

	_, port, _ := net.SplitHostPort(ln.Addr().String())
	p, _ := strconv.Atoi(port)
	cfg := map[string]any{
		"imap_host": "127.0.0.1", "imap_port": float64(p),
		"imap_username": "user", "imap_password": "test-password",
		"keyword": "紧急退款",
	}
	st := &State{Seeded: true, UID: 1, UIDValidity: 7}
	items, err := pollIMAP(context.Background(), cfg, st, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("got %d matching emails, want 2: %#v", len(items), items)
	}
	if items[0]["snippet"] != "请处理紧急退款" || items[1]["snippet"] != "中文正文" {
		t.Errorf("unexpected snippets: %#v", items)
	}
	if items[1]["subject"] != "紧急退款通知" || items[1]["from"] != "客服 <sender@example.com>" {
		t.Errorf("unexpected headers: %#v", items[1])
	}
	if st.UID != 4 {
		t.Errorf("UID = %d, want 4", st.UID)
	}
	preview := &State{preview: true}
	if items, err := pollIMAP(context.Background(), cfg, preview, false); err != nil || len(items) != 2 {
		t.Errorf("preview: %#v, %v", items, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(fetches) != 2 {
		t.Fatalf("fetch commands: %v", fetches)
	}
	for _, f := range fetches {
		if !strings.Contains(strings.ToUpper(f), "BODY.PEEK[TEXT]") || !strings.Contains(strings.ToUpper(f), "BODY.PEEK[HEADER.FIELDS") {
			t.Errorf("fetch must not mark mail as read: %s", f)
		}
	}
}
