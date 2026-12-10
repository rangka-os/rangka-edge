package update

import (
	"fmt"
	"strconv"
	"strings"
)

// Version is a semantic version: MAJOR.MINOR.PATCH with an optional -prerelease (build metadata after + ignored).
type Version struct {
	Major, Minor, Patch int
	Pre                 []string
}

// ParseVersion reads "1.2.3", "v1.2.3", "1.2.3-rc.1"; "rangka-edge 1.2.3" (as the heartbeat writes it) too.
func ParseVersion(s string) (Version, error) {
	t := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(s), "rangka-edge "))
	t = strings.TrimPrefix(t, "v")
	if i := strings.IndexByte(t, '+'); i >= 0 {
		t = t[:i]
	}
	core, pre, dash := strings.Cut(t, "-")
	if dash && pre == "" {
		return Version{}, fmt.Errorf("update: version %q has an empty pre-release part", s)
	}
	p := strings.Split(core, ".")
	if len(p) != 3 {
		return Version{}, fmt.Errorf("update: version %q is not MAJOR.MINOR.PATCH", s)
	}
	var v Version
	for i, dst := range []*int{&v.Major, &v.Minor, &v.Patch} {
		n, err := strconv.Atoi(p[i])
		if err != nil || n < 0 || (len(p[i]) > 1 && p[i][0] == '0') {
			return Version{}, fmt.Errorf("update: version %q is not MAJOR.MINOR.PATCH", s)
		}
		*dst = n
	}
	if pre != "" {
		v.Pre = strings.Split(pre, ".")
		for _, id := range v.Pre {
			if id == "" {
				return Version{}, fmt.Errorf("update: version %q has an empty pre-release part", s)
			}
		}
	}
	return v, nil
}

// Compare answers -1, 0 or 1 by semantic version precedence (1.0.0-rc.1 < 1.0.0).
func (a Version) Compare(b Version) int {
	for _, d := range [][2]int{{a.Major, b.Major}, {a.Minor, b.Minor}, {a.Patch, b.Patch}} {
		if d[0] != d[1] {
			return cmp(d[0], d[1])
		}
	}
	switch {
	case len(a.Pre) == 0 && len(b.Pre) == 0:
		return 0
	case len(a.Pre) == 0:
		return 1
	case len(b.Pre) == 0:
		return -1
	}
	for i := 0; i < len(a.Pre) && i < len(b.Pre); i++ {
		x, y := a.Pre[i], b.Pre[i]
		xn, xerr := strconv.Atoi(x)
		yn, yerr := strconv.Atoi(y)
		switch {
		case xerr == nil && yerr == nil:
			if xn != yn {
				return cmp(xn, yn)
			}
		case xerr == nil:
			return -1
		case yerr == nil:
			return 1
		case x != y:
			return strings.Compare(x, y)
		}
	}
	return cmp(len(a.Pre), len(b.Pre))
}

func cmp(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// Newer reports whether candidate is a later version than current. A current version that does not parse is an
// error: without knowing what runs, an update could be a downgrade.
func Newer(candidate, current string) (bool, error) {
	c, err := ParseVersion(candidate)
	if err != nil {
		return false, err
	}
	cur, err := ParseVersion(current)
	if err != nil {
		return false, fmt.Errorf("update: running version %q is not MAJOR.MINOR.PATCH, so no update can be checked against it", current)
	}
	return c.Compare(cur) > 0, nil
}
