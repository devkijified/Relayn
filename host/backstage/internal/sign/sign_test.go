package sign

import "testing"

func TestCanonicalJSONSortsKeys(t *testing.T) {
	got, err := CanonicalJSON(map[string]any{
		"b": 1.0,
		"a": "x",
	})
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != `{"a":"x","b":1}` {
		t.Fatalf("canonical = %s", got)
	}
}

func TestVerifyRejectsMissingSignature(t *testing.T) {
	if Verify("secret", "id", "backstage-end", "", map[string]any{}) {
		t.Fatal("empty signature must not verify")
	}
}

func TestRoundTripMAC(t *testing.T) {
	payload := map[string]any{"events": []any{}}
	sig, err := CommandMAC("machine-secret", "bsc-1", "backstage-input", payload)
	if err != nil {
		t.Fatal(err)
	}
	if !Verify("machine-secret", "bsc-1", "backstage-input", sig, payload) {
		t.Fatal("valid signature refused")
	}
	if Verify("other-secret", "bsc-1", "backstage-input", sig, payload) {
		t.Fatal("wrong secret accepted")
	}
}
