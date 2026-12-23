package api

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Every route the server registers must appear in the OpenAPI document.
func TestOpenAPICoversRoutes(t *testing.T) {
	spec, err := os.ReadFile("../../../../contracts/openapi.yaml")
	if err != nil {
		t.Skip("contracts are not part of this checkout")
	}
	documented := map[string]bool{}
	path := ""
	pathLine := regexp.MustCompile(`^  (/\S+):$`)
	methodLine := regexp.MustCompile(`^    (get|post|put|patch|delete):$`)
	for _, line := range strings.Split(strings.ReplaceAll(string(spec), "\r", ""), "\n") {
		if m := pathLine.FindStringSubmatch(line); m != nil {
			path = m[1]
		} else if m := methodLine.FindStringSubmatch(line); m != nil {
			key := strings.ToUpper(m[1]) + " " + path
			if documented[key] {
				t.Errorf("documented twice: %s", key)
			}
			documented[key] = true
		}
	}
	route := regexp.MustCompile(`"(GET|POST|PUT|PATCH|DELETE) (/[^"]*)"`)
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range route.FindAllStringSubmatch(string(src), -1) {
			if key := m[1] + " " + strings.TrimPrefix(m[2], "/api/v1"); !documented[key] {
				t.Errorf("not in contracts/openapi.yaml: %s", key)
			}
		}
	}
}
