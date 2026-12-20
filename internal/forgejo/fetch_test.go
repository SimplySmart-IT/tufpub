package forgejo

import "testing"

func TestPickZip(t *testing.T) {
	pkg := []string{"plg_system_a-1.0.0.zip", "pkg_demo-1.0.0.zip", "com_demo-1.0.0.zip"}
	cases := []struct {
		names []string
		asset string
		want  string // "" means an error is expected
	}{
		{[]string{"plg_content_demo-1.0.0.zip"}, "", "plg_content_demo-1.0.0.zip"},
		{pkg, "", "pkg_demo-1.0.0.zip"},
		{pkg, "com_demo-1.0.0.zip", "com_demo-1.0.0.zip"},
		{pkg, "missing.zip", ""},
		{[]string{"a.zip", "b.zip"}, "", ""},
		{[]string{"pkg_a.zip", "pkg_b.zip"}, "", ""},
		{nil, "", ""},
	}
	for _, c := range cases {
		got, err := pickZip(append([]string(nil), c.names...), c.asset)
		if got != c.want || (err == nil) != (c.want != "") {
			t.Errorf("pickZip(%v, %q) = %q, %v; want %q", c.names, c.asset, got, err, c.want)
		}
	}
}
