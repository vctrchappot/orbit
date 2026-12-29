package workloads

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func pipeOf(answer func(line string) (string, error)) func(context.Context, time.Duration, io.Reader, io.Writer, string, ...string) error {
	return func(_ context.Context, _ time.Duration, _ io.Reader, out io.Writer, program string, args ...string) error {
		text, err := answer(program + " " + strings.Join(args, " "))
		if err == nil {
			_, err = io.WriteString(out, text)
		}
		return err
	}
}

// courier plays core between two devices.
type courier struct {
	mu     sync.Mutex
	box    chan []byte
	told   chan string
	change func([]byte) []byte
	sent   []byte
	answer error
}

func newCourier() *courier { return &courier{box: make(chan []byte, 1), told: make(chan string, 5)} }

func (c *courier) Send(_ context.Context, _ string, body io.Reader) error {
	raw, err := io.ReadAll(body)
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.sent = raw
	if c.change != nil {
		raw = c.change(bytes.Clone(raw))
	}
	c.mu.Unlock()
	c.box <- raw
	return nil
}
func (c *courier) Fetch(context.Context, string) (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader(<-c.box)), nil
}
func (c *courier) Tell(_ context.Context, _, _, problem string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.told <- problem
	return c.answer
}

func (c *courier) reply(err error) { c.mu.Lock(); defer c.mu.Unlock(); c.answer = err }

const transfer = "cp_0123456789abcdef"

func TestCopyToAnotherDevice(t *testing.T) {
	from, e, w := newBackupBench(t)
	w.Containers[0].Secrets = []SecretRef{{Env: "PASSWORD", Name: "pw"}}
	w.Revision++
	_ = e.Secrets(context.Background(), w.ID, map[string]string{"pw": "correct horse"})
	from.set(w)
	from.do(w.ID, "create", "")
	b := from.idle(w.ID)[0]

	e2 := &fakeEngine{memory: 4096, own: true, state: map[string]string{}, data: map[string]string{}}
	to := newManagerBench(t, e2, filepath.Join(t.TempDir(), "list.json"))
	post := newCourier()
	from.SetCarrier(post)
	to.SetCarrier(post)
	next := w
	next.ID, next.Revision = "wl_copy00000001", 1

	send := func() string {
		t.Helper()
		key, err := to.ExpectCopy(next.ID, transfer, b.Bytes, 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		if err := from.SendCopy(w.ID, b.ID, transfer, key); err != nil {
			t.Fatal(err)
		}
		if err := to.TakeCopy(next.ID, transfer); err != nil {
			t.Fatal(err)
		}
		problem := <-post.told
		from.idle(w.ID)
		return problem
	}
	gone := func() {
		t.Helper()
		if _, err := os.Stat(to.folder(next.ID)); !errors.Is(err, os.ErrNotExist) || e2.content(next.ID, "db") != "" {
			t.Fatal("something is left of a copy that failed")
		}
	}
	post.change = func(raw []byte) []byte { return raw[:len(raw)/2] }
	if problem := send(); problem == "" {
		t.Fatal("half of the data counts as a copy")
	}
	gone()
	post.change = func(raw []byte) []byte { i := bytes.LastIndex(raw, []byte{0x1f, 0x8b}); raw[i+20] ^= 1; return raw }
	if problem := send(); !strings.Contains(problem, "damaged") {
		t.Fatal(problem)
	}
	gone()
	// Core restarted and forgot the copy, so nobody would ever ask for it.
	post.change = nil
	post.reply(ErrCopyUnknown)
	if problem := send(); problem != "" {
		t.Fatal(problem)
	}
	for range 200 {
		if _, err := os.Stat(to.folder(next.ID)); err != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	gone()
	post.reply(nil)
	if problem := send(); problem != "" {
		t.Fatal(problem)
	}
	if bytes.Contains(post.sent, []byte("correct horse")) {
		t.Fatal("core can read the secret")
	}
	if got, _ := e2.Reveal(context.Background(), next); got["pw"] != "correct horse" {
		t.Fatal(got)
	}

	// The data is there before the workload starts for the first time.
	to.set(next)
	to.wait(Running)
	list := to.idle(next.ID)
	if e2.content(next.ID, "db") != "one" || len(list) != 1 || list[0].Kind != BackupCopied {
		t.Fatalf("%q %+v", e2.content(next.ID, "db"), list)
	}
	if _, err := os.Stat(to.folder(next.ID, incomingFile)); err == nil {
		t.Fatal("it still counts as unclaimed")
	}
	if err := to.DropCopy(next.ID); err == nil {
		t.Fatal("deleted the data of a workload")
	}
	if _, err := to.ExpectCopy(next.ID, transfer, 1, 1); err == nil {
		t.Fatal("a copy would replace the data of a workload")
	}
	if e.content(w.ID, "db") != "one" || from.wait(Running).BackupProblem != "" {
		t.Fatal("the original changed")
	}
}

func TestCopiesAreRefused(t *testing.T) {
	b, _, w := newBackupBench(t)
	b.SetCarrier(newCourier())
	if _, err := b.ExpectCopy("wl_copy00000001", "../x", 1, 1); err == nil {
		t.Error("a strange transfer")
	}
	if _, err := b.ExpectCopy(w.ID, transfer, 1, 1); err == nil {
		t.Error("over a workload")
	}
	if err := b.TakeCopy("wl_copy00000001", transfer); err == nil {
		t.Error("one that nobody expects")
	}
	b.space(spareBytes + 100)
	if _, err := b.ExpectCopy("wl_copy00000001", transfer, 60, 60); err == nil {
		t.Error("without space")
	}
	if err := b.SendCopy(w.ID, "20260101-000000", transfer, make([]byte, 32)); err == nil {
		t.Error("a backup that is not there")
	}
}

func TestUnclaimedCopiesGoAway(t *testing.T) {
	b, e, _ := newBackupBench(t)
	const id = "wl_nobody00001"
	if err := writeFile(b.folder(id, incomingFile), nil); err != nil {
		t.Fatal(err)
	}
	e.write(id, "db", "x")
	b.claim(nil)
	if e.content(id, "db") == "" {
		t.Fatal("deleted too early")
	}
	old := time.Now().Add(-1000 * 24 * time.Hour)
	if err := os.Chtimes(b.folder(id, incomingFile), old, old); err != nil {
		t.Fatal(err)
	}
	b.claim(nil)
	if _, err := os.Stat(b.folder(id)); err == nil || e.content(id, "db") != "" {
		t.Fatal("it stays forever")
	}
}

func TestSeal(t *testing.T) {
	key, _ := ecdh.X25519().GenerateKey(rand.Reader)
	other, _ := ecdh.X25519().GenerateKey(rand.Reader)
	sealed, err := seal(key.PublicKey(), transfer, []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := unseal(key, transfer, sealed); err != nil || string(got) != "secret" {
		t.Fatal(got, err)
	}
	if _, err := unseal(other, transfer, sealed); err == nil {
		t.Error("another key opens it")
	}
	if _, err := unseal(key, transfer+"x", sealed); err == nil {
		t.Error("it counts for another copy")
	}
	sealed[len(sealed)-1] ^= 1
	if _, err := unseal(key, transfer, sealed); err == nil {
		t.Error("a change was not noticed")
	}
	if _, err := unseal(key, transfer, nil); err == nil {
		t.Error("nothing opens")
	}
}
