package builder

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"peacock/internal/manifest"
)

// Keep Kbuild's working tree separate from the disposable package staging
// directory. Only the build environment writes the retained tree. In particular
// the host must never copy files through links left by a previous build.
func kernelDriver(dir string, pkg *manifest.Package, plan *buildPlan, clean bool) (string, error) {
	h := sha256.New()
	checksum := plan.SourceChecksum
	snapshot := ""
	if plan.Checkout && pkg.Build.Patches == "" && pkg.Build.Strip == "" {
		snapshot = filepath.Base(plan.SourceURL)
		checksum = ""
	}
	fmt.Fprintf(h, "%s\x00%s\x00%s\x00%s\x00%s\n", plan.SourceURL, checksum, plan.CrossCompile, plan.TargetArch, plan.ChrootArch)
	config := map[string]bool{}
	var refresh strings.Builder
	for _, name := range []string{pkg.Build.KernelConfig, pkg.Build.PRPKernelConfig} {
		if name == "" {
			continue
		}
		if filepath.Base(name) != name || strings.HasPrefix(name, ".") {
			return "", fmt.Errorf("invalid kernel config file %q", name)
		}
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			return "", err
		}
		config[name] = true
		fmt.Fprintf(&refresh, "cp -- \"$input\"/%s .\n", shQuote(name))
	}
	// Config changes are tracked by Kbuild. Source, patch, driver and toolchain
	// changes invalidate preparation. Include unpinned local tarballs by content.
	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if config[rel] || rel == snapshot {
			return nil
		}
		fmt.Fprintf(h, "%q %d\n", rel, info.Size())
		if hasArchiveExt(rel) && plan.SourceChecksum != "" {
			return nil
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = io.Copy(h, f)
		return err
	})
	if err != nil {
		return "", err
	}
	if snapshot != "" {
		update, err := checkoutChanges(dir, snapshot, h)
		if err != nil {
			return "", err
		}
		refresh.WriteString(update)
	}
	reset := ""
	if clean {
		reset = "rm -rf -- \"$tree\""
	}
	return fmt.Sprintf(`set -eu
input="$PWD"
tree="$input.kbuild"
key=%x
%s
if [ ! -L "$tree" ] && [ "$(cat "$tree/.prepared" 2>/dev/null || :)" = "$key" ]; then
  echo "Reusing Kbuild tree $tree"
  cd "$tree"
  %s
  export PEACOCK_PREPARED=1
else
  rm -rf -- "$tree"
  mkdir "$tree"
  cp -a "$input/." "$tree/"
  cd "$tree"
  export PEACOCK_PREPARED=0
fi
rm -rf stage stage-prp
export PEACOCK_INCREMENTAL=1 PEACOCK_PREPARE_KEY="$key"
/bin/sh ./peacock-build.sh
mv stage "$input/"
if [ -d stage-prp ]; then mv stage-prp "$input/"; fi
`, h.Sum(nil), reset, refresh.String()), nil
}

// Hash the checkout's file list and links into the preparation key. Added,
// deleted or renamed files force a clean prepare. For edits to regular files,
// give tar only the changed paths and refresh their mtimes for Kbuild, even
// when the checkout contains backdated files. Never write to the checkout.
func checkoutChanges(dir, archive string, key io.Writer) (string, error) {
	f, err := os.Open(filepath.Join(dir, archive))
	if err != nil {
		return "", err
	}
	defer f.Close()
	prev := map[string]string{}
	root, err := os.OpenRoot(filepath.Dir(dir))
	if err != nil {
		return "", err
	}
	defer root.Close()
	if data, err := root.ReadFile(filepath.Base(dir) + ".kbuild/.checkout.json"); err == nil {
		if err = json.Unmarshal(data, &prev); err != nil {
			prev = nil
		}
	}
	hashes := map[string]string{}
	var changed strings.Builder
	tr := tar.NewReader(f)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
		if !filepath.IsLocal(hdr.Name) {
			return "", fmt.Errorf("unexpected source path %q", hdr.Name)
		}
		fmt.Fprintf(key, "%q %d %d %q\n", hdr.Name, hdr.Mode, hdr.Typeflag, hdr.Linkname)
		if !hdr.FileInfo().Mode().IsRegular() {
			continue
		}
		sum := sha256.New()
		if _, err := io.Copy(sum, tr); err != nil {
			return "", err
		}
		digest := fmt.Sprintf("%x", sum.Sum(nil))
		hashes[hdr.Name] = digest
		if prev[hdr.Name] != digest {
			changed.WriteString(hdr.Name)
			changed.WriteByte(0)
		}
	}
	data, err := json.Marshal(hashes)
	if err != nil {
		return "", err
	}
	if err = os.WriteFile(filepath.Join(dir, ".checkout.json"), data, 0644); err != nil {
		return "", err
	}
	if err = os.WriteFile(filepath.Join(dir, ".changes"), []byte(changed.String()), 0644); err != nil {
		return "", err
	}
	return `rm -f .prepared
if [ -s "$input/.changes" ]; then
  tar --touch --strip-components=1 -xf "$input"/` + shQuote(archive) + ` --null -T "$input/.changes"
fi
cp "$input/.checkout.json" .
`, nil
}
