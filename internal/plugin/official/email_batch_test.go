package official

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/emersion/go-imap"
)

type batchMail struct {
	uid     uint32
	subject string
}

type batchIMAP struct {
	mu       sync.Mutex
	mails    []batchMail
	validity uint32
	reverse  bool
	fail     bool
}

func startBatchIMAP(t *testing.T, s *batchIMAP) map[string]any {
	t.Helper()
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
					tag, rest, ok := strings.Cut(sc.Text(), " ")
					if !ok {
						continue
					}
					cmd := strings.ToUpper(rest)
					switch {
					case strings.HasPrefix(cmd, "CAPABILITY"):
						fmt.Fprintf(c, "* CAPABILITY IMAP4rev1\r\n%s OK done\r\n", tag)
					case strings.HasPrefix(cmd, "EXAMINE"), strings.HasPrefix(cmd, "SELECT"):
						s.mu.Lock()
						var last uint32
						for _, m := range s.mails {
							last = max(last, m.uid)
						}
						fmt.Fprintf(c, "* %d EXISTS\r\n* OK [UIDVALIDITY %d] valid\r\n* OK [UIDNEXT %d] next\r\n%s OK [READ-ONLY] done\r\n", len(s.mails), s.validity, last+1, tag)
						s.mu.Unlock()
					case strings.HasPrefix(cmd, "UID FETCH"):
						fields := strings.Fields(rest)
						set, err := imap.ParseSeqSet(fields[2])
						if err != nil {
							fmt.Fprintf(c, "%s BAD invalid set\r\n", tag)
							continue
						}
						s.mu.Lock()
						mails := append([]batchMail(nil), s.mails...)
						sort.Slice(mails, func(i, j int) bool { return mails[i].uid < mails[j].uid })
						reverse, fail := s.reverse, s.fail
						s.mu.Unlock()
						indices := make([]int, len(mails))
						for i := range indices {
							indices[i] = i
							if reverse {
								indices[i] = len(mails) - 1 - i
							}
						}
						for _, i := range indices {
							m := mails[i]
							include := set.Contains(m.uid)
							if !include && set.Dynamic() && i == len(mails)-1 {
								start := set.Set[len(set.Set)-1].Start
								include = start > m.uid
							}
							if !include {
								continue
							}
							body := "message content"
							fmt.Fprintf(c, "* %d FETCH (UID %d ENVELOPE (NIL %s ((NIL NIL \"sender\" \"example.com\")) NIL NIL NIL NIL NIL NIL NIL) BODY[TEXT]<0> {%d}\r\n%s)\r\n", i+1, m.uid, strconv.Quote(m.subject), len(body), body)
						}
						if fail {
							fmt.Fprintf(c, "%s NO fetch failed\r\n", tag)
						} else {
							fmt.Fprintf(c, "%s OK done\r\n", tag)
						}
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
	return map[string]any{
		"imap_host": "127.0.0.1", "imap_port": float64(p),
		"imap_username": "user", "imap_password": "test-password",
		"subject_contains": "match",
	}
}

func batchUIDs(items []Item) []uint32 {
	var out []uint32
	for _, it := range items {
		out = append(out, it["uid"].(uint32))
	}
	return out
}

func TestPollIMAPDefersExcessMail(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		t.Run(fmt.Sprintf("reverse=%v", reverse), func(t *testing.T) {
			s := &batchIMAP{validity: 7, reverse: reverse, mails: []batchMail{{uid: 1, subject: "match old"}}}
			var want []uint32
			for i := uint32(1); i <= 45; i++ {
				uid := i * 3
				s.mails = append(s.mails, batchMail{uid: uid - 1, subject: "ignore"})
				s.mails = append(s.mails, batchMail{uid: uid, subject: "match"})
				want = append(want, uid)
			}
			s.mails = append(s.mails, batchMail{uid: 136, subject: "ignore trailing"})
			cfg := startBatchIMAP(t, s)
			dir := t.TempDir()
			st := loadState(dir, "mail")
			st.Seeded, st.UID, st.UIDValidity = true, 1, 7
			st.save()

			var got []uint32
			for poll := 0; poll < 4; poll++ {
				// Reload persisted state to simulate a plugin restart between polls.
				st = loadState(dir, "mail")
				items, err := pollIMAP(context.Background(), cfg, st, false)
				if err != nil {
					t.Fatal(err)
				}
				st.save()
				uids := batchUIDs(items)
				got = append(got, uids...)
				t.Logf("poll %d: %d triggered, UID %d", poll+1, len(items), st.UID)
				expected := []int{20, 20, 5, 0}[poll]
				if len(items) != expected {
					t.Errorf("poll %d triggered %d emails, want %d", poll+1, len(items), expected)
				}
				if poll < 2 && st.UID != want[(poll+1)*20-1] {
					t.Errorf("poll %d UID = %d, want %d", poll+1, st.UID, want[(poll+1)*20-1])
				}
				if poll == 0 {
					// Simulate a failed fetch: the persisted cursor must stay unchanged.
					before := st.UID
					s.mu.Lock()
					s.fail = true
					s.mu.Unlock()
					failedItems, err := pollIMAP(context.Background(), cfg, st, false)
					if err == nil || len(failedItems) != 0 || st.UID != before {
						t.Errorf("failed fetch: items %v, err %v, UID %d, want UID %d", failedItems, err, st.UID, before)
					}
					s.mu.Lock()
					s.fail = false
					s.mu.Unlock()
				}
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("triggered UIDs = %v, want %v", got, want)
			}
			if st.UID != 136 {
				t.Errorf("final UID = %d, want 136", st.UID)
			}

			s.mu.Lock()
			s.validity = 8
			s.mu.Unlock()
			items, err := pollIMAP(context.Background(), cfg, st, false)
			if err != nil || len(items) != 0 || st.UIDValidity != 8 || st.UID != 136 {
				t.Errorf("UID validity change: items %v, err %v, state %+v", items, err, st)
			}
		})
	}
}

