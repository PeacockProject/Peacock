package builder

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"peacock/internal/manifest"
	"testing"
)

func TestKernelIteration(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "kernel")
	pkg := new(manifest.Package)
	pkg.Build.KernelConfig = "config"
	plan := &buildPlan{}
	run := func(config, patch string, clean bool) string {
		t.Helper()
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(dir, 0755); err != nil {
			t.Fatal(err)
		}
		for name, content := range map[string]string{"config": config, "patch": patch, "peacock-build.sh": `set -e
if [ "$PEACOCK_PREPARED" = 0 ]; then echo "$PEACOCK_PREPARE_KEY" > .prepared; fi
test ! -e stage/stale
mkdir stage
if [ -f object ]; then printf warm >stage/result; else printf cold >stage/result; fi
cat config >>stage/result
touch object stage/stale
`} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0644); err != nil {
				t.Fatal(err)
			}
		}
		driver, err := kernelDriver(dir, pkg, plan, clean)
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("sh", "-c", driver)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s %v", out, err)
		}
		got, err := os.ReadFile(filepath.Join(dir, "stage/result"))
		if err != nil {
			t.Fatal(err)
		}
		return string(got)
	}
	for _, tc := range []struct {
		config, patch string
		clean         bool
		want          string
	}{{"a", "1", false, "colda"}, {"b", "1", false, "warmb"}, {"b", "2", false, "coldb"}, {"b", "2", true, "coldb"}} {
		if got := run(tc.config, tc.patch, tc.clean); got != tc.want {
			t.Fatalf("got %s want %s", got, tc.want)
		}
	}
}

func TestLocalKernelEdit(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "work")
	checkout := filepath.Join(root, "src")
	if err := os.Mkdir(checkout, 0755); err != nil {
		t.Fatal(err)
	}
	plan := &buildPlan{Checkout: true, SourceURL: "file:///local.tar"}
	for i, contents := range []string{"one", "two", "two"} {
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(checkout, "file.c"), []byte(contents), 0644); err != nil {
			t.Fatal(err)
		}
		if err := exec.Command("tar", "-cf", filepath.Join(dir, "local.tar"), "-C", checkout, ".").Run(); err != nil {
			t.Fatal(err)
		}
		script := `set -e
if [ "$PEACOCK_PREPARED" = 0 ]; then tar -xf local.tar --strip-components=1; fi
echo "$PEACOCK_PREPARE_KEY" > .prepared
mkdir stage
cat file.c >stage/src
if [ -f previous.o ]; then touch stage/warm; fi
touch previous.o`
		if err := os.WriteFile(filepath.Join(dir, "peacock-build.sh"), []byte(script), 0644); err != nil {
			t.Fatal(err)
		}
		driver, err := kernelDriver(dir, new(manifest.Package), plan, false)
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("sh", "-c", driver)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s %v", out, err)
		}
		got, err := os.ReadFile(filepath.Join(dir, "stage/src"))
		if err != nil || string(got) != contents {
			t.Fatalf("stale source %s %v", got, err)
		}
		if _, err := os.Stat(filepath.Join(dir, "stage/warm")); i != 0 && err != nil {
			t.Fatal("lost warm objects")
		}
	}
}

// Run the actual phase driver against a tiny Makefile. This uses a disposable
// test directory in place of a mounted chroot and needs no foreign toolchain.
type iterationEnv struct {
	stubEnv
	root string
}

func (e iterationEnv) WorkRootInEnv() string { return e.root }
func (e iterationEnv) PrepareBuildDir(name string) (string, error) {
	dir := filepath.Join(e.root, name)
	if err := os.RemoveAll(dir); err != nil {
		return "", err
	}
	return dir, os.Mkdir(dir, 0755)
}
func (e iterationEnv) Run(argv []string) error {
	out, err := exec.Command(argv[0], argv[1:]...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %w", out, err)
	}
	return nil
}

func TestKernelPhaseDriver(t *testing.T) {
	root, err := filepath.Abs("../../../peacock-ports")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(root, "lib/build/kernel.sh")); err != nil {
		t.Skip("requires sibling ports checkout")
	}
	t.Setenv("PEACOCK_PORTS_DIR", root)
	env := iterationEnv{root: t.TempDir()}
	pkg := new(manifest.Package)
	pkg.Package.Name = "linux-tiny"
	pkg.ManifestDir = t.TempDir()
	pkg.Build.KernelConfig = "config"
	pkg.Build.Type = "kernel"
	pkg.Build.TargetArch = "aarch64"
	pkg.Package.Version = "1"
	for file, contents := range map[string]string{
		"config":   "CONFIG_EXAMPLE=y\n",
		"build.sh": "kernel_dtb=qcom/test\nkernel_compress=gzip\n",
		"Makefile": `olddefconfig:
	@:
Image: hello.o
	mkdir -p arch/arm64/boot
	cp hello.o arch/arm64/boot/Image
qcom/test.dtb:
	mkdir -p arch/arm64/boot/dts/qcom
	echo DTB > arch/arm64/boot/dts/qcom/test.dtb
hello.o: hello.c
	echo built >> builds
	cc -c hello.c -o hello.o
`,
		"hello.c": "int main(void){return 0;}\n",
	} {
		if err = os.WriteFile(filepath.Join(pkg.ManifestDir, file), []byte(contents), 0644); err != nil {
			t.Fatal(err)
		}
	}
	b := &Builder{IncrementalKernel: true}
	plan := &buildPlan{UseNewModel: true, HasBuildSh: true, BuildType: "kernel", BuildName: "linux-tiny", TargetArch: "aarch64"}
	for iteration, clean := range []bool{false, false, true} {
		b.CleanKernel = clean
		dir, err := b.buildPackageInEnv(pkg, "aarch64", env, BuildOptions{}, plan)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = os.Stat(filepath.Join(dir, "stage/boot/zImage")); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(dir+".kbuild", "builds"))
		if err != nil || string(data) != "built\n" {
			t.Fatalf("unexpected compile log %s: %v", data, err)
		}
		marker := filepath.Join(dir+".kbuild", "retained")
		if _, err = os.Stat(marker); iteration == 1 && err != nil {
			t.Fatal("lost build tree between identical builds")
		}
		if _, err = os.Stat(marker); clean && err == nil {
			t.Fatal("clean retained old objects")
		}
		if err = os.WriteFile(marker, nil, 0644); err != nil {
			t.Fatal(err)
		}
	}
}
