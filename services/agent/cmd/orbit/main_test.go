package main

import "testing"

func TestCheckServer(t *testing.T) {
	for in, ok := range map[string]bool{
		"https://box.example.ts.net/": true, "http://127.0.0.1:8080": true, "http://localhost:3000": true,
		"http://192.168.1.2": false, "http://box.example.ts.net": false, "box": false, "ftp://x": false,
	} {
		if _, err := checkServer(in); (err == nil) != ok {
			t.Errorf("%s: %v", in, err)
		}
	}
}

func TestPickAndSplit(t *testing.T) {
	items := []device{{ID: "d1", Name: "Mac"}, {ID: "d2", Name: "mac"}, {ID: "d3", Name: "Box"}}
	key := func(d device) (string, string) { return d.ID, d.Name }
	if d, err := pick("device", "box", items, key); err != nil || d.ID != "d3" {
		t.Fatal(d, err)
	}
	if _, err := pick("device", "mac", items, key); err == nil {
		t.Fatal("ambiguous name accepted")
	}
	if d, err := pick("device", "d2", items, key); err != nil || d.ID != "d2" {
		t.Fatal(d, err)
	}
	pos, yes, local, err := split([]string{"Mac", "3000", "--local", "4000", "--yes"})
	if err != nil || len(pos) != 2 || !yes || local != 4000 {
		t.Fatal(pos, yes, local, err)
	}
	if _, _, _, err := split([]string{"--force"}); err == nil {
		t.Fatal("unknown option accepted")
	}
}
