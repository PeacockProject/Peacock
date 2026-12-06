package native

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"peacock/internal/manifest"
	"peacock/internal/runner"
)

// versionCheck is one comparison from a [native.constraints] requirement.
type versionCheck struct {
	op      string
	version string
}

// parseConstraint parses a comma-separated comparison list such as
// ">=48,<49". A bare version means equality. All comparisons must hold.
func parseConstraint(spec string) ([]versionCheck, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return nil, fmt.Errorf("empty version constraint")
	}
	parts := strings.Split(spec, ",")
	checks := make([]versionCheck, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			return nil, fmt.Errorf("empty comparison in %q", spec)
		}
		op := ""
		switch {
		case strings.HasPrefix(part, ">="), strings.HasPrefix(part, "<="),
			strings.HasPrefix(part, "=="), strings.HasPrefix(part, "!="):
			op = part[:2]
		case strings.HasPrefix(part, ">"), strings.HasPrefix(part, "<"),
			strings.HasPrefix(part, "="):
			op = part[:1]
		}
		version := strings.TrimSpace(strings.TrimPrefix(part, op))
		if op == "" {
			op = "="
		}
		if version == "" {
			return nil, fmt.Errorf("missing version in %q", part)
		}
		for i := 0; i < len(version); i++ {
			c := version[i]
			if !isVersionAlnum(c) && !strings.ContainsRune(".:_+-~", rune(c)) {
				return nil, fmt.Errorf("invalid version %q in %q", version, part)
			}
		}
		checks = append(checks, versionCheck{op: op, version: version})
	}
	return checks, nil
}

// satisfies reports whether version meets this comparison.
func (c versionCheck) satisfies(version string) bool {
	cmp := compareVersions(version, c.version)
	switch c.op {
	case "=", "==":
		return cmp == 0
	case "!=":
		return cmp != 0
	case ">":
		return cmp > 0
	case ">=":
		return cmp >= 0
	case "<":
		return cmp < 0
	case "<=":
		return cmp <= 0
	default:
		return false
	}
}

// compareVersions orders two distro versions. It follows rpm's segment
// rules (numeric runs compared numerically, alphabetic runs lexically, "~"
// sorting before everything), which also handles the shapes used by
// Debian, Alpine and xbps for the versions ports constrain.
func compareVersions(a, b string) int {
	ae, av := splitVersionEpoch(a)
	be, bv := splitVersionEpoch(b)
	if ae != be {
		if ae < be {
			return -1
		}
		return 1
	}
	return compareVersionSegments(av, bv)
}

// splitVersionEpoch splits an optional numeric epoch prefix ("1:2.3").
func splitVersionEpoch(v string) (uint64, string) {
	i := 0
	for i < len(v) && v[i] >= '0' && v[i] <= '9' {
		i++
	}
	if i > 0 && i < len(v) && v[i] == ':' {
		if epoch, err := strconv.ParseUint(v[:i], 10, 64); err == nil {
			return epoch, v[i+1:]
		}
	}
	return 0, v
}

