package catalog

// images.go — signed image index and verified artifact downloads.
//
// images/index.toml lists every published PRP/MK image with kind, device,
// version, arch, file, sha256 and size. The client resolves the newest
// matching entry, downloads the file, verifies both its digest and its
// detached minisign signature, and caches the verified artifact.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
)

const maxImageSigBytes = 1 << 20

// ImageIndex is the parsed images/index.toml.
type ImageIndex struct {
	Schema int     `toml:"schema" json:"schema"`
	Images []Image `toml:"image" json:"images"`
}

// Image is one row in the image index.
type Image struct {
	Kind          string `toml:"kind" json:"kind"`
	Device        string `toml:"device" json:"device"`
	Version       string `toml:"version" json:"version"`
	Arch          string `toml:"arch" json:"arch"`
	File          string `toml:"file" json:"file"`
	SHA256        string `toml:"sha256" json:"sha256"`
	Size          int64  `toml:"size" json:"size"`
	Package       string `toml:"package" json:"package"`
	PackageSHA256 string `toml:"package_sha256" json:"packageSha256"`
}

// ParseImageIndex parses images/index.toml.
func ParseImageIndex(data []byte) (*ImageIndex, error) {
	var idx ImageIndex
	if err := toml.Unmarshal(data, &idx); err != nil {
		return nil, fmt.Errorf("parse images/index.toml: %w", err)
	}
	for i, img := range idx.Images {
		if img.Kind == "" || img.Device == "" || img.File == "" || img.SHA256 == "" {
			return nil, fmt.Errorf("images/index.toml: entry %d missing required fields", i)
		}
		if strings.Contains(img.File, "..") || filepath.IsAbs(img.File) {
			return nil, fmt.Errorf("images/index.toml: unsafe file path %q", img.File)
		}
	}
	return &idx, nil
}

// Resolve picks the newest image for (kind, device) compatible with arch.
func (idx *ImageIndex) Resolve(kind, device, arch string) (*Image, error) {
	if idx == nil {
		return nil, errors.New("image index not loaded")
	}
	var matches []Image
	for _, img := range idx.Images {
		if !strings.EqualFold(img.Kind, kind) || !strings.EqualFold(img.Device, device) {
			continue
		}
		if arch != "" && img.Arch != "" && !strings.EqualFold(img.Arch, arch) {
			continue
		}
		matches = append(matches, img)
	}
	if len(matches) == 0 {
		return nil, fmt.Errorf("no %s image for %s (arch %s)", kind, device, arch)
	}
	bestVersion := matches[0].Version
	for _, m := range matches[1:] {
		if compareVersions(m.Version, bestVersion) > 0 {
			bestVersion = m.Version
		}
	}
	var newest []Image
	for _, m := range matches {
		if m.Version == bestVersion {
			newest = append(newest, m)
		}
	}
	sort.SliceStable(newest, func(i, j int) bool {
		ri := strings.Contains(strings.ToLower(filepath.Base(newest[i].File)), "recovery")
		rj := strings.Contains(strings.ToLower(filepath.Base(newest[j].File)), "recovery")
		if ri != rj {
			return ri
		}
		return newest[i].File < newest[j].File
	})
	chosen := newest[0]
	return &chosen, nil
}

// compareVersions compares dotted/dashed version strings numerically.
func compareVersions(a, b string) int {
	as, bs := versionTokens(a), versionTokens(b)
	n := len(as)
	if len(bs) > n {
		n = len(bs)
	}
	for i := 0; i < n; i++ {
		var at, bt string
		if i < len(as) {
			at = as[i]
		}
		if i < len(bs) {
			bt = bs[i]
		}
		an, aerr := strconv.Atoi(at)
		bn, berr := strconv.Atoi(bt)
		switch {
		case aerr == nil && berr == nil:
			if an != bn {
				if an < bn {
					return -1
				}
				return 1
			}
		default:
			if at != bt {
				if at < bt {
					return -1
				}
				return 1
			}
		}
	}
	return 0
}

func versionTokens(v string) []string {
	var out []string
	start := -1
	digit := false
	for i := 0; i < len(v); i++ {
		c := v[i]
		isDigit := c >= '0' && c <= '9'
		if c == '.' || c == '-' || c == '_' || c == '+' {
			if start >= 0 {
				out = append(out, v[start:i])
				start = -1
			}
			continue
		}
		if start >= 0 && isDigit != digit {
			out = append(out, v[start:i])
			start = i
		}
		if start < 0 {
			start = i
			digit = isDigit
		}
	}
	if start >= 0 {
		out = append(out, v[start:])
	}
	return out
}

// ImageURL returns the genmirror URL for an index entry.
func (c *Client) ImageURL(img Image) string {
	return URLPathJoin(c.baseURL, c.channel, "images", img.File)
}

// ImageCachePath is where a verified image lives locally.
func (c *Client) ImageCachePath(img Image) string {
	if c.cacheDir == "" {
		return ""
	}
	return filepath.Join(c.cacheDir, "images", filepath.FromSlash(img.Kind), filepath.FromSlash(img.Device), filepath.FromSlash(img.Version), filepath.Base(img.File))
}

