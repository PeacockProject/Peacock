package prp

// package.go — desktop-side package forwarding.
//
// When prp-install asks for its base package set over the ask channel, prpd
// turns that into a "packages.request". The desktop resolves the requested
// names against the device's signed feather repository index, pulls the
// dependency closure, verifies every archive (sha256 + minisign signature),
// and streams a tar archive to the device via `prpd receive-packages <id>`.
//
// Tar layout (top-level, matching prp-install's local package directory):
//
//	<archive>.feather
//	<archive>.feather.sig
//	order.txt          dependency order (deps first), one filename per line
//
// Cached metadata/archives live under the Peacock var dir and are re-verified
// on every read so a tampered cache fails closed.

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/pelletier/go-toml/v2"

	"peacock/internal/catalog"
)

const (
	maxFeatherIndexBytes = 16 << 20
	maxFeatherSigBytes   = 1 << 20
	maxFeatherPkgBytes   = 8 << 30 // sanity ceiling per archive
)

// featherIndex is the subset of a feather repo index.toml we consume.
type featherIndex struct {
	Packages []featherPackage `toml:"package"`
}

type featherPackage struct {
	localPath string
	Name      string   `toml:"name"`
	Version   string   `toml:"version"`
	Arch      string   `toml:"arch"`
	Archive   string   `toml:"archive"`
	SHA256    string   `toml:"sha256"`
	Size      int64    `toml:"size"`
	Depends   []string `toml:"depends"`
	Provides  []string `toml:"provides"`
	Conflicts []string `toml:"conflicts"`
}

func parseFeatherIndex(data []byte) (*featherIndex, error) {
	var idx featherIndex
	if err := toml.Unmarshal(data, &idx); err != nil {
		return nil, fmt.Errorf("parse feather index: %w", err)
	}
	for i := range idx.Packages {
		p := &idx.Packages[i]
		if p.Name == "" || p.Version == "" || p.Archive == "" {
			return nil, fmt.Errorf("feather index: package %d missing name/version/archive", i)
		}
		if err := validateArchiveRelPath(p.Archive); err != nil {
			return nil, fmt.Errorf("feather index: package %s: %w", p.Name, err)
		}
	}
	return &idx, nil
}

func validateArchiveRelPath(rel string) error {
	if rel == "" || strings.Contains(rel, "\\") || strings.HasPrefix(rel, "/") {
		return fmt.Errorf("unsafe archive path %q", rel)
	}
	clean := path.Clean(rel)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return fmt.Errorf("unsafe archive path %q", rel)
	}
	return nil
}

// PackageFetcher downloads/verifies package sets and uploads them to prpd.
type PackageFetcher struct {
	development atomic.Pointer[developmentSet]
	// BaseURL is a fallback repo base (…/<channel>/<arch>) used when a
	// packages.request has no repoUrl.
	BaseURL string
	// Key verifies the repo index and archives. When nil, KeyPath is loaded
	// (or catalog.DefaultPublicKey when empty: local override, then the
	// compiled-in genmirror key).
	Key     *catalog.PublicKey
	KeyPath string
	// CacheDir stores verified index/archives. Defaults to
	// ~/.local/var/peacock/prp-packages.
	CacheDir string
	// HTTPClient is used for network fetches. Defaults to a 60s client.
	HTTPClient *http.Client
	Logf       func(string)
}

// DefaultPackageCacheDir is ~/.local/var/peacock/prp-packages.
func DefaultPackageCacheDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".local", "var", "peacock", "prp-packages")
}

func (f *PackageFetcher) logf(format string, args ...any) {
	if f != nil && f.Logf != nil {
		f.Logf(fmt.Sprintf(format, args...))
	}
}

