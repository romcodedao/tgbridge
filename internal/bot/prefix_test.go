package bot

import "testing"

func TestParsePrefix(t *testing.T) {
	for _, c := range []struct {
		in, m, e, rest string
		ok             bool
	}{
		{"@sonnet:medium fix it", "sonnet", "medium", "fix it", true},
		{"@haiku", "haiku", "", "", true},
		{"@:high do", "", "high", "do", true},
		{"@Sonnet:HIGH x", "sonnet", "high", "x", true},
		{"@sonnet: x", "sonnet", "", "x", true},
		{"@sonnet\nfix it", "sonnet", "", "fix it", true},
		{"@haiku\tx", "haiku", "", "x", true},
		{"@bob hi", "", "", "", false},
		{"@sonnetx hi", "", "", "", false},
		{"@sonnet:ultra hi", "", "", "", false},
		{"@:max hi", "", "", "", false},
		{"@ hi", "", "", "", false},
		{"@: hi", "", "", "", false},
		{"email@x.com", "", "", "", false},
		{"hi @sonnet", "", "", "", false},
	} {
		m, e, rest, ok := parsePrefix(c.in)
		if ok != c.ok || m != c.m || e != c.e || rest != c.rest {
			t.Errorf("%q = (%q,%q,%q,%v), want (%q,%q,%q,%v)", c.in, m, e, rest, ok, c.m, c.e, c.rest, c.ok)
		}
	}
}