// ProgressFunc reports download progress. total may be 0 when unknown.
type ProgressFunc func(downloaded, total int64)

// EnsureImage downloads (if needed), verifies, and returns the local path.
func (c *Client) EnsureImage(ctx context.Context, img Image, progress ProgressFunc) (string, error) {
	target := c.ImageCachePath(img)
	if target == "" {
		return "", errors.New("catalog: no cache directory for images")
	}
	if err := c.VerifyCachedImage(img, target); err == nil {
		if progress != nil {
			if img.Size > 0 {
				progress(img.Size, img.Size)
			} else {
				progress(1, 1)
			}
		}
		return target, nil
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return "", fmt.Errorf("creating image cache dir: %w", err)
	}
	rawURL := c.ImageURL(img)
	tmp, err := os.CreateTemp(filepath.Dir(target), ".download-*")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		tmp.Close()
		os.Remove(tmpName)
	}

	pk, err := c.PublicKey()
	if err != nil {
		cleanup()
		return "", err
	}
	sigText, err := c.getBytes(ctx, rawURL+".sig", maxImageSigBytes)
	if err != nil {
		cleanup()
		return "", fmt.Errorf("fetching signature for %s: %w", img.File, err)
	}
	sig, err := ParseSignature(string(sigText))
	if err != nil {
		cleanup()
		return "", err
	}

	downloadClient := &http.Client{Transport: c.http.Transport}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		cleanup()
		return "", err
	}
	req.Header.Set("User-Agent", "peacock-builder/catalog")
	resp, err := downloadClient.Do(req)
	if err != nil {
		cleanup()
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		cleanup()
		return "", fmt.Errorf("download %s: HTTP %s", img.File, resp.Status)
	}
	total := img.Size
	if total <= 0 {
		total = resp.ContentLength
	}
	hasher := sha256.New()
	var written int64
	buf := make([]byte, 512*1024)
	lastReport := time.Now()
	if progress != nil {
		progress(0, total)
	}
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := tmp.Write(buf[:n]); werr != nil {
				cleanup()
				return "", werr
			}
			hasher.Write(buf[:n])
			written += int64(n)
			if progress != nil && (time.Since(lastReport) > 100*time.Millisecond || (total > 0 && written == total)) {
				progress(written, total)
				lastReport = time.Now()
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			cleanup()
			return "", fmt.Errorf("download %s: %w", img.File, rerr)
		}
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return "", err
	}
	gotHash := hex.EncodeToString(hasher.Sum(nil))
	if !strings.EqualFold(gotHash, img.SHA256) {
		os.Remove(tmpName)
		return "", fmt.Errorf("sha256 mismatch for %s: expected %s, got %s", filepath.Base(img.File), strings.ToLower(img.SHA256), gotHash)
	}
	if img.Size > 0 && written != img.Size {
		os.Remove(tmpName)
		return "", fmt.Errorf("size mismatch for %s: expected %d, got %d", filepath.Base(img.File), img.Size, written)
	}
	data, err := os.ReadFile(tmpName)
	if err != nil {
		os.Remove(tmpName)
		return "", err
	}
	if err := pk.VerifyBytes(data, sig); err != nil {
		os.Remove(tmpName)
		return "", fmt.Errorf("signature check failed for %s: %w", filepath.Base(img.File), err)
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		os.Remove(tmpName)
		return "", err
	}
	if err := os.Rename(tmpName, target); err != nil {
		os.Remove(tmpName)
		return "", err
	}
	writeAtomic(target+".sig", sigText)
	if progress != nil {
		progress(written, written)
	}
	return target, nil
}

// VerifyCachedImage checks an existing local artifact against sha256, size,
// and its detached signature.
func (c *Client) VerifyCachedImage(img Image, path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if img.Size > 0 && info.Size() != img.Size {
		return fmt.Errorf("cached image size mismatch")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(data)
	got := hex.EncodeToString(sum[:])
	if img.SHA256 != "" && !strings.EqualFold(got, img.SHA256) {
		return fmt.Errorf("cached image sha256 mismatch")
	}
	pk, err := c.PublicKey()
	if err != nil {
		return err
	}
	sig, err := LoadSignature(path + ".sig")
	if err != nil {
		return err
	}
	if err := pk.VerifyBytes(data, sig); err != nil {
		return err
	}
	return nil
}

// EnsureDeviceImage resolves and downloads the newest image for a device.
func (c *Client) EnsureDeviceImage(ctx context.Context, kind, device, arch string, progress ProgressFunc) (*Image, string, error) {
	idx, err := c.ImageIndex(ctx)
	if err != nil {
		return nil, "", err
	}
	img, err := idx.Resolve(kind, device, arch)
	if err != nil {
		return nil, "", err
	}
	local, err := c.EnsureImage(ctx, *img, progress)
	if err != nil {
		return img, "", err
	}
	return img, local, nil
}
