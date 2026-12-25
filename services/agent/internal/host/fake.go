package host

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"
	"sync"
)

// Fake is a machine in memory for tests.
type Fake struct {
	mu     sync.Mutex
	System string
	Files  map[string]string
	// Commands answers a command line. Without an entry the command fails.
	Commands func(line string) (string, error)
	Ran      []string
}

func (f *Fake) OS() string { return f.System }

func (f *Fake) ReadFile(p string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if v, ok := f.Files[p]; ok {
		return []byte(v), nil
	}
	return nil, &fs.PathError{Op: "open", Path: p, Err: fs.ErrNotExist}
}

func (f *Fake) WriteFile(p string, data []byte, _ os.FileMode) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Files[p] = string(data)
	return nil
}

func (f *Fake) Remove(p string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.Files[p]; !ok {
		return &fs.PathError{Op: "remove", Path: p, Err: fs.ErrNotExist}
	}
	delete(f.Files, p)
	return nil
}

func (f *Fake) Glob(pattern string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []string{}
	for p := range f.Files {
		if ok, _ := path.Match(pattern, p); ok {
			out = append(out, p)
		}
	}
	return out, nil
}

func (f *Fake) Exists(p string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.Files[p]; ok {
		return true
	}
	for file := range f.Files {
		if strings.HasPrefix(file, strings.TrimSuffix(p, "/")+"/") {
			return true
		}
	}
	return false
}

func (f *Fake) Run(_ context.Context, name string, args ...string) (string, error) {
	line := strings.Join(append([]string{name}, args...), " ")
	f.mu.Lock()
	f.Ran = append(f.Ran, line)
	f.mu.Unlock()
	if f.Commands == nil {
		return "", fmt.Errorf("%s: not found", name)
	}
	return f.Commands(line)
}
