package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	neturl "net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

// isHTTPS reports whether raw is an https:// address with a host, on port
// 443 (the port module.yaml declares for the downloads) or none.
func isHTTPS(raw string) bool {
	u, err := neturl.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil &&
		(u.Port() == "" || u.Port() == "443")
}

// redirectHosts are the hosts a model download may be redirected to: the
// built-in Obico model on www.obico.io is served from its GitHub release,
// through github.com and GitHub's release-asset storage. module.yaml declares
// each under egress. A redirect anywhere else is refused.
var redirectHosts = map[string]bool{
	"github.com":                           true,
	"release-assets.githubusercontent.com": true,
	"objects.githubusercontent.com":        true,
}

// maxDownload bounds one model file: the Obico model is about 200 MB.
const maxDownload = 1 << 30

// safeURL is raw without its userinfo and query, for a log line.
func safeURL(raw string) string {
	if raw == "" {
		return ""
	}
	u, err := neturl.Parse(raw)
	if err != nil {
		return "(an address that does not parse)"
	}
	return u.Scheme + "://" + u.Host + u.EscapedPath()
}

// bytesReader adapts a byte slice to io.Reader without copying.
func bytesReader(b []byte) io.Reader { return bytes.NewReader(b) }

// newGet opens a GET request whose body the caller must close. The whole
// download is bounded by a client timeout so a stalled host cannot hang the
// caller.
//
// Only https:// is fetched, and a redirect is followed only to another
// https:// address, so no model byte ever travels in clear.
func newGet(ctx context.Context, url string) (io.ReadCloser, error) {
	if !isHTTPS(url) {
		return nil, fmt.Errorf("failure-detector: refusing to download %s: only https:// on port 443 is allowed", safeURL(url))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	client := &http.Client{
		Timeout: 5 * time.Minute,
		// No proxy from the environment: the connection goes to the host
		// the manifest declares, not to one HTTPS_PROXY names.
		Transport: &http.Transport{Proxy: nil, TLSHandshakeTimeout: 30 * time.Second},
		CheckRedirect: func(next *http.Request, via []*http.Request) error {
			if !isHTTPS(next.URL.String()) || !redirectHosts[strings.ToLower(next.URL.Hostname())] {
				return fmt.Errorf("failure-detector: refusing a redirect to %s: only https:// on port 443 to a declared GitHub host", next.URL.Hostname())
			}
			if len(via) >= 3 {
				return fmt.Errorf("failure-detector: too many redirects")
			}
			return nil
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		// Go's error repeats the whole URL, query included: say only the
		// host and path.
		var ue *neturl.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, fmt.Errorf("failure-detector: download %s: %v", safeURL(url), err)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("failure-detector: download %s: HTTP %d", safeURL(url), resp.StatusCode)
	}
	return resp.Body, nil
}

// sha256Hex is a sha256 as configure keeps it: 64 lowercase hex digits.
var sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)

// normDigest is a configured sha256 as the module compares it: trimmed,
// lower case, without a "sha256:" prefix. One that is still not 64 hex
// digits is kept as it is and refused when the file is fetched, so the
// model error shows on the tab and the module still starts.
func normDigest(v string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	return strings.TrimPrefix(v, "sha256:")
}

// verifySHA256 checks a file against a hex digest. An empty want refuses the
// file: the digest is the only thing that fixes which bytes arrive.
func verifySHA256(path, want string) error {
	if want == "" {
		return fmt.Errorf("failure-detector: model_sha256 is not set; refusing to load %s", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	got := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(got, want) {
		return fmt.Errorf("failure-detector: %s: sha256 %s does not match the configured %s", path, got, want)
	}
	return nil
}