func compareVersionSegments(a, b string) int {
	i, j := 0, 0
	for i < len(a) || j < len(b) {
		// Separators carry no ordering; "~" is handled explicitly.
		for i < len(a) && !isVersionAlnum(a[i]) && a[i] != '~' {
			i++
		}
		for j < len(b) && !isVersionAlnum(b[j]) && b[j] != '~' {
			j++
		}

		aTilde := i < len(a) && a[i] == '~'
		bTilde := j < len(b) && b[j] == '~'
		if aTilde || bTilde {
			switch {
			case aTilde && !bTilde:
				return -1
			case !aTilde && bTilde:
				return 1
			default:
				i++
				j++
				continue
			}
		}
		if i >= len(a) || j >= len(b) {
			break
		}

		aNumeric := isVersionDigit(a[i])
		bNumeric := isVersionDigit(b[j])
		if aNumeric != bNumeric {
			// Numeric segments sort after alphabetic ones, matching rpm.
			if aNumeric {
				return 1
			}
			return -1
		}

		si, sj := i, j
		if aNumeric {
			for i < len(a) && isVersionDigit(a[i]) {
				i++
			}
			for j < len(b) && isVersionDigit(b[j]) {
				j++
			}
			as := strings.TrimLeft(a[si:i], "0")
			bs := strings.TrimLeft(b[sj:j], "0")
			if len(as) != len(bs) {
				if len(as) < len(bs) {
					return -1
				}
				return 1
			}
			if as != bs {
				if as < bs {
					return -1
				}
				return 1
			}
			continue
		}

		for i < len(a) && isVersionAlpha(a[i]) {
			i++
		}
		for j < len(b) && isVersionAlpha(b[j]) {
			j++
		}
		as, bs := a[si:i], b[sj:j]
		if as != bs {
			if as < bs {
				return -1
			}
			return 1
		}
	}

	// One side has more segments. A remaining tilde marks a pre-release,
	// so it sorts before the shorter version; any other content is newer.
	if i < len(a) {
		for ; i < len(a); i++ {
			if a[i] == '~' {
				return -1
			}
			if isVersionAlnum(a[i]) {
				return 1
			}
		}
	}
	if j < len(b) {
		for ; j < len(b); j++ {
			if b[j] == '~' {
				return 1
			}
			if isVersionAlnum(b[j]) {
				return -1
			}
		}
	}
	return 0
}

func isVersionDigit(c byte) bool { return c >= '0' && c <= '9' }

func isVersionAlpha(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

func isVersionAlnum(c byte) bool { return isVersionDigit(c) || isVersionAlpha(c) }

// packageVersionResolver reports a package's version and where the version
// came from ("installed" or "repository").
type packageVersionResolver func(name string) (version, source string, err error)

// CheckConstraints enforces the [native.constraints] entries that apply to
// c.Flavor against root. It runs after build dependencies have been
// installed, so the package manager's repository data is current and the
// check sees the same package set the build will use. A package that is
// neither installed nor available fails the build.
func CheckConstraints(root string, c Conventions, pkg *manifest.Package) error {
	if err := ValidateConstraints(pkg, c.Flavor); err != nil {
		return err
	}
	cons := pkg.ConstraintsFor(c.Flavor)
	if len(cons) == 0 {
		return nil
	}
	runner.Logf("Checking %d native constraint(s) for %s against %s\n", len(cons), c.Flavor, root)
	resolve := func(name string) (string, string, error) {
		version, source, err := lookupPackageVersion(root, c, name)
		if err == nil {
			runner.Logf("Native constraint source: %s resolves to %s (%s)\n", name, version, source)
		}
		return version, source, err
	}
	if err := checkConstraints(cons, resolve); err != nil {
		return fmt.Errorf("native constraints for %s: %w", c.Flavor, err)
	}
	return nil
}

// ValidateConstraints checks constraint syntax and flavor names without
// touching a rootfs. The CLI calls it while loading a package so a typo
// fails before a long rootfs setup.
func ValidateConstraints(pkg *manifest.Package, flavor string) error {
	if pkg == nil {
		return nil
	}
	for key := range pkg.Native.Constraints {
		if key == "*" || IsValidFlavor(key) {
			continue
		}
		return fmt.Errorf("unknown flavor %q in [native.constraints] (valid: * or %s)",
			key, strings.Join(ValidFlavors, ", "))
	}
	cons := pkg.ConstraintsFor(flavor)
	if len(cons) == 0 {
		return nil
	}
	for name, spec := range cons {
		if err := validateConstraintName(name); err != nil {
			return err
		}
		if _, err := parseConstraint(spec); err != nil {
			return fmt.Errorf("invalid [native.constraints] for %s: %w", name, err)
		}
	}
	return nil
}

func validateConstraintName(name string) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("[native.constraints] has an empty package name")
	}
	if strings.ContainsAny(name, " \t\r\n,<>=!/") {
		return fmt.Errorf("invalid package name %q in [native.constraints]", name)
	}
	return nil
}

