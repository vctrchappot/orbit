package selfupdate

import "testing"

func TestSourceDefaultsToOrbitUntilChanged(t *testing.T) {
	dir := t.TempDir()
	if s := ReadSource(dir); s.Repo != DefaultRepo || s.Token != "" {
		t.Fatalf("fresh server: %+v", s)
	}
	if err := SaveSource(dir, Source{Repo: "me/fork", Token: "t"}); err != nil {
		t.Fatal(err)
	}
	if s := ReadSource(dir); s.Repo != "me/fork" || s.Token != "t" {
		t.Fatalf("own repository: %+v", s)
	}
	// Off stays off, and the token is gone.
	if err := SaveSource(dir, Source{Token: "t"}); err != nil {
		t.Fatal(err)
	}
	if s := ReadSource(dir); s != (Source{}) {
		t.Fatalf("turned off: %+v", s)
	}
}
