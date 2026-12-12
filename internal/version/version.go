// Package version compares versions and version requirements by the rules of
// RubyGems (Gem::Version and Gem::Requirement), which box versions and
// required_version follow. These are not the rules of Semantic Versioning:
// a version may have any number of segments, any letter makes it a
// prerelease, and "-" means ".pre.".
package version

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// spaces is what Ruby treats as white space around a version.
const spaces = " \t\n\v\f\r"

var (
	validVersion = regexp.MustCompile(`^[0-9]+(\.[0-9a-zA-Z]+)*(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$`)
	segmentRuns  = regexp.MustCompile(`[0-9]+|[a-zA-Z]+`)

	// Both mirror Gem::Version#canonical_segments: zeros at the end, and the
	// first run of zeros in front of a letter, do not change the order.
	trailingZeros      = regexp.MustCompile(`([a-zA-Z.])[.0]+$`)
	zerosBeforeLetters = regexp.MustCompile(`(^|\.)[0.]+([a-zA-Z])`)
)

// Version is a parsed version. Compare versions with Compare, not with ==.
// The zero value is version 0.
type Version struct {
	text      string
	canonical []segment
}

// segment is one run of digits or of letters. Digits are kept as text without
// leading zeros, so that a number of any size can be compared.
type segment struct {
	text    string
	numeric bool
}

// Parse reads a version such as "1.2.3", "1.0.0.beta1" or "2.0-rc1". White
// space around it is ignored, and a blank string is version 0.
func Parse(s string) (Version, error) {
	text := strings.Trim(s, spaces)
	if text == "" {
		text = "0"
	}
	if !validVersion.MatchString(text) {
		return Version{}, fmt.Errorf("malformed version %q: want a number, then dot separated "+
			"letters or digits and an optional -suffix, such as 1.2.3, 1.0.0.beta1 or 2.0-rc1", s)
	}
	text = strings.ReplaceAll(text, "-", ".pre.")
	return Version{text: text, canonical: canonicalSegments(text)}, nil
}

// String returns the version as written, except that surrounding white space
// is removed and every "-" reads ".pre.".
func (v Version) String() string {
	if v.text == "" {
		return "0"
	}
	return v.text
}

// Prerelease reports whether the version contains a letter.
func (v Version) Prerelease() bool {
	return slices.ContainsFunc(v.canonical, func(s segment) bool { return !s.numeric })
}

// Compare returns -1 if v is older than o, 1 if v is newer, and 0 if they are
// equal. Missing segments count as zero, and letters sort before numbers, so
// 1.0 equals 1 and 1.0.a is older than 1.0.
func (v Version) Compare(o Version) int {
	a, b := v.canonical, o.canonical
	n := min(len(a), len(b))
	for i := range n {
		if c := compareSegment(a[i], b[i]); c != 0 {
			return c
		}
	}
	if len(a) > n {
		return compareExtra(a[n:])
	}
	return -compareExtra(b[n:])
}

// compareExtra orders a version that has further segments against one that
// has run out of them.
func compareExtra(rest []segment) int {
	for _, s := range rest {
		if !s.numeric {
			return -1
		}
		if s.text != "0" {
			return 1
		}
	}
	return 0
}

func compareSegment(a, b segment) int {
	switch {
	case a.numeric && b.numeric:
		// Without leading zeros the longer number is the larger one.
		return cmp.Or(cmp.Compare(len(a.text), len(b.text)), strings.Compare(a.text, b.text))
	case a.numeric:
		return 1
	case b.numeric:
		return -1
	default:
		return strings.Compare(a.text, b.text)
	}
}

// release is the version without its prerelease part: 1.2.b3 gives 1.2.
func (v Version) release() Version {
	if !v.Prerelease() {
		return v
	}
	return fromNumbers(v.numbers())
}

// bump is the first version that "~> v" excludes: 1.2.3 gives 1.3, and both
// 1.2 and 1 give 2.
func (v Version) bump() Version {
	n := v.numbers()
	if len(n) > 1 {
		n = n[:len(n)-1]
	}
	n[len(n)-1] = increment(n[len(n)-1])
	return fromNumbers(n)
}

// numbers returns the numeric segments in front of the first letter. A valid
// version starts with a digit, so there is always at least one.
func (v Version) numbers() []string {
	numbers := make([]string, 0, len(v.canonical)+1)
	for _, s := range partition(v.String()) {
		if !s.numeric {
			break
		}
		numbers = append(numbers, s.text)
	}
	return numbers
}

func fromNumbers(numbers []string) Version {
	text := strings.Join(numbers, ".")
	return Version{text: text, canonical: canonicalSegments(text)}
}

// increment adds one to a decimal number of any size.
func increment(number string) string {
	digits := []byte(number)
	for i := len(digits) - 1; i >= 0; i-- {
		if digits[i] != '9' {
			digits[i]++
			return string(digits)
		}
		digits[i] = '0'
	}
	return "1" + string(digits)
}

func canonicalSegments(text string) []segment {
	text = trailingZeros.ReplaceAllString(text, "${1}")
	if m := zerosBeforeLetters.FindStringSubmatchIndex(text); m != nil {
		// Keep what is before the zeros (m[3]) and the letter on (m[4]).
		text = text[:m[3]] + text[m[4]:]
	}
	return partition(text)
}

func partition(text string) []segment {
	runs := segmentRuns.FindAllString(text, -1)
	segments := make([]segment, len(runs))
	for i, run := range runs {
		if run[0] < '0' || run[0] > '9' {
			segments[i] = segment{text: run}
			continue
		}
		run = strings.TrimLeft(run, "0")
		if run == "" {
			run = "0"
		}
		segments[i] = segment{text: run, numeric: true}
	}
	return segments
}