// checkConstraints applies every requirement through resolve. It is
// separate from CheckConstraints so tests can feed versions directly.
func checkConstraints(cons map[string]string, resolve packageVersionResolver) error {
	names := make([]string, 0, len(cons))
	for name := range cons {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		if err := validateConstraintName(name); err != nil {
			return err
		}
		spec := cons[name]
		checks, err := parseConstraint(spec)
		if err != nil {
			return fmt.Errorf("invalid [native.constraints] for %s: %w", name, err)
		}
		version, source, err := resolve(name)
		if err != nil {
			return fmt.Errorf("cannot check %s %q: %w", name, spec, err)
		}
		if version == "" {
			return fmt.Errorf("cannot check %s %q: the package manager reported no version", name, spec)
		}
		for _, check := range checks {
			if !check.satisfies(version) {
				return fmt.Errorf("%s %s is not satisfied: %s provides %s",
					name, spec, source, version)
			}
		}
	}
	return nil
}

// FormatConstraints renders a constraint set deterministically for logs.
func FormatConstraints(cons map[string]string) string {
	names := make([]string, 0, len(cons))
	for name := range cons {
		names = append(names, name)
	}
	sort.Strings(names)
	parts := make([]string, 0, len(names))
	for _, name := range names {
		parts = append(parts, name+" "+cons[name])
	}
	return strings.Join(parts, ", ")
}

// lookupPackageVersion asks the flavor's package manager for a version,
// preferring the installed package and falling back to the repository.
func lookupPackageVersion(root string, c Conventions, name string) (string, string, error) {
	switch c.PackageManager {
	case "xbps":
		return xbpsPackageVersion(root, name)
	case "pacman":
		return pacmanPackageVersion(root, name)
	case "apk":
		return apkPackageVersion(root, name)
	case "apt":
		return aptPackageVersion(root, name)
	case "zypper":
		return zypperPackageVersion(root, name)
	case "dnf":
		return dnfPackageVersion(root, name)
	default:
		return "", "", fmt.Errorf("cannot query %s packages: unsupported package manager %q",
			c.Flavor, c.PackageManager)
	}
}

func xbpsPackageVersion(root, name string) (string, string, error) {
	if out, err := chrootOutput(root, "xbps-query -p pkgver "+shellQuote(name)); err == nil {
		if version := xbpsVersion(name, out); version != "" {
			return version, "installed", nil
		}
	}
	if out, err := chrootOutput(root, "xbps-query -R -p pkgver "+shellQuote(name)); err == nil {
		if version := xbpsVersion(name, out); version != "" {
			return version, "repository", nil
		}
	}
	return "", "", fmt.Errorf("package %q is not installed and not present in the configured repositories", name)
}

// xbpsVersion parses xbps-query's "name-version" output and picks the
// highest version when several repositories answer.
func xbpsVersion(name, out string) string {
	best := ""
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, name+"-") {
			line = strings.TrimPrefix(line, name+"-")
		}
		if line == "" || strings.ContainsAny(line, " \t") {
			continue
		}
		if best == "" || compareVersions(line, best) > 0 {
			best = line
		}
	}
	return best
}

func pacmanPackageVersion(root, name string) (string, string, error) {
	if out, err := chrootOutput(root, "pacman -Q "+shellQuote(name)); err == nil {
		if fields := strings.Fields(out); len(fields) >= 2 {
			return fields[1], "installed", nil
		}
	}
	if out, err := chrootOutput(root, "pacman -Si "+shellQuote(name)); err == nil {
		if version := colonField(out, "Version"); version != "" {
			return version, "repository", nil
		}
	}
	return "", "", fmt.Errorf("package %q is not installed and not present in the configured repositories", name)
}

