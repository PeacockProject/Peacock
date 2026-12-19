package catalog

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type testKey struct {
	priv    ed25519.PrivateKey
	pub     *PublicKey
	pubText string
	pubPath string
}

func newTestKey(t *testing.T) *testKey {
	return newTestKeyFromSeed(t, "catalog-test-seed")
}

func newTestKeyFromSeed(t *testing.T, label string) *testKey {
	t.Helper()
	seed := sha256.Sum256([]byte(label))
	priv := ed25519.NewKeyFromSeed(seed[:])
	pub := priv.Public().(ed25519.PublicKey)
	var keyID [8]byte
	for i := range keyID {
		keyID[i] = byte(0xa0 + i)
	}
	raw := make([]byte, 0, pubKeyRawBytes)
	var alg [2]byte
	binary.LittleEndian.PutUint16(alg[:], miniSignAlgEd)
	raw = append(raw, alg[:]...)
	raw = append(raw, keyID[:]...)
	raw = append(raw, pub...)
	pubText := "untrusted comment: test public key\n" + base64.StdEncoding.EncodeToString(raw) + "\n"
	pk, err := ParsePublicKey(pubText)
	if err != nil {
		t.Fatalf("ParsePublicKey: %v", err)
	}
	dir := t.TempDir()
	pubPath := filepath.Join(dir, "test.pub")
	if err := os.WriteFile(pubPath, []byte(pubText), 0o644); err != nil {
		t.Fatal(err)
	}
	return &testKey{priv: priv, pub: pk, pubText: pubText, pubPath: pubPath}
}

func (k *testKey) sign(data []byte, comment string) string {
	sig := ed25519.Sign(k.priv, data)
	global := ed25519.Sign(k.priv, append(append([]byte{}, sig...), []byte(comment)...))
	raw := make([]byte, 0, sigRawBytes)
	var alg [2]byte
	binary.LittleEndian.PutUint16(alg[:], miniSignAlgEd)
	raw = append(raw, alg[:]...)
	raw = append(raw, k.pub.KeyID[:]...)
	raw = append(raw, sig...)
	return "untrusted comment: test sig\n" + base64.StdEncoding.EncodeToString(raw) +
		"\ntrusted comment: " + comment + "\n" + base64.StdEncoding.EncodeToString(global) + "\n"
}

const testDevicesTOML = `schema = 1
channel = "edge"

[[device]]
port = "xiaomi-daisy"
name = "Xiaomi Mi A2 Lite"
manufacturer = "Xiaomi"
arch = "aarch64"
status = "stable"
codenames = ["daisy"]
aliases = ["xiaomi-daisy"]
usb_vids = ["2717"]
flash_method = "fastboot-bootimg"
prp = { image = true, package = "prp-xiaomi-daisy" }
bootloader = { kind = "minkernel", package = "minkernel-xiaomi-daisy", image = "mk/xiaomi-daisy" }

[device.flash]
boot_partition = "boot_a"
lk2nd_partition = "lk2nd"
lk2nd_split_boot = false
partitions = ["recovery"]
require_product = "MinKernel"
set_active = ""

[[device]]
port = "xiaomi-ginkgo"
name = "Xiaomi Redmi Note 8"
manufacturer = "Xiaomi"
arch = "aarch64"
status = "testing"
codenames = ["ginkgo"]
aliases = ["xiaomi-ginkgo"]
usb_vids = ["2717"]
flash_method = "fastboot-bootimg"
prp = { image = true, package = "prp-xiaomi-ginkgo" }
bootloader = { kind = "none" }

[[device]]
port = "samsung-jflte"
name = "Samsung Galaxy S4 (Qualcomm)"
manufacturer = "Samsung"
arch = "armv7"
status = "stable"
codenames = ["jflte", "jfltexx"]
aliases = ["samsung-jflte"]
usb_vids = ["04e8"]
flash_method = "heimdall-bootimg"
prp = { image = true, package = "prp-samsung-jflte" }
bootloader = { kind = "lk2nd", package = "lk2nd-msm8960" }

[device.flash]
partitions = ["recovery"]
recovery_block = "/dev/block/mmcblk0p21"
boot_partition = "boot"
set_active = ""
`

