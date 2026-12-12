package pipeline

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/LNA-DEV/ytdlp-nfo-server/internal/ytdlp"
)

// yt-dlp says that a certificate has expired, but neither whose nor when:
// a media URL often redirects to a server the log never names. After such a
// failure the same URL is requested once more, only to name both in the
// error. It changes nothing about the retries.

// maxCertificateURLs limits the requests after one failed call.
const maxCertificateURLs = 3

var chosenFormatsRe = regexp.MustCompile(`^\[info\] .*: Downloading \d+ format\(s\): (.+)$`)

// chosenFormats returns the format ids yt-dlp reports before a download.
func chosenFormats(line string) []string {
	m := chosenFormatsRe.FindStringSubmatch(line)
	if m == nil {
		return nil
	}
	return strings.FieldsFunc(m[1], func(r rune) bool { return r == '+' || r == ',' || r == ' ' })
}

// mediaURLs returns the URLs of the chosen formats, or of the best ones
// (yt-dlp lists them last) if none is known.
func mediaURLs(meta *ytdlp.Meta, chosen []string) []string {
	var picked, all []string
	add := func(m map[string]any, known bool) {
		u, _ := m["url"].(string)
		if u == "" || slices.Contains(all, u) {
			return
		}
		all = append(all, u)
		if known {
			picked = append(picked, u)
		}
	}
	for _, f := range slices.Backward(meta.Formats) {
		id, _ := f["format_id"].(string)
		add(f, slices.Contains(chosen, id))
	}
	if len(all) == 0 {
		add(meta.Raw, false) // a video with a single, unlisted format
	}
	if len(picked) == 0 {
		picked = all
	}
	return picked[:min(len(picked), maxCertificateURLs)]
}

// nameExpired adds the server and the expiry date to an expired-certificate
// error, if one of the URLs still leads to that certificate.
func nameExpired(ctx context.Context, cls ytdlp.Classification, proxy string, headers map[string]string, urls ...string) ytdlp.Classification {
	if !cls.CertificateExpired {
		return cls
	}
	for _, u := range urls {
		if host, at, ok := expiredCertificate(ctx, u, proxy, headers); ok {
			cls.Reason = fmt.Sprintf("the TLS certificate of %s expired on %s", host, at.UTC().Format("2006-01-02 15:04 MST"))
			break
		}
	}
	return cls
}

// expiredCertificate requests a URL, following redirects with certificates
// verified, and returns the host that answered with an expired certificate
// and the time it expired.
func expiredCertificate(ctx context.Context, raw, proxy string, headers map[string]string) (string, time.Time, bool) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return "", time.Time{}, false
	}
	for k, v := range headers {
		if !strings.EqualFold(k, "Cookie") && !strings.EqualFold(k, "Authorization") {
			req.Header.Set(k, v)
		}
	}
	req.Header.Set("Range", "bytes=0-0")
	// The way yt-dlp went: its --proxy, else the environment's.
	tr := &http.Transport{Proxy: http.ProxyFromEnvironment}
	if proxy != "" {
		u, err := url.Parse(proxy)
		if err != nil {
			return "", time.Time{}, false
		}
		tr.Proxy = http.ProxyURL(u)
	}
	defer tr.CloseIdleConnections()
	resp, err := (&http.Client{Transport: tr}).Do(req)
	if err == nil {
		resp.Body.Close()
		return "", time.Time{}, false
	}
	var ce *tls.CertificateVerificationError
	var ue *url.Error
	if !errors.As(err, &ce) || !errors.As(err, &ue) {
		return "", time.Time{}, false
	}
	u, err := url.Parse(ue.URL) // the request that failed, after redirects
	if err != nil {
		return "", time.Time{}, false
	}
	now := time.Now()
	for _, c := range ce.UnverifiedCertificates {
		if now.After(c.NotAfter) {
			return u.Hostname(), c.NotAfter, true
		}
	}
	return "", time.Time{}, false
}
