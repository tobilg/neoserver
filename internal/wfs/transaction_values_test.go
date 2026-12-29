package wfs

import "testing"

func TestPreferredInsertID(t *testing.T) {
	for _, tc := range []struct{ layer, gmlID, want string }{
		{"Autos", "Autos.5", "5"},
		{"Autos", "Autos.a.b", "a.b"},
		{"Autos", "Autos.", ""},
		{"Autos", "Forests.5", ""},
		{"Autos", "AutosExtra.5", ""},
		{"Autos", "id-0b4f", ""},
		{"Autos", "", ""},
	} {
		if got := preferredInsertID(tc.layer, tc.gmlID); got != tc.want {
			t.Errorf("preferredInsertID(%q, %q) = %q, want %q", tc.layer, tc.gmlID, got, tc.want)
		}
	}
}

func TestCommittedLockCleanupAfterExpiry(t *testing.T) {
	ls := NewLockStore(10, 10, 10, 10)
	if err := ls.releaseOwned("expired", "owner", true); err != nil {
		t.Fatal(err)
	}
	if err := ls.ReleaseLockOwned("expired", "owner"); err == nil {
		t.Fatal("explicit unlock should reject a missing lock")
	}
}
