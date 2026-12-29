package main

import "testing"

// The build stamp orders builds so a newer launch can take over
// from an older running instance. A missing stamp (a pre-stamp
// build, or a developer build with no -X injection) is the oldest
// of all: it must always yield to a stamped peer and never take
// over from one.
func TestCompareStamps(t *testing.T) {
	cases := []struct {
		name string
		a, b string
		want int
	}{
		{"older", "202610262300", "202610262345", -1},
		{"newer", "202610262345", "202610262300", 1},
		{"equal", "202610262345", "202610262345", 0},
		{"next day is newer", "202610270000", "202610262359", 1},
		{"no stamp is oldest", "", "202610262345", -1},
		{"stamped beats no stamp", "202610262345", "", 1},
		{"both unstamped are equal", "", "", 0},
		{"garbage counts as no stamp", "dev-build", "202610262345", -1},
		{"garbage equals garbage", "dev", "test", 0},
	}
	for _, c := range cases {
		if got := compareStamps(c.a, c.b); got != c.want {
			t.Errorf("%s: compareStamps(%q, %q) = %d, want %d", c.name, c.a, c.b, got, c.want)
		}
	}
}

func TestPeerIsOlder(t *testing.T) {
	if !peerIsOlder("202610262300", "202610262345") {
		t.Error("an older peer must yield to a newer launcher")
	}
	if !peerIsOlder("", "202610262345") {
		t.Error("a pre-stamp peer (no stamp) must count as older")
	}
	if peerIsOlder("202610262345", "202610262345") {
		t.Error("an equal peer must not yield")
	}
	if peerIsOlder("202610262400", "202610262345") {
		t.Error("a newer peer must not yield")
	}
	if peerIsOlder("202610262345", "") {
		t.Error("an unstamped launcher takes over from nobody")
	}
	if peerIsOlder("", "") {
		t.Error("two unstamped builds defer to each other, as before stamps")
	}
}
