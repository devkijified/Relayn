package config

import "testing"

func TestExtractBuildStamp(t *testing.T) {
	cases := []struct {
		name string
		data string
		want string
	}{
		{"plain", "noise 202610271829 more", "202610271829"},
		{"at edges", "202610271829", "202610271829"},
		{"binary noise", "\x00\x01\xff202601010000\x00\xfe", "202601010000"},
		{"none", "no digits here at all", ""},
		{"empty", "", ""},
		{"too short", "20261027182", ""},
		{"longer run rejected", "12026102718299", ""},
		{"bad month", "202613011200", ""},
		{"bad day zero", "202610001200", ""},
		{"bad hour", "202610272400", ""},
		{"bad minute", "202610271260", ""},
		{"year not 20xx", "199910271829", ""},
		{"largest wins", "old 202501010000 mid 202610271829 tail 202603030303", "202610271829"},
		{"invalid larger ignored", "bad 202699999999 good 202610271829", "202610271829"},
		{"letter bounded ok", "x202610271829y", "202610271829"},
	}
	for _, c := range cases {
		if got := ExtractBuildStamp([]byte(c.data)); got != c.want {
			t.Errorf("%s: ExtractBuildStamp(%q) = %q, want %q", c.name, c.data, got, c.want)
		}
	}
}

func TestExtractBuildStampPrefersRealStampOverIncidental(t *testing.T) {
	// A binary holding an old incidental date (a resource
	// timestamp) plus the real, newer stamp resolves to the
	// real one: the anchor's whole verification rests on this.
	data := []byte("res 202001010000 ... code ... 202610271758 ...")
	if got := ExtractBuildStamp(data); got != "202610271758" {
		t.Fatalf("got %q, want 202610271758", got)
	}
}
