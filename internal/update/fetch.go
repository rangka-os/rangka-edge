package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var errTooLarge = errors.New("update: too large")

// maxManifest bounds a manifest file.
const maxManifest = 1 << 20

// Fetcher gets manifests and binaries over https (http only on loopback, for tests and a local mirror) or from
// files (a USB stick at an outlet without internet: file:///media/usb/manifest.json or a plain path).
type Fetcher struct {
	Client *http.Client
}

func (f Fetcher) client() *http.Client {
	if f.Client != nil {
		return f.Client
	}
	return &http.Client{Timeout: 10 * time.Minute}
}

// checkURL allows https, http on loopback, file: and plain paths.
func checkURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("update: %q is not a URL", raw)
	}
	switch u.Scheme {
	case "https", "file", "":
		return u, nil
	case "http":
		h := u.Hostname()
		if ip := net.ParseIP(h); h == "localhost" || ip != nil && ip.IsLoopback() {
			return u, nil
		}
		return nil, fmt.Errorf("update: %s: http only on localhost; use https", raw)
	}
	if len(u.Scheme) == 1 { // a Windows path C:\...
		return &url.URL{Path: raw}, nil
	}
	return nil, fmt.Errorf("update: %s: scheme %q (https or file)", raw, u.Scheme)
}

func (f Fetcher) open(ctx context.Context, raw string, limit int64) (io.ReadCloser, error) {
	u, err := checkURL(raw)
	if err != nil {
		return nil, err
	}
	if u.Scheme == "" || u.Scheme == "file" {
		p := u.Path
		if u.Scheme == "" {
			p = raw
		}
		fh, err := os.Open(filepath.FromSlash(p))
		if err != nil {
			return nil, err
		}
		return fh, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "rangka-edge-update")
	resp, err := f.client().Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("update: %s answered %d", u.Redacted(), resp.StatusCode)
	}
	if resp.ContentLength > limit {
		resp.Body.Close()
		return nil, fmt.Errorf("%w: %s is larger than %d bytes", errTooLarge, u.Redacted(), limit)
	}
	return resp.Body, nil
}

// Manifest reads a manifest file (still unverified).
func (f Fetcher) Manifest(ctx context.Context, raw string) ([]byte, error) {
	rc, err := f.open(ctx, raw, maxManifest)
	if errors.Is(err, errTooLarge) {
		return nil, errors.New("update: manifest larger than 1 MB")
	}
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	b, err := io.ReadAll(io.LimitReader(rc, maxManifest+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxManifest {
		return nil, errors.New("update: manifest larger than 1 MB")
	}
	return b, nil
}

// Resolve makes an artifact URL absolute against the manifest's location.
func Resolve(manifestURL, artifact string) (string, error) {
	a, err := url.Parse(artifact)
	if err != nil {
		return "", fmt.Errorf("update: artifact url %q", artifact)
	}
	if a.Scheme != "" && len(a.Scheme) > 1 {
		return artifact, nil
	}
	m, err := checkURL(manifestURL)
	if err != nil {
		return "", err
	}
	if m.Scheme == "" {
		return filepath.Join(filepath.Dir(manifestURL), filepath.FromSlash(artifact)), nil
	}
	return m.ResolveReference(a).String(), nil
}

// ErrTampered means the downloaded binary is not the one the signed manifest names.
var ErrTampered = errors.New("update: binary does not match the signed manifest")

// Download writes the artifact to dst (through dst.tmp, fsynced and renamed) only when its size and SHA-256 match;
// otherwise nothing is left at dst.
func (f Fetcher) Download(ctx context.Context, raw string, a Artifact, dst string) error {
	rc, err := f.open(ctx, raw, a.Size)
	if errors.Is(err, errTooLarge) {
		return fmt.Errorf("%w (%v)", ErrTampered, err)
	}
	if err != nil {
		return err
	}
	defer rc.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o700)
	if err != nil {
		return err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, h), io.LimitReader(rc, a.Size+1))
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	if n != a.Size || !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), a.SHA256) {
		os.Remove(tmp)
		return fmt.Errorf("%w (got %d bytes, sha256 %s; want %d bytes, %s)", ErrTampered, n, hex.EncodeToString(h.Sum(nil)), a.Size, a.SHA256)
	}
	return os.Rename(tmp, dst)
}
