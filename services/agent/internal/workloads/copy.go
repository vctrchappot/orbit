package workloads

// A workload on another device: its backup goes there and becomes the data of a new
// workload. Core only connects the two devices. It passes the data on without
// keeping it, and the secrets in it are sealed for the device that gets them.

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"
)

const (
	// incomingFile marks data that no workload has claimed yet.
	incomingFile = "incoming"
	unclaimed    = 24 * time.Hour
	// offerFor is how long a key waits for the data that it is for.
	offerFor    = 10 * time.Minute
	secretsFile = "secrets"
	copyRetries = 5
)

var transferRE = regexp.MustCompile(`^cp_[a-z0-9]{16,64}$`)

// Carrier brings copies to core and gets them from there, as this account.
type Carrier interface {
	Send(ctx context.Context, transfer string, body io.Reader) error
	Fetch(ctx context.Context, transfer string) (io.ReadCloser, error)
	// Tell says how it ended; an empty problem means that all is well. The error is
	// ErrCopyUnknown when core has no such copy and no workload that came from it.
	Tell(ctx context.Context, transfer, id, problem string) error
}

// ErrCopyUnknown means that nobody will ever ask for the data of a copy.
var ErrCopyUnknown = errors.New("Orbit does not know this copy")

// SetCarrier lets the workloads of this account be copied to and from others.
func (m *Manager) SetCarrier(c Carrier) { m.carrier = c }

// incoming is a copy that this device expects.
type incoming struct {
	transfer string
	key      *ecdh.PrivateKey
	bytes    int64
	until    time.Time
	busy     bool
}

// ExpectCopy makes room for a backup of so many bytes, whose data takes size bytes, and
// returns the key that its secrets have to be sealed with.
func (m *Manager) ExpectCopy(id, transfer string, archived, size int64) ([]byte, error) {
	if !ValidID(id) || !transferRE.MatchString(transfer) || archived < 0 || size < 0 {
		return nil, errors.New("invalid request")
	}
	if _, known := m.wanted(id); known {
		return nil, errors.New("this workload is on the device already")
	}
	if _, err := os.Stat(m.folder(id)); err == nil {
		return nil, errors.New("there is data of this workload on the device already")
	}
	if err := os.MkdirAll(m.backups, 0o700); err != nil {
		return nil, err
	}
	free, err := m.free(m.backups)
	if err != nil {
		return nil, err
	}
	// The archive stays as the first backup beside the unpacked data.
	if need := archived + max(size, archived); free < need+spareBytes {
		return nil, fmt.Errorf("there is not enough space: %d MB are needed and %d MB are free, of which %d MB stay free", need>>20, free>>20, spareBytes>>20)
	}
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, c := range m.copies {
		if !c.busy && m.now().After(c.until) {
			delete(m.copies, id)
		}
	}
	if m.copies[id] != nil || len(m.copies) >= 10 {
		return nil, errBusy
	}
	m.copies[id] = &incoming{transfer: transfer, key: key, bytes: archived, until: m.now().Add(offerFor)}
	return key.PublicKey().Bytes(), nil
}

// SendCopy sends a backup to core, which hands it to the device that has the key.
// It returns once the work has started.
func (m *Manager) SendCopy(id, backup, transfer string, key []byte) error {
	w, ok := m.wanted(id)
	if !ok || w.Wanted == Removed {
		return errors.New("this workload is not on the device")
	}
	to, err := ecdh.X25519().NewPublicKey(key)
	if err != nil || !transferRE.MatchString(transfer) || m.carrier == nil {
		return errors.New("invalid request")
	}
	b, err := m.backup(id, backup)
	if err != nil {
		return err
	}
	return m.start(w, "", false, func(ctx context.Context, _ *job) error {
		err := m.sendCopy(ctx, w, b, transfer, to)
		if err != nil {
			m.logger.Warn("copy to another device", "workload", id, "error", err)
			tell, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
			defer cancel()
			_ = m.carrier.Tell(tell, transfer, id, sentence(err))
		}
		return errors.Join(errNoted, err) // the page of the copy shows it, it is no problem of the backup
	})
}