func (f *PackageFetcher) publicKey() (*catalog.PublicKey, error) {
	if f.Key != nil {
		return f.Key, nil
	}
	keyPath := f.KeyPath
	if keyPath == "" {
		key, err := catalog.DefaultPublicKey()
		if err != nil {
			return nil, fmt.Errorf("prp: loading genmirror public key: %w", err)
		}
		return key, nil
	}
	return catalog.LoadPublicKey(keyPath)
}

func (f *PackageFetcher) httpClient() *http.Client {
	if f.HTTPClient != nil {
		return f.HTTPClient
	}
	return &http.Client{Timeout: 60 * time.Second}
}

func (f *PackageFetcher) cacheDir() string {
	dir := f.CacheDir
	if dir == "" {
		dir = DefaultPackageCacheDir()
	}
	return dir
}

// ForwardRequest satisfies prpd's packages.request: fetch + verify the set,
// upload it over transport, and return the destination path printed by
// `prpd receive-packages`.
func (f *PackageFetcher) ForwardRequest(ctx context.Context, transport Transport, req PackagesRequest, progress func(ResourceEvent)) (PackagesResult, error) {
	if transport == nil {
		return PackagesResult{OK: false, Error: "no PRP transport for package upload"}, nil
	}
	emit := func(ev ResourceEvent) {
		if progress != nil {
			progress(ev)
		}
	}
	dev := f.development.Swap(nil)
	repoURL := strings.TrimSpace(req.RepoURL)
	if repoURL == "" {
		repoURL = strings.TrimSpace(f.BaseURL)
	}
	if repoURL == "" {
		err := errors.New("device did not provide a package repository URL")
		return PackagesResult{OK: false, Error: err.Error()}, err
	}
	if req.RequestID == "" {
		err := errors.New("packages.request missing requestId")
		return PackagesResult{OK: false, Error: err.Error()}, err
	}
	if len(req.Packages) == 0 {
		return PackagesResult{OK: false, Error: "device requested no packages"}, nil
	}
	arch := strings.TrimSpace(req.Arch)

	emit(ResourceEvent{
		Status:  "resolving",
		Total:   len(req.Packages),
		Message: fmt.Sprintf("Resolving %d package(s) from the signed mirror index", len(req.Packages)),
	})
	repo, err := f.loadIndex(ctx, repoURL)
	if err != nil {
		emit(ResourceEvent{Status: "error", Error: err.Error(), Message: err.Error()})
		return PackagesResult{OK: false, Error: err.Error()}, err
	}
	if dev != nil {
		if err := dev.overlay(repo, req); err != nil {
			return PackagesResult{Error: err.Error()}, err
		}
	}
	selected, err := resolveFeatherPackages(repo, req.Packages, arch)
	if err != nil {
		emit(ResourceEvent{Status: "error", Error: err.Error(), Message: err.Error()})
		return PackagesResult{OK: false, Error: err.Error()}, err
	}
	if len(selected) == 0 {
		err := errors.New("package resolution produced an empty set")
		return PackagesResult{OK: false, Error: err.Error()}, err
	}

	pk, err := f.publicKey()
	if err != nil {
		emit(ResourceEvent{Status: "error", Error: err.Error(), Message: err.Error()})
		return PackagesResult{OK: false, Error: err.Error()}, nil
	}

	repoKey := repoCacheKey(repoURL)
	pkgCacheDir := filepath.Join(f.cacheDir(), repoKey, "packages")
	if err := os.MkdirAll(pkgCacheDir, 0o755); err != nil {
		return PackagesResult{OK: false, Error: err.Error()}, err
	}

	files := make([]string, 0, len(selected))
	total := len(selected)
	for i := range selected {
		p := &selected[i]
		if err := ctx.Err(); err != nil {
			emit(ResourceEvent{Status: "error", Error: err.Error(), Message: err.Error()})
			return PackagesResult{OK: false, Error: err.Error()}, err
		}
		base := path.Base(p.Archive)
		if p.localPath != "" {
			emit(ResourceEvent{Status: "verified", Name: base, Index: i + 1, Total: total, Message: "Using signed local build " + p.Name + " " + p.Version})
			files = append(files, p.localPath)
			continue
		}
		emit(ResourceEvent{
			Status:  "downloading",
			Name:    base,
			Index:   i + 1,
			Total:   total,
			Percent: i * 100 / total,
			Message: fmt.Sprintf("Fetching %s %s (%d/%d)", p.Name, p.Version, i+1, total),
		})
		archivePath, sigPath, err := f.ensureArchive(ctx, repoURL, repoKey, pkgCacheDir, p, pk, func(written, size int64, final bool) {
			percent := i * 100 / total
			if size > 0 {
				fraction := int(float64(written) / float64(size) * float64(100/total))
				percent += fraction
				if percent > (i+1)*100/total {
					percent = (i + 1) * 100 / total
				}
			}
			emit(ResourceEvent{
				Status:  "downloading",
				Name:    base,
				Index:   i + 1,
				Total:   total,
				Bytes:   written,
				Percent: percent,
				Message: fmt.Sprintf("Fetching %s %s", p.Name, p.Version),
			})
		})
		if err != nil {
			emit(ResourceEvent{Status: "error", Name: base, Error: err.Error(), Message: err.Error()})
			return PackagesResult{OK: false, Error: err.Error()}, err
		}
		_ = sigPath
		files = append(files, archivePath)
	}

	emit(ResourceEvent{
		Status:  "uploading",
		Total:   total,
		Percent: 99,
		Message: fmt.Sprintf("Sending %d verified package(s) to the device", total),
	})
	destPath, err := f.uploadSet(ctx, transport, req.RequestID, selected, files)
	if err != nil {
		emit(ResourceEvent{Status: "error", Error: err.Error(), Message: err.Error()})
		return PackagesResult{OK: false, Error: err.Error()}, err
	}
	return PackagesResult{OK: true, Source: "upload", Path: destPath}, nil
}

