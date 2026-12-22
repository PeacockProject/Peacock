package catalog

// client.go — fetch, verify, and cache the signed genmirror metadata.
//
// Every document is fetched with its detached .sig, verified against the
// genmirror Ed25519 trust anchor, and only then parsed. The verified bytes are
// cached under the Peacock var dir so the UI still works offline; cached files
// are re-verified on every read, so a corrupted cache is a miss, not a bypass.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"peacock/internal/ports"
)

const (
	DefaultBaseURL = "https://genmirror.peacockos.org"
	DefaultChannel = "edge"

	// Indexes are small; refuse anything absurdly large before buffering.
	maxMetadataBytes = 8 << 20
)

// Options configures a Client. Zero values pick the production defaults.
type Options struct {
	BaseURL    string
	Channel    string
	CacheDir   string
	PubKeyPath string
	HTTPClient *http.Client
}

// Status is the JSON-friendly catalog state surfaced to the UI.
type Status struct {
	BaseURL     string `json:"baseUrl"`
	Channel     string `json:"channel"`
	Source      string `json:"source"` // "network" | "cache" | ""
	FetchedAt   int64  `json:"fetchedAt"`
	Devices     int    `json:"devices"`
	Fingerprint string `json:"fingerprint,omitempty"`
	Error       string `json:"error,omitempty"`
}

// Client fetches and caches genmirror metadata.
type Client struct {
	baseURL    string
	channel    string
	cacheDir   string
	pubKeyPath string
	http       *http.Client

	pubOnce sync.Mutex
	pubKey  *PublicKey

	mu         sync.Mutex
	catalog    *Catalog
	status     Status
	images     *ImageIndex
	flavors    *FlavorIndex
	lastNetErr error
}

// New builds a Client, filling defaults and resolving any trust-anchor
// override. With no override it falls back to the compiled-in key.
func New(opts Options) (*Client, error) {
	c := &Client{
		baseURL:    strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/"),
		channel:    strings.TrimSpace(opts.Channel),
		cacheDir:   strings.TrimSpace(opts.CacheDir),
		pubKeyPath: strings.TrimSpace(opts.PubKeyPath),
		http:       opts.HTTPClient,
	}
	if c.baseURL == "" {
		c.baseURL = envOr("PEACOCK_GENMIRROR_URL", DefaultBaseURL)
		c.baseURL = strings.TrimRight(c.baseURL, "/")
	}
	if c.channel == "" {
		c.channel = envOr("PEACOCK_GENMIRROR_CHANNEL", DefaultChannel)
	}
	if c.cacheDir == "" {
		c.cacheDir = DefaultCacheDir()
	}
	if c.pubKeyPath == "" {
		c.pubKeyPath = DefaultPubKeyPath()
	}
	if c.http == nil {
		c.http = &http.Client{Timeout: 30 * time.Second}
	}
	c.status = Status{BaseURL: c.baseURL, Channel: c.channel}
	return c, nil
}

// DefaultClient builds a client from the standard environment.
func DefaultClient() (*Client, error) {
	return New(Options{})
}

// DefaultCacheDir is ~/.local/var/peacock/catalog.
func DefaultCacheDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".local", "var", "peacock", "catalog")
}

// DefaultPubKeyPath locates an optional genmirror trust-anchor override,
// mirroring pipeline.findGenmirrorPubKey: env override, maintainer var dir,
// then the PRP checkout vendored next to peacock-ports. An empty result means
// callers should use the copy embedded in the binary.
func DefaultPubKeyPath() string {
	if p := strings.TrimSpace(os.Getenv("PEACOCK_GENMIRROR_PUBKEY")); p != "" {
		if fileExists(p) {
			return p
		}
	}
	var candidates []string
	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates, filepath.Join(home, ".local", "var", "peacock", "genmirror-keys", "genmirror.pub"))
	}
	if root, ok := ports.Resolve(); ok {
		candidates = append(candidates, filepath.Join(root, "..", "PRP", "initramfs", "rootfs", "etc", "feather", "genmirror.pub"))
	}
	for _, p := range candidates {
		if fileExists(p) {
			return p
		}
	}
	return ""
}

