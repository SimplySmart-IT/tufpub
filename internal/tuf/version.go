package tuf

import (
	"regexp"
	"strconv"
)

// Version is an extension version: MAJOR.MINOR.PATCH, optionally followed by a
// pre-release stage. The stage is alpha, beta or rc with an optional number
// and is separated by "-" or ".": 1.0.0-rc1, 1.0.0-rc.1 and 1.0.0.rc1 are the
// same version. Other forms are rejected so that this tool and Joomla
// (PHP's version_compare) always order versions the same way.
type Version struct {
	Major, Minor, Patch int
	stage, stageNum     int // stage: 0 alpha, 1 beta, 2 rc, 3 stable
}

var versionPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:[-.](alpha|beta|rc)\.?(0|[1-9][0-9]*)?)?$`)

var stages = map[string]int{"alpha": 0, "beta": 1, "rc": 2, "": 3}

// ParseVersion parses s; ok is false if s is not an accepted version.
func ParseVersion(s string) (v Version, ok bool) {
	m := versionPattern.FindStringSubmatch(s)
	if m == nil {
		return v, false
	}
	v.Major, _ = strconv.Atoi(m[1])
	v.Minor, _ = strconv.Atoi(m[2])
	v.Patch, _ = strconv.Atoi(m[3])
	v.stage = stages[m[4]]
	v.stageNum, _ = strconv.Atoi(m[5])
	return v, true
}

// Stability is Joomla's name for the stage of v: alpha, beta, rc or stable.
func (v Version) Stability() string {
	return [...]string{"alpha", "beta", "rc", "stable"}[v.stage]
}

// PreRelease reports whether v is an alpha, beta or release candidate.
func (v Version) PreRelease() bool { return v.stage < stages[""] }

// Compare returns -1, 0 or 1 if v is older than, equal to or newer than w.
func (v Version) Compare(w Version) int {
	a := [5]int{v.Major, v.Minor, v.Patch, v.stage, v.stageNum}
	b := [5]int{w.Major, w.Minor, w.Patch, w.stage, w.stageNum}
	for i := range a {
		if a[i] != b[i] {
			if a[i] < b[i] {
				return -1
			}
			return 1
		}
	}
	return 0
}

func validVersion(s string) bool {
	_, ok := ParseVersion(s)
	return ok
}