func repoCacheKey(repoURL string) string {
	sum := sha256.Sum256([]byte(strings.TrimRight(repoURL, "/")))
	return hex.EncodeToString(sum[:8])
}

// loadIndex fetches <repo>/index.toml + .sig, verifies the signature, and
// falls back to a previously verified cache when the network is unavailable.
func (f *PackageFetcher) loadIndex(ctx context.Context, repoURL string) (*featherIndex, error) {
	pk, err := f.publicKey()
	if err != nil {
		return nil, err
	}
	base := strings.TrimRight(repoURL, "/")
	indexURL := base + "/index.toml"
	sigURL := indexURL + ".sig"

	cacheDir := filepath.Join(f.cacheDir(), repoCacheKey(base))
	cacheIndex := filepath.Join(cacheDir, "index.toml")
	cacheSig := cacheIndex + ".sig"

	readCached := func() (*featherIndex, error) {
		data, err := os.ReadFile(cacheIndex)
		if err != nil {
			return nil, err
		}
		if len(data) > maxFeatherIndexBytes {
			return nil, errors.New("cached feather index too large")
		}
		sigText, err := os.ReadFile(cacheSig)
		if err != nil {
			return nil, err
		}
		sig, err := catalog.ParseSignature(string(sigText))
		if err != nil {
			return nil, err
		}
		if err := pk.VerifyBytes(data, sig); err != nil {
			return nil, err
		}
		return parseFeatherIndex(data)
	}

	data, err := f.fetchBytes(ctx, indexURL, maxFeatherIndexBytes)
	if err != nil {
		if idx, cerr := readCached(); cerr == nil {
			f.logf("prp: using cached feather index for %s (%v)", base, err)
			return idx, nil
		}
		return nil, fmt.Errorf("fetching package index %s: %w", indexURL, err)
	}
	sigText, err := f.fetchBytes(ctx, sigURL, maxFeatherSigBytes)
	if err != nil {
		if idx, cerr := readCached(); cerr == nil {
			f.logf("prp: using cached feather index for %s (%v)", base, err)
			return idx, nil
		}
		return nil, fmt.Errorf("fetching package index signature %s: %w", sigURL, err)
	}
	sig, err := catalog.ParseSignature(string(sigText))
	if err != nil {
		return nil, fmt.Errorf("package index signature %s: %w", sigURL, err)
	}
	if err := pk.VerifyBytes(data, sig); err != nil {
		return nil, fmt.Errorf("package index signature verification failed for %s: %w", indexURL, err)
	}
	idx, err := parseFeatherIndex(data)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(cacheDir, 0o755); err == nil {
		_ = writeAtomic(cacheIndex, data, 0o644)
		_ = writeAtomic(cacheSig, []byte(sigText), 0o644)
	}
	return idx, nil
}