func TestPollIMAPExactBatchAndPreview(t *testing.T) {
	s := &batchIMAP{validity: 7}
	for i := uint32(1); i <= 20; i++ {
		s.mails = append(s.mails, batchMail{uid: i, subject: "match"})
	}
	s.mails = append(s.mails, batchMail{uid: 21, subject: "ignore"})
	cfg := startBatchIMAP(t, s)
	st := &State{Seeded: true, UIDValidity: 7}
	items, err := pollIMAP(context.Background(), cfg, st, false)
	if err != nil || len(items) != 20 || st.UID != 21 {
		t.Fatalf("exact batch: %d items, err %v, UID %d", len(items), err, st.UID)
	}

	s.mu.Lock()
	for i := uint32(22); i <= 45; i++ {
		s.mails = append(s.mails, batchMail{uid: i, subject: "match"})
	}
	s.mu.Unlock()
	preview := &State{preview: true, UIDValidity: 7, UID: 1}
	items, err = pollIMAP(context.Background(), cfg, preview, false)
	// The existing preview window excludes its lower boundary.
	if err != nil || len(items) != 19 {
		t.Errorf("preview: %d items, err %v", len(items), err)
	}
	delete(cfg, "subject_contains")
	st = &State{Seeded: true, UIDValidity: 7}
	var got []uint32
	for poll := 0; poll < 3; poll++ {
		items, err := pollIMAP(context.Background(), cfg, st, false)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, batchUIDs(items)...)
	}
	if len(got) != 45 {
		t.Fatalf("unfiltered polls triggered %d emails, want 45", len(got))
	}
	for i, uid := range got {
		if uid != uint32(i+1) {
			t.Fatalf("unfiltered UID %d at index %d", uid, i)
		}
	}
}