func TestParseCatalogAndMatch(t *testing.T) {
	cat, err := ParseCatalog([]byte(testDevicesTOML))
	if err != nil {
		t.Fatalf("ParseCatalog: %v", err)
	}
	if len(cat.Devices) != 3 {
		t.Fatalf("devices = %d, want 3", len(cat.Devices))
	}
	daisy := cat.FindByPort("xiaomi-daisy")
	if daisy == nil {
		t.Fatal("FindByPort(xiaomi-daisy) = nil")
	}
	if daisy.Flash.RequireProduct != "MinKernel" || daisy.Flash.BootPartition != "boot_a" {
		t.Fatalf("flash recipe = %+v", daisy.Flash)
	}
	if daisy.Bootloader.Kind != "minkernel" || daisy.Bootloader.Image != "mk/xiaomi-daisy" {
		t.Fatalf("bootloader = %+v", daisy.Bootloader)
	}

	cases := []struct {
		name string
		in   MatchInput
		want string
	}{
		{"codename", MatchInput{Codename: "Daisy"}, "xiaomi-daisy"},
		{"slot suffix", MatchInput{Codename: "daisy_a"}, "xiaomi-daisy"},
		{"product", MatchInput{Product: "jfltexx"}, "samsung-jflte"},
		{"hardware slot", MatchInput{Hardware: "jflte_b"}, "samsung-jflte"},
		{"alias", MatchInput{Codename: "xiaomi-daisy"}, "xiaomi-daisy"},
		{"explicit port", MatchInput{Port: "samsung-jflte", Codename: "daisy"}, "samsung-jflte"},
		{"unique vid", MatchInput{USBVID: "04e8"}, "samsung-jflte"},
		{"unknown", MatchInput{Codename: "pixel"}, ""},
		{"ambiguous vid", MatchInput{USBVID: "2717", Codename: "nope"}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := cat.Match(tc.in)
			if tc.want == "" {
				if got != nil {
					t.Fatalf("Match(%+v) = %s, want nil", tc.in, got.Port)
				}
				return
			}
			if got == nil || got.Port != tc.want {
				t.Fatalf("Match(%+v) = %v, want %s", tc.in, got, tc.want)
			}
		})
	}
}

func TestParseCatalogRejectsDuplicates(t *testing.T) {
	dup := testDevicesTOML + "\n[[device]]\nport = \"xiaomi-daisy\"\nname = \"dup\"\n"
	if _, err := ParseCatalog([]byte(dup)); err == nil {
		t.Fatal("expected duplicate port error")
	}
}

func TestMinisignVerify(t *testing.T) {
	key := newTestKey(t)
	data := []byte("hello signed world")
	sigText := key.sign(data, "timestamp:0\tfile:test")

	sig, err := ParseSignature(sigText)
	if err != nil {
		t.Fatalf("ParseSignature: %v", err)
	}
	if err := key.pub.VerifyBytes(data, sig); err != nil {
		t.Fatalf("VerifyBytes: %v", err)
	}
	if err := key.pub.VerifyBytes([]byte("tampered"), sig); err == nil {
		t.Fatal("expected tampered data to fail verification")
	}
	// Tampering with the trusted comment breaks the global signature.
	badSig, err := ParseSignature(strings.Replace(sigText, "timestamp:0", "timestamp:9", 1))
	if err != nil {
		t.Fatalf("ParseSignature(tampered comment): %v", err)
	}
	if err := key.pub.VerifyBytes(data, badSig); err == nil {
		t.Fatal("expected tampered trusted comment to fail")
	}
	// A different key id must fail before the Ed25519 check.
	other := newTestKeyFromSeed(t, "other-key")
	other.pub.KeyID[0] ^= 0xff
	if err := other.pub.VerifyBytes(data, sig); err == nil {
		t.Fatal("expected key id mismatch to fail")
	}
	if len(key.pub.Fingerprint()) != 16 || strings.ToUpper(key.pub.Fingerprint()) != key.pub.Fingerprint() {
		t.Fatalf("fingerprint = %q", key.pub.Fingerprint())
	}
}