// ensureArchive returns the path to a verified local archive and its sidecar
// signature path. Existing cached files are re-verified before reuse.
func (f *PackageFetcher) ensureArchive(ctx context.Context, repoURL, repoKey, cacheDir string, p *featherPackage, pk *catalog.PublicKey, progress func(written, size int64, final bool)) (string, string, error) {
	base := path.Base(p.Archive)
	archivePath := filepath.Join(cacheDir, base)
	sigPath := archivePath + ".sig"

	if err := verifyFeatherArchive(pk, p, archivePath, sigPath); err == nil {
		if p.Size > 0 {
			progress(p.Size, p.Size, true)
		} else {
			progress(1, 1, true)
		}
		return archivePath, sigPath, nil
	}

	archiveURL := strings.TrimRight(repoURL, "/") + "/" + strings.TrimLeft(p.Archive, "/")
	sigURL := archiveURL + ".sig"
	sigText, err := f.fetchBytes(ctx, sigURL, maxFeatherSigBytes)
	if err != nil {
		return "", "", fmt.Errorf("fetching signature for %s: %w", base, err)
	}
	sig, err := catalog.ParseSignature(string(sigText))
	if err != nil {
		return "", "", fmt.Errorf("signature for %s: %w", base, err)
	}

	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return "", "", err
	}
	tmp, err := os.CreateTemp(cacheDir, ".download-*")
	if err != nil {
		return "", "", err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		tmp.Close()
		os.Remove(tmpName)
	}

	reader, contentLen, err := f.openStream(ctx, archiveURL)
	if err != nil {
		cleanup()
		return "", "", fmt.Errorf("downloading %s: %w", base, err)
	}
	defer reader.Close()

	size := p.Size
	if size <= 0 {
		size = contentLen
	}
	if size > maxFeatherPkgBytes {
		cleanup()
		return "", "", fmt.Errorf("package archive %s is too large (%d bytes)", base, size)
	}
	hasher := sha256.New()
	var written int64
	buf := make([]byte, 256*1024)
	lastReport := time.Now()
	if progress != nil {
		progress(0, size, false)
	}
	for {
		n, rerr := reader.Read(buf)
		if n > 0 {
			written += int64(n)
			if written > maxFeatherPkgBytes {
				cleanup()
				return "", "", fmt.Errorf("package archive %s exceeds size limit", base)
			}
			if _, werr := tmp.Write(buf[:n]); werr != nil {
				cleanup()
				return "", "", werr
			}
			hasher.Write(buf[:n])
			if progress != nil && (time.Since(lastReport) > 100*time.Millisecond || (size > 0 && written == size)) {
				progress(written, size, false)
				lastReport = time.Now()
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			cleanup()
			return "", "", fmt.Errorf("downloading %s: %w", base, rerr)
		}
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return "", "", err
	}
	gotHash := hex.EncodeToString(hasher.Sum(nil))
	if p.SHA256 != "" && !strings.EqualFold(gotHash, p.SHA256) {
		os.Remove(tmpName)
		return "", "", fmt.Errorf("sha256 mismatch for %s: expected %s, got %s", base, strings.ToLower(p.SHA256), gotHash)
	}
	if p.Size > 0 && written != p.Size {
		os.Remove(tmpName)
		return "", "", fmt.Errorf("size mismatch for %s: expected %d, got %d", base, p.Size, written)
	}
	// Verify the downloaded archive against the freshly fetched signature by
	// writing the signature to a temp file next to it.
	tmpSig, err := os.CreateTemp(cacheDir, ".sig-*")
	if err != nil {
		os.Remove(tmpName)
		return "", "", err
	}
	tmpSigName := tmpSig.Name()
	if _, err := tmpSig.WriteString(string(sigText)); err != nil {
		tmpSig.Close()
		os.Remove(tmpSigName)
		os.Remove(tmpName)
		return "", "", err
	}
	if err := tmpSig.Close(); err != nil {
		os.Remove(tmpSigName)
		os.Remove(tmpName)
		return "", "", err
	}
	_ = sig // parsed above to reject malformed signatures early
	// Verify both the file signature and the trusted-comment signature.
	if err := pk.VerifyFile(tmpName, tmpSigName); err != nil {
		os.Remove(tmpSigName)
		os.Remove(tmpName)
		return "", "", fmt.Errorf("signature verification failed for %s: %w", base, err)
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		os.Remove(tmpSigName)
		os.Remove(tmpName)
		return "", "", err
	}
	if err := os.Rename(tmpName, archivePath); err != nil {
		os.Remove(tmpSigName)
		os.Remove(tmpName)
		return "", "", err
	}
	if err := os.Rename(tmpSigName, sigPath); err != nil {
		os.Remove(tmpSigName)
		os.Remove(archivePath)
		return "", "", err
	}
	if progress != nil {
		progress(written, written, true)
	}
	f.logf("prp: cached verified package %s (%d bytes)", base, written)
	return archivePath, sigPath, nil
}