func envOr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// PublicKey returns the parsed trust anchor (loaded once).
func (c *Client) PublicKey() (*PublicKey, error) {
	c.pubOnce.Lock()
	defer c.pubOnce.Unlock()
	if c.pubKey != nil {
		return c.pubKey, nil
	}
	var pk *PublicKey
	var err error
	if c.pubKeyPath != "" {
		pk, err = LoadPublicKey(c.pubKeyPath)
		if err != nil {
			return nil, fmt.Errorf("catalog: loading trust anchor %s: %w", c.pubKeyPath, err)
		}
	} else {
		pk, err = EmbeddedPublicKey()
		if err != nil {
			return nil, fmt.Errorf("catalog: %w", err)
		}
	}
	c.pubKey = pk
	return pk, nil
}

// Channel returns the configured channel.
func (c *Client) Channel() string { return c.channel }

// BaseURL returns the configured genmirror base.
func (c *Client) BaseURL() string { return c.baseURL }

// Status returns a copy of the last catalog status.
func (c *Client) Status() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.status
}

// Refresh fetches devices.toml, falling back to the verified cache when the
// network is unavailable. A nil error means a usable catalog was returned;
// Status().Error carries the network failure (if any) for the UI notice.
func (c *Client) Refresh(ctx context.Context) (*Catalog, error) {
	data, source, netErr := c.fetchSigned(ctx, "devices.toml")
	if data == nil {
		return nil, netErr
	}
	cat, err := ParseCatalog(data)
	if err != nil {
		return nil, err
	}
	pk, _ := c.PublicKey()
	c.mu.Lock()
	c.catalog = cat
	c.lastNetErr = netErr
	c.status.Source = source
	c.status.FetchedAt = time.Now().Unix()
	c.status.Devices = len(cat.Devices)
	if pk != nil {
		c.status.Fingerprint = pk.Fingerprint()
	}
	if netErr != nil {
		c.status.Error = netErr.Error()
	} else {
		c.status.Error = ""
	}
	c.mu.Unlock()
	return cat, nil
}

// CachedCatalog verifies the on-disk device list without waiting for the mirror.
func (c *Client) CachedCatalog() (*Catalog, error) {
	data, err := c.readCache("devices.toml")
	if err != nil {
		return nil, err
	}
	return ParseCatalog(data)
}

// Catalog returns the in-memory catalog, refreshing it on first use.
func (c *Client) Catalog(ctx context.Context) (*Catalog, error) {
	c.mu.Lock()
	cat := c.catalog
	c.mu.Unlock()
	if cat != nil {
		return cat, nil
	}
	return c.Refresh(ctx)
}

// ImageIndex fetches and verifies images/index.toml.
func (c *Client) ImageIndex(ctx context.Context) (*ImageIndex, error) {
	c.mu.Lock()
	idx := c.images
	c.mu.Unlock()
	if idx != nil {
		return idx, nil
	}
	idx, _, err := c.RefreshImageIndex(ctx)
	return idx, err
}

// RefreshImageIndex revalidates the signed index and reports verified cache fallback.
func (c *Client) RefreshImageIndex(ctx context.Context) (*ImageIndex, string, error) {
	data, source, err := c.fetchSigned(ctx, "images/index.toml")
	if data == nil {
		return nil, source, err
	}
	parsed, err := ParseImageIndex(data)
	if err != nil {
		return nil, source, err
	}
	c.mu.Lock()
	c.images = parsed
	c.mu.Unlock()
	return parsed, source, nil
}

// FlavorIndex fetches and verifies blueprints/<channel>/index.toml.
func (c *Client) FlavorIndex(ctx context.Context) (*FlavorIndex, error) {
	c.mu.Lock()
	idx := c.flavors
	c.mu.Unlock()
	if idx != nil {
		return idx, nil
	}
	rel := path.Join("blueprints", c.channel, "index.toml")
	data, _, err := c.fetchSignedFrom(ctx, rel, c.SignedRootURL(rel))
	if data == nil {
		return nil, err
	}
	parsed, err := ParseFlavorIndex(data)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.flavors = parsed
	c.mu.Unlock()
	return parsed, nil
}

// SignedURL returns the public URL for a channel-relative path.
func (c *Client) SignedURL(rel string) string {
	return c.baseURL + "/" + c.channel + "/" + strings.TrimLeft(rel, "/")
}