func TestParseSignatureRejectsLegacyAlg(t *testing.T) {
	key := newTestKey(t)
	sigText := key.sign([]byte("x"), "c")
	lines := strings.Split(sigText, "\n")
	raw, _ := base64.StdEncoding.DecodeString(lines[1])
	binary.LittleEndian.PutUint16(raw[0:2], miniSignAlgHashed)
	lines[1] = base64.StdEncoding.EncodeToString(raw)
	if _, err := ParseSignature(strings.Join(lines, "\n")); err == nil {
		t.Fatal("expected legacy ED algorithm to be rejected")
	}
}

func serveSigned(t *testing.T, key *testKey, files map[string][]byte) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	for name, data := range files {
		name := name
		data := data
		mux.HandleFunc("/"+name, func(w http.ResponseWriter, r *http.Request) {
			w.Write(data)
		})
		mux.HandleFunc("/"+name+".sig", func(w http.ResponseWriter, r *http.Request) {
			w.Write([]byte(key.sign(data, "test:"+name)))
		})
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestClientRefreshCacheFallback(t *testing.T) {
	key := newTestKey(t)
	srv := serveSigned(t, key, map[string][]byte{"edge/devices.toml": []byte(testDevicesTOML)})
	cache := t.TempDir()
	c, err := New(Options{BaseURL: srv.URL, Channel: "edge", CacheDir: cache, PubKeyPath: key.pubPath})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	cat, err := c.Refresh(context.Background())
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if len(cat.Devices) != 3 {
		t.Fatalf("devices = %d", len(cat.Devices))
	}
	st := c.Status()
	if st.Source != "network" || st.Devices != 3 || st.Error != "" {
		t.Fatalf("status = %+v", st)
	}

	// Stop the server; a fresh client pointed at the dead URL must fall back
	// to the verified cache and surface the network error in Status.
	srv.Close()
	c2, err := New(Options{BaseURL: srv.URL, Channel: "edge", CacheDir: cache, PubKeyPath: key.pubPath})
	if err != nil {
		t.Fatalf("New(cached): %v", err)
	}
	if cached, err := c2.CachedCatalog(); err != nil || len(cached.Devices) != 3 {
		t.Fatalf("startup cache: %v %v", cached, err)
	}
	cat2, err := c2.Refresh(context.Background())
	if err != nil {
		t.Fatalf("Refresh(cached): %v", err)
	}
	if len(cat2.Devices) != 3 {
		t.Fatalf("cached devices = %d", len(cat2.Devices))
	}
	st2 := c2.Status()
	if st2.Source != "cache" || st2.Error == "" {
		t.Fatalf("cached status = %+v", st2)
	}

	// Corrupt the cached catalog; fallback must now fail closed.
	cacheFile := filepath.Join(cache, "edge", "signed", "devices.toml")
	if err := os.WriteFile(cacheFile, []byte(testDevicesTOML+"\n# tampered\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c3, _ := New(Options{BaseURL: srv.URL, Channel: "edge", CacheDir: cache, PubKeyPath: key.pubPath})
	if _, err := c3.CachedCatalog(); err == nil {
		t.Fatal("startup accepted tampered cache")
	}
	if _, err := c3.Refresh(context.Background()); err == nil {
		t.Fatal("expected tampered cache to fail")
	}
}

func TestClientRejectsBadSignature(t *testing.T) {
	key := newTestKey(t)
	other := newTestKeyFromSeed(t, "wrong-key")
	// Serve data signed by a different key.
	srv := serveSigned(t, other, map[string][]byte{"edge/devices.toml": []byte(testDevicesTOML)})
	c, err := New(Options{BaseURL: srv.URL, Channel: "edge", CacheDir: t.TempDir(), PubKeyPath: key.pubPath})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Refresh(context.Background()); err == nil {
		t.Fatal("expected signature verification failure")
	}
}

func TestFlavorIndexUsesRootBlueprintPath(t *testing.T) {
	key := newTestKey(t)
	index := []byte(`schema = 1

[[flavor]]
id = "arch"
name = "Arch"

[[flavor]]
id = "debian"
name = "Debian"
`)
	srv := serveSigned(t, key, map[string][]byte{"blueprints/edge/index.toml": index})
	cache := t.TempDir()
	c, err := New(Options{BaseURL: srv.URL, Channel: "edge", CacheDir: cache, PubKeyPath: key.pubPath})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	idx, err := c.FlavorIndex(context.Background())
	if err != nil {
		t.Fatalf("FlavorIndex: %v", err)
	}
	if len(idx.Flavors) != 2 || idx.Find("arch") == nil {
		t.Fatalf("flavors = %+v", idx.Flavors)
	}

	// A fresh client must reuse the verified cache when the network is gone.
	srv.Close()
	c2, err := New(Options{BaseURL: srv.URL, Channel: "edge", CacheDir: cache, PubKeyPath: key.pubPath})
	if err != nil {
		t.Fatalf("New(cached): %v", err)
	}
	idx2, err := c2.FlavorIndex(context.Background())
	if err != nil {
		t.Fatalf("FlavorIndex(cached): %v", err)
	}
	if len(idx2.Flavors) != 2 {
		t.Fatalf("cached flavors = %+v", idx2.Flavors)
	}
}

func TestImageIndexResolveAndEnsure(t *testing.T) {
	key := newTestKey(t)
	imgBytes := []byte("fake recovery image payload")
	sum := sha256.Sum256(imgBytes)
	hexSum := hex.EncodeToString(sum[:])
	index := fmt.Sprintf(`schema = 1

[[image]]
kind = "prp"
device = "xiaomi-daisy"
version = "0.0.9-1"
arch = "aarch64"
file = "prp/xiaomi-daisy/0.0.9-1/prp-xiaomi-daisy-recovery.img"
sha256 = "%s"
size = %d
package = "prp-xiaomi-daisy-0.0.9-1"
package_sha256 = "%s"

[[image]]
kind = "prp"
device = "xiaomi-daisy"
version = "0.0.10-1"
arch = "aarch64"
file = "prp/xiaomi-daisy/0.0.10-1/prp-xiaomi-daisy-recovery.img"
sha256 = "%s"
size = %d
package = "prp-xiaomi-daisy-0.0.10-1"
package_sha256 = "%s"
`, hexSum, len(imgBytes), hexSum, hexSum, len(imgBytes), hexSum)

	idx, err := ParseImageIndex([]byte(index))
	if err != nil {
		t.Fatalf("ParseImageIndex: %v", err)
	}
	resolved, err := idx.Resolve("prp", "xiaomi-daisy", "aarch64")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if resolved.Version != "0.0.10-1" {
		t.Fatalf("resolved version = %s, want 0.0.10-1", resolved.Version)
	}
	if _, err := idx.Resolve("prp", "xiaomi-daisy", "armv7"); err == nil {
		t.Fatal("expected arch mismatch error")
	}

	files := map[string][]byte{
		"edge/images/index.toml":       []byte(index),
		"edge/images/" + resolved.File: imgBytes,
	}
	srv := serveSigned(t, key, files)
	c, err := New(Options{BaseURL: srv.URL, Channel: "edge", CacheDir: t.TempDir(), PubKeyPath: key.pubPath})
	if err != nil {
		t.Fatal(err)
	}
	var progressCalls int
	var lastDone, lastTotal int64
	gotImg, local, err := c.EnsureDeviceImage(context.Background(), "prp", "xiaomi-daisy", "aarch64", func(d, total int64) {
		progressCalls++
		lastDone, lastTotal = d, total
	})
	if err != nil {
		t.Fatalf("EnsureDeviceImage: %v", err)
	}
	if gotImg.Version != "0.0.10-1" {
		t.Fatalf("version = %s", gotImg.Version)
	}
	if progressCalls == 0 || lastDone != lastTotal || lastTotal != int64(len(imgBytes)) {
		t.Fatalf("progress: calls=%d done=%d total=%d", progressCalls, lastDone, lastTotal)
	}
	data, err := os.ReadFile(local)
	if err != nil {
		t.Fatalf("read cached image: %v", err)
	}
	if string(data) != string(imgBytes) {
		t.Fatal("cached image content mismatch")
	}
	if err := c.VerifyCachedImage(*gotImg, local); err != nil {
		t.Fatalf("VerifyCachedImage: %v", err)
	}
	// Second call hits the cache.
	if _, err := c.EnsureImage(context.Background(), *gotImg, nil); err != nil {
		t.Fatalf("EnsureImage(cached): %v", err)
	}

	// A bad sha256 in the index must refuse the download.
	gotImg.SHA256 = strings.Repeat("0", 64)
	badCache := t.TempDir()
	cBad, _ := New(Options{BaseURL: srv.URL, Channel: "edge", CacheDir: badCache, PubKeyPath: key.pubPath})
	if _, err := cBad.EnsureImage(context.Background(), *gotImg, nil); err == nil {
		t.Fatal("expected sha256 mismatch failure")
	}
}

func TestFlavorIndex(t *testing.T) {
	idx, err := ParseFlavorIndex([]byte(`schema = 1

[[flavor]]
id = "arch"
name = "Arch"

[[flavor]]
id = "debian"
name = "Debian"
`))
	if err != nil {
		t.Fatalf("ParseFlavorIndex: %v", err)
	}
	if len(idx.Flavors) != 2 || idx.Find("ARCH") == nil || idx.Find("arch").Name != "Arch" {
		t.Fatalf("flavors = %+v", idx.Flavors)
	}
	if idx.Find("missing") != nil {
		t.Fatal("Find(missing) != nil")
	}
}

func TestCompareVersions(t *testing.T) {
	if CompareVersions("0.0.10-1", "0.0.9-1") <= 0 {
		t.Fatal("0.0.10-1 should sort after 0.0.9-1")
	}
	if CompareVersions("1.0", "1.0") != 0 {
		t.Fatal("equal versions compared non-zero")
	}
	if CompareVersions("1.2", "1.10") >= 0 {
		t.Fatal("1.2 should sort before 1.10")
	}
}

type imageTransport func(*http.Request) (*http.Response, error)

func (f imageTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRefreshImageIndex(t *testing.T) {
	key := newTestKey(t)
	version := "0.0.45-1"
	transport := imageTransport(func(r *http.Request) (*http.Response, error) {
		if version == "" {
			return nil, fmt.Errorf("offline")
		}
		data := fmt.Sprintf("[[image]]\nkind='prp'\ndevice='xiaomi-daisy'\nversion='%s'\narch='aarch64'\nfile='recovery.img'\nsha256='test'\n", version)
		rr := httptest.NewRecorder()
		switch r.URL.Path {
		case "/edge/images/index.toml":
			rr.WriteString(data)
		case "/edge/images/index.toml.sig":
			rr.WriteString(key.sign([]byte(data), "test"))
		default:
			t.Fatalf("unexpected request %s", r.URL)
		}
		return rr.Result(), nil
	})
	c, err := New(Options{HTTPClient: &http.Client{Transport: transport}, CacheDir: t.TempDir(), PubKeyPath: key.pubPath, Channel: "edge"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	old, err := c.ImageIndex(ctx)
	if err != nil || old.Images[0].Version != version {
		t.Fatal(old, err)
	}
	version = "0.0.47-1"
	for _, want := range []string{"network", "cache"} {
		idx, source, err := c.RefreshImageIndex(ctx)
		if err != nil || source != want || idx.Images[0].Version != "0.0.47-1" {
			t.Fatal(idx, source, err)
		}
		cached, err := c.ImageIndex(ctx)
		if err != nil || cached != idx {
			t.Fatal(cached, err)
		}
		version = ""
	}
}