func verifyFeatherArchive(pk *catalog.PublicKey, p *featherPackage, archivePath, sigPath string) error {
	info, err := os.Stat(archivePath)
	if err != nil {
		return err
	}
	if p.Size > 0 && info.Size() != p.Size {
		return fmt.Errorf("cached archive size mismatch")
	}
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	hasher := sha256.New()
	_, cerr := io.Copy(hasher, f)
	f.Close()
	if cerr != nil {
		return cerr
	}
	if p.SHA256 != "" {
		got := hex.EncodeToString(hasher.Sum(nil))
		if !strings.EqualFold(got, p.SHA256) {
			return fmt.Errorf("cached archive sha256 mismatch")
		}
	}
	return pk.VerifyFile(archivePath, sigPath)
}

// uploadSet writes the selected archives + signatures + order.txt into a tar
// file and streams it over a dedicated SSH exec.
func (f *PackageFetcher) uploadSet(ctx context.Context, transport Transport, requestID string, selected []featherPackage, archivePaths []string) (string, error) {
	if len(selected) != len(archivePaths) {
		return "", errors.New("internal: package selection mismatch")
	}
	tarFile, err := os.CreateTemp("", "prpd-pkgs-*.tar")
	if err != nil {
		return "", err
	}
	tarName := tarFile.Name()
	defer func() {
		tarFile.Close()
		os.Remove(tarName)
	}()

	tw := tar.NewWriter(tarFile)
	order := make([]string, 0, len(selected))
	seen := make(map[string]bool)
	for i, p := range selected {
		base := path.Base(p.Archive)
		if seen[base] {
			return "", fmt.Errorf("duplicate archive name %q", base)
		}
		seen[base] = true
		order = append(order, base)
		archivePath := archivePaths[i]
		if err := addFileToTar(tw, archivePath, base); err != nil {
			return "", err
		}
		if err := addFileToTar(tw, archivePath+".sig", base+".sig"); err != nil {
			return "", err
		}
	}
	if len(order) == 0 {
		return "", errors.New("no package archives to upload")
	}
	var orderBuf bytes.Buffer
	for _, name := range order {
		orderBuf.WriteString(name)
		orderBuf.WriteByte('\n')
	}
	if err := addBytesToTar(tw, orderBuf.Bytes(), "order.txt"); err != nil {
		return "", err
	}
	if err := tw.Close(); err != nil {
		return "", err
	}
	if _, err := tarFile.Seek(0, io.SeekStart); err != nil {
		return "", err
	}

	var stdout, stderr bytes.Buffer
	cmd := ReceiveCommand + requestID
	if err := transport.Exec(ctx, cmd, tarFile, &stdout, &stderr); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return "", fmt.Errorf("package upload failed: %w: %s", err, msg)
		}
		return "", fmt.Errorf("package upload failed: %w", err)
	}
	dest := strings.TrimSpace(stdout.String())
	if dest == "" {
		return "", errors.New("package upload failed: device did not report a destination path")
	}
	if i := strings.IndexByte(dest, '\n'); i >= 0 {
		dest = strings.TrimSpace(dest[:i])
	}
	if !strings.HasPrefix(dest, "/") {
		return "", fmt.Errorf("package upload failed: unexpected destination path %q", dest)
	}
	return dest, nil
}