func (m *Manager) sendCopy(ctx context.Context, w Workload, b Backup, transfer string, to *ecdh.PublicKey) error {
	secrets, err := m.engine.Reveal(ctx, w)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(secrets)
	if err != nil {
		return err
	}
	sealed, err := seal(to, transfer, raw)
	if err != nil {
		return err
	}
	b.Kind, b.TestedAt, b.TestProblem = BackupCopied, nil, ""
	head, err := json.Marshal(b)
	if err != nil {
		return err
	}
	from, into := io.Pipe()
	go func() { into.CloseWithError(m.packCopy(into, w.ID, b, head, sealed)) }()
	err = m.carrier.Send(ctx, transfer, from)
	_ = from.CloseWithError(errors.New("nobody reads any more"))
	return err
}

func (m *Manager) packCopy(to io.Writer, id string, b Backup, head, sealed []byte) error {
	out := tar.NewWriter(to)
	small := func(name string, data []byte) error {
		if err := out.WriteHeader(&tar.Header{Name: name, Size: int64(len(data)), Mode: 0o600}); err != nil {
			return err
		}
		_, err := out.Write(data)
		return err
	}
	if err := errors.Join(small(manifest, head), small(secretsFile, sealed)); err != nil {
		return err
	}
	for _, v := range b.Volumes {
		if err := func() error {
			f, err := os.Open(archive(m.folder(id, b.ID), v.Name))
			if err != nil {
				return err
			}
			defer f.Close()
			if err := out.WriteHeader(&tar.Header{Name: v.Name, Size: v.Bytes, Mode: 0o600}); err != nil {
				return err
			}
			_, err = io.CopyN(out, f, v.Bytes)
			return err
		}(); err != nil {
			return err
		}
	}
	return out.Close()
}

// TakeCopy gets the data that ExpectCopy made room for. It returns once the work
// has started; core hears how it ended.
func (m *Manager) TakeCopy(id, transfer string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.copies[id]
	if c == nil || c.transfer != transfer || c.busy || m.ctx == nil || m.ctx.Err() != nil || m.carrier == nil {
		return errors.New("this device does not expect that copy")
	}
	c.busy = true
	ctx := m.ctx
	go func() {
		err := m.takeCopy(ctx, id, c)
		problem := ""
		if err != nil {
			problem = sentence(err)
			m.logger.Warn("copy from another device", "workload", id, "error", err)
			m.drop(id)
		}
		m.mu.Lock()
		delete(m.copies, id)
		m.mu.Unlock()
		for try := range copyRetries {
			err := m.carrier.Tell(ctx, transfer, id, problem)
			if err == nil || ctx.Err() != nil {
				return
			}
			if errors.Is(err, ErrCopyUnknown) {
				// Core restarted meanwhile. Without an answer the data stays for a day.
				if _, known := m.wanted(id); !known && problem == "" {
					m.logger.Warn("a copy arrived that Orbit does not know any more; it is deleted", "workload", id)
					m.drop(id)
				}
				return
			}
			select {
			case <-ctx.Done():
			case <-time.After(time.Second << try):
			}
		}
	}()
	return nil
}

func (m *Manager) takeCopy(ctx context.Context, id string, c *incoming) error {
	if err := writeFile(m.folder(id, incomingFile), nil); err != nil {
		return err
	}
	body, err := m.carrier.Fetch(ctx, c.transfer)
	if err != nil {
		return err
	}
	defer body.Close()
	in := tar.NewReader(stopReader{ctx, body})
	small := func(name string) ([]byte, error) {
		h, err := in.Next()
		if err != nil {
			return nil, errors.New("the connection to the other device ended too early")
		}
		if h.Name != name || h.Size > 4<<20 {
			return nil, errors.New("the other device sent something unexpected")
		}
		return io.ReadAll(in)
	}
	var b Backup
	head, err := small(manifest)
	if err != nil {
		return err
	}
	if json.Unmarshal(head, &b) != nil || !ValidBackupID(b.ID) {
		return errors.New("the other device sent no valid backup")
	}
	var sum int64
	seen := map[string]bool{}
	for _, v := range b.Volumes {
		if !nameRE.MatchString(v.Name) || seen[v.Name] || v.Bytes < 0 || !folderMode.MatchString(v.Mode) {
			return errors.New("the other device sent no valid backup")
		}
		seen[v.Name] = true
		sum += v.Bytes
	}
	if sum != c.bytes {
		return errors.New("the backup has another size than announced")
	}
	b.Kind, b.Bytes, b.TestedAt, b.TestProblem = BackupCopied, sum, nil, ""
	sealed, err := small(secretsFile)
	if err != nil {
		return err
	}
	raw, err := unseal(c.key, c.transfer, sealed)
	if err != nil {
		return err
	}
	var secrets map[string]string
	if err := json.Unmarshal(raw, &secrets); err != nil {
		return errors.New("the secrets are not readable")
	}
	dir := m.folder(id, b.ID+partial)
	if err := os.Mkdir(dir, 0o700); err != nil {
		return err
	}
	for _, v := range b.Volumes {
		h, err := in.Next()
		if err != nil {
			return errors.New("the connection to the other device ended too early")
		}
		if h.Name != v.Name || h.Size != v.Bytes {
			return errors.New("the other device sent something unexpected")
		}
		if err := writeStream(archive(dir, v.Name), in); err != nil {
			return fmt.Errorf("the data did not arrive completely: %w", err)
		}
	}
	if err := verify(ctx, dir, b); err != nil {
		return err
	}
	if err := writeJSON(filepath.Join(dir, manifest), b); err != nil {
		return err
	}
	if err := m.engine.Secrets(ctx, id, secrets); err != nil {
		return err
	}
	if err := os.Rename(dir, m.folder(id, b.ID)); err != nil {
		return err
	}
	// Whoever starts the workload finds this and fills its folders first.
	return writeJSON(m.folder(id, journalFile), journal{Restore: b.ID})
}

