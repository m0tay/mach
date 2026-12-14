package distro

import "testing"

func TestDefaultIsFirstAndStable(t *testing.T) {
	all := All()
	if len(all) == 0 || all[0].Name != Default || all[0].Status != Stable {
		t.Fatalf("Default %q must be listed first and stable: %+v", Default, all)
	}
	seen := map[string]bool{}
	for _, d := range all {
		if d.Name == "" || d.Title == "" || seen[d.Name] {
			t.Fatalf("bad or duplicate entry %+v", d)
		}
		seen[d.Name] = true
		if got, ok := Lookup(d.Name); !ok || got != d {
			t.Fatalf("Lookup(%q) = %+v, %v", d.Name, got, ok)
		}
	}
}
