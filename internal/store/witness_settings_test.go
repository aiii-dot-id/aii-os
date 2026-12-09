package store

import "testing"

func TestTheWitnessRequestAllowanceIsReadAsItIsKept(t *testing.T) {
	s, err := NewMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	const def, min, max = 131072, 65536, 1048576
	read := func(why string, want int64, stated, refused bool) {
		t.Helper()
		n, st, err := s.WitnessRequestBytesMax(def, min, max)
		if (err != nil) != refused || st != stated || (!refused && n != want) {
			t.Fatalf("%s: %d stated %v err %v, want %d stated %v refused %v", why, n, st, err, want, stated, refused)
		}
	}
	read("no row", def, false, false)
	if err := s.SetWitnessRequestBytesMax(200000, min, max); err != nil {
		t.Fatal(err)
	}
	read("a stored value", 200000, true, false)
	for _, bad := range []string{"", "abc", "65535", "1048577", "-1", "131072.5"} {
		s.mu.Lock()
		err := setRuntimeMeta(s.w(), witnessRequestBytesMaxKey, bad)
		s.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		read("a stored "+bad, 0, true, true)
	}
	if err := s.ClearWitnessRequestBytesMax(); err != nil {
		t.Fatal(err)
	}
	read("cleared", def, false, false)
	for _, n := range []int64{65535, 1048577} {
		if err := s.SetWitnessRequestBytesMax(n, min, max); err == nil {
			t.Fatalf("%d was stored", n)
		}
	}
	read("after refused sets", def, false, false)
}