func writeStream(path string, from io.Reader) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, from)
	return errors.Join(err, f.Sync(), f.Close())
}

// DropCopy deletes a copy that core does not want after all.
func (m *Manager) DropCopy(id string) error {
	if !ValidID(id) {
		return errors.New("invalid id")
	}
	if _, known := m.wanted(id); known {
		return errors.New("this workload is on the device")
	}
	if _, err := os.Stat(m.folder(id, incomingFile)); err != nil {
		return errors.New("there is no such copy")
	}
	m.mu.Lock()
	c := m.copies[id]
	m.mu.Unlock()
	if c != nil && c.busy {
		return errBusy
	}
	m.drop(id)
	return nil
}

func (m *Manager) drop(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if err := errors.Join(m.engine.Erase(ctx, id), os.RemoveAll(m.folder(id))); err != nil {
		m.logger.Warn("a copy could not be deleted", "workload", id, "error", err)
	}
}

// claim takes the marks away from copies that became workloads and deletes those
// that never did.
func (m *Manager) claim(list []Workload) {
	marks, _ := filepath.Glob(filepath.Join(m.backups, "wl_*", incomingFile))
	for _, mark := range marks {
		id := filepath.Base(filepath.Dir(mark))
		if slices.ContainsFunc(list, func(w Workload) bool { return w.ID == id }) {
			_ = os.Remove(mark)
			continue
		}
		m.mu.Lock()
		busy := m.copies[id] != nil
		m.mu.Unlock()
		if st, err := os.Stat(mark); err == nil && !busy && m.now().Sub(st.ModTime()) > unclaimed {
			m.drop(id)
		}
	}
}

// seal encrypts for the owner of a key with a key of its own that nobody keeps.
func seal(to *ecdh.PublicKey, about string, data []byte) ([]byte, error) {
	once, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	box, err := boxFor(once, to, once.PublicKey(), to, about)
	if err != nil {
		return nil, err
	}
	// The key is used once, so the nonce may be fixed.
	return box.Seal(once.PublicKey().Bytes(), make([]byte, box.NonceSize()), data, []byte(about)), nil
}

func unseal(key *ecdh.PrivateKey, about string, sealed []byte) ([]byte, error) {
	failed := errors.New("the secrets were not sealed for this device")
	size := len(key.PublicKey().Bytes())
	if len(sealed) < size {
		return nil, failed
	}
	from, err := ecdh.X25519().NewPublicKey(sealed[:size])
	if err != nil {
		return nil, failed
	}
	box, err := boxFor(key, from, from, key.PublicKey(), about)
	if err != nil {
		return nil, failed
	}
	data, err := box.Open(nil, make([]byte, box.NonceSize()), sealed[size:], []byte(about))
	if err != nil {
		return nil, failed
	}
	return data, nil
}

func boxFor(mine *ecdh.PrivateKey, theirs, once, to *ecdh.PublicKey, about string) (cipher.AEAD, error) {
	shared, err := mine.ECDH(theirs)
	if err != nil {
		return nil, err
	}
	key, err := hkdf.Key(sha256.New, shared, bytes.Join([][]byte{once.Bytes(), to.Bytes()}, nil), "orbit workload copy "+about, 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}
