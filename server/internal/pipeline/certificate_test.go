package pipeline

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/LNA-DEV/ytdlp-nfo-server/internal/testutil"
	"github.com/LNA-DEV/ytdlp-nfo-server/internal/ytdlp"
)

var expiredCls = ytdlp.ClassifyMessage("ERROR: unable to download video data: [SSL: CERTIFICATE_VERIFY_FAILED] certificate verify failed: certificate has expired (_ssl.c:1087)")

// The server that redirects is fine; the one it leads to has the expired
// certificate and is named.
func TestNameExpired(t *testing.T) {
	expired := time.Date(2026, 1, 2, 3, 4, 0, 0, time.UTC)
	media := testutil.TLSServer(t, expired, http.NotFoundHandler())
	_, port, _ := strings.Cut(strings.TrimPrefix(media.URL, "https://"), ":")
	var got http.Header
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		http.Redirect(w, r, "https://localhost:"+port+"/video.mp4", http.StatusFound)
	}))
	defer page.Close()

	headers := map[string]string{"User-Agent": "UA", "Referer": "https://example.com/", "Cookie": "secret=1"}
	c := nameExpired(t.Context(), expiredCls, "", headers, "not a url", page.URL+"/get/1")
	if c.Reason != "the TLS certificate of localhost expired on 2026-01-02 03:04 UTC" ||
		c.Hint != ytdlp.HintCertificateExpired || c.Class != ytdlp.ClassTransient || c.Norm != expiredCls.Norm {
		t.Fatalf("got %+v", c)
	}
	if got.Get("User-Agent") != "UA" || got.Get("Referer") == "" || got.Get("Cookie") != "" {
		t.Fatalf("headers %v", got)
	}

	// Nothing to add: an unexpired certificate, a server that answers, no
	// server at all.
	valid := testutil.TLSServer(t, time.Now().Add(time.Hour), http.NotFoundHandler())
	plain := httptest.NewServer(http.NotFoundHandler())
	plainURL := plain.URL
	for _, u := range []string{valid.URL, plainURL} {
		if c := nameExpired(t.Context(), expiredCls, "", nil, u); c != expiredCls {
			t.Errorf("%s: got %+v", u, c)
		}
	}
	plain.Close()
	if c := nameExpired(t.Context(), expiredCls, "", nil, plainURL); c != expiredCls {
		t.Errorf("no server: got %+v", c)
	}
}

// The lookup goes through yt-dlp's proxy, and only after this error.
func TestNameExpiredProxy(t *testing.T) {
	var asked []string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.Host)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer proxy.Close()
	if c := nameExpired(t.Context(), expiredCls, proxy.URL, nil, "https://media.example/v.mp4"); c != expiredCls {
		t.Fatalf("got %+v", c)
	}
	if len(asked) != 1 || asked[0] != "media.example:443" {
		t.Fatalf("proxy saw %v", asked)
	}
	other := ytdlp.ClassifyMessage("ERROR: Connection reset by peer")
	if c := nameExpired(t.Context(), other, proxy.URL, nil, "https://media.example/v.mp4"); c != other || len(asked) != 1 {
		t.Fatalf("got %+v, proxy saw %v", c, asked)
	}
}

func TestMediaURLs(t *testing.T) {
	f := func(id, u string) map[string]any { return map[string]any{"format_id": id, "url": u} }
	meta := &ytdlp.Meta{Formats: []map[string]any{f("a", "u1"), f("360p", "u2"), f("720p", "u3"), f("720p-2", "u3"), f("x", "u4"), {"format_id": "none"}}}
	for line, want := range map[string][]string{
		"[info] 123: Downloading 1 format(s): 360p+a": {"u2", "u1"},
		"[info] 123: Downloading 1 format(s): gone":   {"u4", "u3", "u2"},
		"[download] Destination: x":                   {"u4", "u3", "u2"},
	} {
		if got := mediaURLs(meta, chosenFormats(line)); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %v, want %v", line, got, want)
		}
	}
	if got := mediaURLs(&ytdlp.Meta{Raw: map[string]any{"url": "u"}}, nil); !reflect.DeepEqual(got, []string{"u"}) {
		t.Errorf("single format: got %v", got)
	}
}