func addFileToTar(tw *tar.Writer, path, name string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	hdr := &tar.Header{
		Name:     name,
		Mode:     0o644,
		Size:     info.Size(),
		Typeflag: tar.TypeReg,
		ModTime:  info.ModTime(),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	_, err = io.Copy(tw, f)
	return err
}

func addBytesToTar(tw *tar.Writer, data []byte, name string) error {
	hdr := &tar.Header{
		Name:     name,
		Mode:     0o644,
		Size:     int64(len(data)),
		Typeflag: tar.TypeReg,
		ModTime:  time.Now(),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	_, err := tw.Write(data)
	return err
}

// fetchBytes downloads a small URL (index/signature) into memory.
func (f *PackageFetcher) fetchBytes(ctx context.Context, rawURL string, limit int64) ([]byte, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	if u.Scheme == "file" {
		p := u.Path
		if p == "" {
			p = strings.TrimPrefix(rawURL, "file://")
		}
		info, err := os.Stat(p)
		if err != nil {
			return nil, err
		}
		if info.Size() > limit {
			return nil, fmt.Errorf("file exceeds %d bytes", limit)
		}
		return os.ReadFile(p)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("unsupported URL scheme %q", u.Scheme)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "peacock-gui/prp-packages")
	resp, err := f.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %s", resp.Status)
	}
	reader := io.LimitReader(resp.Body, limit+1)
	data, err := io.ReadAll(reader)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("response exceeds %d bytes", limit)
	}
	return data, nil
}

// openStream opens an archive URL for streaming download.
func (f *PackageFetcher) openStream(ctx context.Context, rawURL string) (io.ReadCloser, int64, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, 0, err
	}
	if u.Scheme == "file" {
		p := u.Path
		if p == "" {
			p = strings.TrimPrefix(rawURL, "file://")
		}
		file, err := os.Open(p)
		if err != nil {
			return nil, 0, err
		}
		info, err := file.Stat()
		if err != nil {
			file.Close()
			return nil, 0, err
		}
		return file, info.Size(), nil
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, 0, fmt.Errorf("unsupported URL scheme %q", u.Scheme)
	}
	dl := &http.Client{Transport: f.httpClient().Transport}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", "peacock-gui/prp-packages")
	resp, err := dl.Do(req)
	if err != nil {
		return nil, 0, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, 0, fmt.Errorf("HTTP %s", resp.Status)
	}
	return resp.Body, resp.ContentLength, nil
}