func apkPackageVersion(root, name string) (string, string, error) {
	if _, err := chrootOutput(root, "apk info -e "+shellQuote(name)); err == nil {
		if out, err := chrootOutput(root, "apk info -v "+shellQuote(name)); err == nil {
			if version := apkInstalledVersion(name, out); version != "" {
				return version, "installed", nil
			}
		}
	}
	// apk add --no-cache does not persist an index, so refresh it before
	// asking the solver. A failure here is reported by the lookup below.
	_, _ = chrootOutput(root, "apk update -q")
	if out, err := chrootOutput(root, "apk policy "+shellQuote(name)); err == nil {
		if version := apkPolicyVersion(out); version != "" {
			return version, "repository", nil
		}
	}
	return "", "", fmt.Errorf("package %q is not installed and not present in the configured repositories", name)
}

func apkInstalledVersion(name, out string) string {
	best := ""
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.ContainsAny(line, " \t") {
			continue
		}
		prefix := name + "-"
		if !strings.HasPrefix(line, prefix) {
			continue
		}
		version := strings.TrimPrefix(line, prefix)
		if best == "" || compareVersions(version, best) > 0 {
			best = version
		}
	}
	return best
}

func apkPolicyVersion(out string) string {
	best := ""
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasSuffix(line, ":") {
			continue
		}
		version := strings.TrimSpace(strings.TrimSuffix(line, ":"))
		if version == "" || strings.ContainsAny(version, " \t") {
			continue
		}
		if best == "" || compareVersions(version, best) > 0 {
			best = version
		}
	}
	return best
}

func aptPackageVersion(root, name string) (string, string, error) {
	if out, err := chrootOutput(root,
		"dpkg-query -W -f='${Status}\\t${Version}' "+shellQuote(name)); err == nil {
		fields := strings.SplitN(strings.TrimSpace(out), "\t", 2)
		if len(fields) == 2 && strings.Contains(fields[0], "installed") && fields[1] != "" {
			return fields[1], "installed", nil
		}
	}
	if out, err := chrootOutput(root, "apt-cache policy "+shellQuote(name)); err == nil {
		version := colonField(out, "Candidate")
		if version != "" && version != "(none)" {
			return version, "repository", nil
		}
	}
	return "", "", fmt.Errorf("package %q is not installed and not present in the configured repositories", name)
}

func zypperPackageVersion(root, name string) (string, string, error) {
	if out, err := chrootOutput(root,
		"rpm -q --qf '%{VERSION}-%{RELEASE}' "+shellQuote(name)); err == nil {
		if version := bestVersionText(out); version != "" {
			return version, "installed", nil
		}
	}
	if out, err := chrootOutput(root,
		"zypper --non-interactive --quiet info "+shellQuote(name)); err == nil {
		if version := colonField(out, "Version"); version != "" {
			return version, "repository", nil
		}
	}
	return "", "", fmt.Errorf("package %q is not installed and not present in the configured repositories", name)
}

func dnfPackageVersion(root, name string) (string, string, error) {
	if out, err := chrootOutput(root,
		"rpm -q --qf '%{VERSION}-%{RELEASE}' "+shellQuote(name)); err == nil {
		if version := bestVersionText(out); version != "" {
			return version, "installed", nil
		}
	}
	for _, query := range []string{
		"dnf -q repoquery --latest-limit=1 --qf '%{version}-%{release}' " + shellQuote(name),
		"dnf -q repoquery --available --qf '%{version}-%{release}' " + shellQuote(name),
	} {
		if out, err := chrootOutput(root, query); err == nil {
			if version := bestVersionText(out); version != "" {
				return version, "repository", nil
			}
		}
	}
	return "", "", fmt.Errorf("package %q is not installed and not present in the configured repositories", name)
}

// colonField returns the value of a "Key : value" line, as printed by
// pacman, apt-cache, zypper and similar tools.
func colonField(out, key string) string {
	for _, line := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if ok && strings.TrimSpace(k) == key {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func bestVersionText(out string) string {
	best := ""
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.ContainsAny(line, " \t") {
			continue
		}
		if best == "" || compareVersions(line, best) > 0 {
			best = line
		}
	}
	return best
}
