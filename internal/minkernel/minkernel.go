// minkernel/minkernel.go — MinKernel fastboot identity helpers.
//
// MinKernel stage0 reports different product strings per SoC family while
// running the same fastboot role:
//
//   - QCOM reports product "MinKernel" and serial "MinKernel-<codename-or-soc>".
//   - MTK ships the product typo "MimKermel23"; early builds put the raw
//     "OKAYMimKermel23" response on the wire, so host output may carry the
//     OKAY prefix too.
//
// Everything in the builder that needs to recognize MinKernel fastboot goes
// through these helpers so product checks, watcher state and flash stages
// agree on the accepted spellings.

package minkernel

import (
	"regexp"
	"strings"
)

// CanonicalProduct is the normalized product name reported by MinKernel.
const CanonicalProduct = "MinKernel"

var productLineRe = regexp.MustCompile(`(?im)(?:^|\s)product:\s*(\S+)`)

func normalizeProduct(raw string) string {
	p := strings.ToLower(strings.TrimSpace(raw))
	p = strings.TrimPrefix(p, "okay")
	return strings.TrimSpace(p)
}

// IsProduct reports whether raw is one of MinKernel's fastboot product
// spellings ("MinKernel", "MimKermel23", optionally prefixed with "OKAY").
func IsProduct(raw string) bool {
	switch normalizeProduct(raw) {
	case "minkernel", "mimkermel23":
		return true
	}
	return false
}

// IsQCOMProduct reports whether raw is the QCOM MinKernel product.
func IsQCOMProduct(raw string) bool {
	return normalizeProduct(raw) == "minkernel"
}

// IsMTKProduct reports whether raw is the shipped MTK MinKernel product typo.
func IsMTKProduct(raw string) bool {
	return normalizeProduct(raw) == "mimkermel23"
}

// IsSerial reports whether a fastboot serial belongs to MinKernel stage0.
func IsSerial(raw string) bool {
	s := strings.ToLower(strings.TrimSpace(raw))
	return s == "minkernel" || strings.HasPrefix(s, "minkernel-")
}

// SerialCodename returns the trailing identifier from a QCOM MinKernel serial
// (MinKernel-ginkgo -> ginkgo). It returns "" for other serials. The result is
// only a catalog match hint; callers still verify the matched catalog device.
func SerialCodename(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if !strings.HasPrefix(s, "minkernel-") {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(s, "minkernel-"))
}

// NormalizeProduct maps known MinKernel spellings to CanonicalProduct and
// returns any other product trimmed.
func NormalizeProduct(raw string) string {
	if IsProduct(raw) {
		return CanonicalProduct
	}
	return strings.TrimSpace(raw)
}

// ProductMatches reports whether an actual fastboot product satisfies a
// catalog require_product value. Empty requirements accept anything. Any two
// MinKernel spellings are equivalent, so a catalog requirement of "MinKernel"
// accepts the MTK typo as well.
func ProductMatches(require, actual string) bool {
	req := strings.TrimSpace(require)
	if req == "" {
		return true
	}
	act := strings.TrimSpace(actual)
	if IsProduct(req) && IsProduct(act) {
		return true
	}
	if act == "" {
		return false
	}
	return strings.HasPrefix(strings.ToLower(act), strings.ToLower(req)) ||
		strings.EqualFold(act, req)
}

// ParseFastbootProduct extracts the product value from `fastboot getvar
// product` output. It tolerates "(bootloader) " prefixes, CRLF, and raw MTK
// responses where the product token is printed without a "product:" key.
func ParseFastbootProduct(out string) string {
	if m := productLineRe.FindStringSubmatch(out); len(m) == 2 {
		return strings.TrimSpace(m[1])
	}
	for _, field := range strings.Fields(out) {
		token := strings.Trim(field, " \t\r\n:;()[]{}\"'")
		if IsProduct(token) {
			return token
		}
	}
	return ""
}