// resolveFeatherPackages selects the requested names (plus transitive
// dependencies) in dependency-first order, mirroring feather's resolver.
func resolveFeatherPackages(idx *featherIndex, requested []PackageRequestItem, arch string) ([]featherPackage, error) {
	if idx == nil {
		return nil, errors.New("empty package index")
	}
	archOK := func(p *featherPackage) bool {
		if arch == "" || p.Arch == "" || strings.EqualFold(p.Arch, "any") {
			return true
		}
		return strings.EqualFold(p.Arch, arch)
	}
	bestByName := func(name string, version string) *featherPackage {
		var best *featherPackage
		for i := range idx.Packages {
			p := &idx.Packages[i]
			if p.Name != name || !archOK(p) {
				continue
			}
			if version != "" {
				if p.Version != version {
					continue
				}
			}
			if best == nil || compareFeatherVersions(p.Version, best.Version) > 0 {
				best = p
			}
		}
		return best
	}
	bestByProvides := func(capName string) *featherPackage {
		var best *featherPackage
		for i := range idx.Packages {
			p := &idx.Packages[i]
			if !archOK(p) {
				continue
			}
			provided := false
			for _, prov := range p.Provides {
				if bareDepName(prov) == capName {
					provided = true
					break
				}
			}
			if !provided {
				continue
			}
			if best == nil || compareFeatherVersions(p.Version, best.Version) > 0 {
				best = p
			}
		}
		return best
	}

	var out []featherPackage
	done := make(map[string]bool)
	visiting := make(map[string]bool)
	var resolveOne func(spec, pinnedVersion string) error
	resolveOne = func(spec, pinnedVersion string) error {
		name := bareDepName(spec)
		if name == "" {
			return nil
		}
		if done[name] || visiting[name] {
			return nil
		}
		p := bestByName(name, pinnedVersion)
		if p == nil {
			p = bestByProvides(name)
		}
		if p == nil {
			if pinnedVersion != "" {
				return fmt.Errorf("package %s version %s not found in the signed index", name, pinnedVersion)
			}
			return fmt.Errorf("package %s not found in the signed index", name)
		}
		visiting[name] = true
		for _, dep := range p.Depends {
			if err := resolveOne(dep, ""); err != nil {
				return err
			}
		}
		delete(visiting, name)
		done[name] = true
		done[p.Name] = true
		out = append(out, *p)
		return nil
	}
	for _, req := range requested {
		if err := resolveOne(req.Name, strings.TrimSpace(req.Version)); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// bareDepName mirrors feather's dep_name: strip version constraints at the
// first space or comparison operator.
func bareDepName(spec string) string {
	spec = strings.TrimSpace(spec)
	if i := strings.IndexAny(spec, " \t><=!"); i >= 0 {
		spec = spec[:i]
	}
	return spec
}

// compareFeatherVersions compares dotted versions numerically when both
// segments are all digits, lexically otherwise, with shorter versions smaller.
func compareFeatherVersions(a, b string) int {
	as := strings.Split(a, ".")
	bs := strings.Split(b, ".")
	n := len(as)
	if len(bs) > n {
		n = len(bs)
	}
	for i := 0; i < n; i++ {
		var sa, sb string
		if i < len(as) {
			sa = as[i]
		}
		if i < len(bs) {
			sb = bs[i]
		}
		ai, aerr := strconv.ParseInt(sa, 10, 64)
		bi, berr := strconv.ParseInt(sb, 10, 64)
		if aerr == nil && berr == nil {
			if ai != bi {
				if ai < bi {
					return -1
				}
				return 1
			}
			continue
		}
		if sa != sb {
			if sa < sb {
				return -1
			}
			return 1
		}
	}
	return 0
}

func writeAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".atomic-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		os.Remove(name)
		return err
	}
	return nil
}

// sortedArchiveNames is used by tests and deterministic debugging output.
func sortedArchiveNames(pkgs []featherPackage) []string {
	out := make([]string, 0, len(pkgs))
	for _, p := range pkgs {
		out = append(out, path.Base(p.Archive))
	}
	sort.Strings(out)
	return out
}