// SignedRootURL returns the public URL for a base-relative path. Documents
// such as blueprints/<channel>/index.toml carry their own channel segment and
// are not nested under the channel prefix.
func (c *Client) SignedRootURL(rel string) string {
	return c.baseURL + "/" + strings.TrimLeft(rel, "/")
}

// fetchSigned tries the network, then the verified cache. It returns the data
// plus "network" or "cache" as the source. When both fail the error wraps the
// network failure.
func (c *Client) fetchSigned(ctx context.Context, rel string) ([]byte, string, error) {
	return c.fetchSignedFrom(ctx, rel, c.SignedURL(rel))
}

func (c *Client) fetchSignedFrom(ctx context.Context, rel, rawURL string) ([]byte, string, error) {
	data, sigText, err := c.fetchVerified(ctx, rawURL)
	if err == nil {
		c.writeCache(rel, data, sigText)
		return data, "network", nil
	}
	netErr := fmt.Errorf("fetch %s: %w", rel, err)
	cached, cerr := c.readCache(rel)
	if cerr == nil {
		return cached, "cache", netErr
	}
	return nil, "", fmt.Errorf("%v (cache: %v)", netErr, cerr)
}

func (c *Client) fetchVerified(ctx context.Context, rawURL string) ([]byte, []byte, error) {
	pk, err := c.PublicKey()
	if err != nil {
		return nil, nil, err
	}
	data, err := c.getBytes(ctx, rawURL, maxMetadataBytes)
	if err != nil {
		return nil, nil, err
	}
	sigText, err := c.getBytes(ctx, rawURL+".sig", maxMetadataBytes)
	if err != nil {
		return nil, nil, fmt.Errorf("signature: %w", err)
	}
	sig, err := ParseSignature(string(sigText))
	if err != nil {
		return nil, nil, err
	}
	if err := pk.VerifyBytes(data, sig); err != nil {
		return nil, nil, err
	}
	return data, sigText, nil
}

func (c *Client) getBytes(ctx context.Context, rawURL string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "peacock-gui/catalog")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %s", resp.Status)
	}
	if resp.ContentLength > limit {
		return nil, fmt.Errorf("response too large (%d bytes)", resp.ContentLength)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("response exceeds %d bytes", limit)
	}
	return data, nil
}

func (c *Client) cachePath(rel string) string {
	if c.cacheDir == "" {
		return ""
	}
	clean := path.Clean("/" + rel)
	clean = strings.TrimPrefix(clean, "/")
	if clean == "" || strings.HasPrefix(clean, "..") {
		return ""
	}
	return filepath.Join(c.cacheDir, c.channel, "signed", filepath.FromSlash(clean))
}

func (c *Client) writeCache(rel string, data, sig []byte) {
	target := c.cachePath(rel)
	if target == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return
	}
	writeAtomic(target, data)
	writeAtomic(target+".sig", sig)
}

func (c *Client) readCache(rel string) ([]byte, error) {
	target := c.cachePath(rel)
	if target == "" {
		return nil, errors.New("no cache dir")
	}
	data, err := os.ReadFile(target)
	if err != nil {
		return nil, err
	}
	sigText, err := os.ReadFile(target + ".sig")
	if err != nil {
		return nil, err
	}
	pk, err := c.PublicKey()
	if err != nil {
		return nil, err
	}
	sig, err := ParseSignature(string(sigText))
	if err != nil {
		return nil, err
	}
	if err := pk.VerifyBytes(data, sig); err != nil {
		return nil, err
	}
	return data, nil
}

func writeAtomic(target string, data []byte) {
	dir := filepath.Dir(target)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return
	}
	name := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(name)
		return
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return
	}
	_ = os.Chmod(name, 0o644)
	_ = os.Rename(name, target)
}

// URLPathJoin joins URL path segments without escaping slashes.
func URLPathJoin(base string, parts ...string) string {
	u, err := url.Parse(strings.TrimRight(base, "/"))
	if err != nil {
		return strings.TrimRight(base, "/") + "/" + strings.Join(parts, "/")
	}
	u.Path = path.Join(append([]string{u.Path}, parts...)...)
	return u.String()
}
