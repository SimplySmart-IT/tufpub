package tuf

import "testing"

func TestParseVersion(t *testing.T) {
	good := []string{"1.0.0", "2.10.3", "1.0.0-rc1", "1.0.0-rc.1", "1.0.0.rc1", "1.0.0.rc.1", "1.0.0-beta.2", "1.0.0-alpha", "0.1.0"}
	bad := []string{"", "1.0", "1.0.0.1", "v1.0.0", "01.0.0", "1.0.0rc1", "1.0.0-dev", "1.0.0+build5", "1.0.0-rc1+b", "1.0.0-RC1", "1.0.0-rc01", "1.0.0-", "1.0.0-rc.1.2"}
	for _, s := range good {
		if !validVersion(s) {
			t.Errorf("%q should be accepted", s)
		}
	}
	for _, s := range bad {
		if validVersion(s) {
			t.Errorf("%q should be rejected", s)
		}
	}
}

func TestVersionOrder(t *testing.T) {
	// ascending; neighbours joined by "=" are the same version
	order := []string{"1.0.0-alpha", "1.0.0-alpha.1", "1.0.0-beta.2", "1.0.0-rc1=1.0.0.rc1=1.0.0-rc.1", "1.0.0.rc2", "1.0.0-rc.10", "1.0.0", "1.0.1-rc1", "1.0.1", "1.2.0", "1.10.0", "2.0.0"}
	var flat [][]Version
	for _, group := range order {
		var vs []Version
		start := 0
		for i := 0; i <= len(group); i++ {
			if i == len(group) || group[i] == '=' {
				v, ok := ParseVersion(group[start:i])
				if !ok {
					t.Fatalf("cannot parse %q", group[start:i])
				}
				vs = append(vs, v)
				start = i + 1
			}
		}
		flat = append(flat, vs)
	}
	for i, a := range flat {
		for j, b := range flat {
			want := 0
			if i < j {
				want = -1
			} else if i > j {
				want = 1
			}
			for _, x := range a {
				for _, y := range b {
					if got := x.Compare(y); got != want {
						t.Errorf("%s vs %s: got %d, want %d", order[i], order[j], got, want)
					}
				}
			}
		}
	}
	if v, _ := ParseVersion("1.0.0.rc1"); !v.PreRelease() {
		t.Error("rc is a pre-release")
	}
	if v, _ := ParseVersion("1.0.0"); v.PreRelease() {
		t.Error("1.0.0 is stable")
	}
}
