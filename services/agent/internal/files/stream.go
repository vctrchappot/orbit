package files

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// MaxStreamBytes bounds one streamed transfer.
const MaxStreamBytes = 20 << 30

// OpenRead opens a regular file inside an allowlisted root for streaming.
func (b *Browser) OpenRead(rootID, rel string) (*os.File, int64, error) {
	root, ok := b.byID[rootID]
	if !ok {
		return nil, 0, errors.New("unknown file root")
	}
	target, _, err := b.resolveExisting(root, rel)
	if err != nil {
		return nil, 0, errors.New("file not found inside the allowlisted folder")
	}
	info, err := os.Stat(target)
	if err != nil || !info.Mode().IsRegular() {
		return nil, 0, errors.New("only regular files can be downloaded")
	}
	if info.Size() > MaxStreamBytes {
		return nil, 0, errors.New("file exceeds the transfer limit")
	}
	f, err := os.Open(target)
	if err != nil {
		return nil, 0, errors.New("the operating system denied reading this file")
	}
	return f, info.Size(), nil
}

// Upload is a file being received. It appears under its final name only after
// Commit verified it.
type Upload struct {
	tmp    *os.File
	target string
	sum    hash.Hash
	n      int64
}

// Create starts an upload inside an allowlisted root.
func (b *Browser) Create(rootID, rel string, overwrite bool) (*Upload, error) {
	root, ok := b.byID[rootID]
	if !ok {
		return nil, errors.New("unknown file root")
	}
	if !b.allowWrite {
		return nil, errors.New("file uploads are disabled on this agent (enable with --allow-file-write)")
	}
	cleaned, err := cleanRel(rel)
	if err != nil || cleaned == "" {
		return nil, errors.New("a valid relative file path is required")
	}
	parentRel := filepath.Dir(cleaned)
	if parentRel == "." {
		parentRel = ""
	}
	parent, _, err := b.resolveExisting(root, parentRel)
	if err != nil {
		return nil, errors.New("the target folder does not exist inside the allowlisted folder")
	}
	target := filepath.Join(parent, filepath.Base(cleaned))
	if !isWithinRoot(root.absPath, target) || b.closed(root, target) {
		return nil, errors.New("this place is not open for uploads")
	}
	if fi, err := os.Lstat(target); err == nil {
		if !fi.Mode().IsRegular() {
			return nil, errors.New("refusing to overwrite a folder or link")
		}
		if !overwrite {
			return nil, errors.New("the file already exists")
		}
	}
	tmp, err := os.CreateTemp(parent, ".computehub-upload-*")
	if err != nil {
		return nil, errors.New("cannot create a file in the target folder")
	}
	return &Upload{tmp: tmp, target: target, sum: sha256.New()}, nil
}

func (u *Upload) Write(p []byte) (int, error) {
	if u.n+int64(len(p)) > MaxStreamBytes {
		return 0, errors.New("upload exceeds the transfer limit")
	}
	n, err := io.MultiWriter(u.tmp, u.sum).Write(p)
	u.n += int64(n)
	return n, err
}

// Commit verifies the checksum and moves the file into place.
func (u *Upload) Commit(sha string) error {
	defer u.Abort()
	if !strings.EqualFold(sha, hex.EncodeToString(u.sum.Sum(nil))) {
		return errors.New("checksum mismatch; the upload was discarded")
	}
	if err := u.tmp.Close(); err != nil {
		return err
	}
	return os.Rename(u.tmp.Name(), u.target)
}

// Abort discards the partial file. It is safe after Commit.
func (u *Upload) Abort() {
	_ = u.tmp.Close()
	_ = os.Remove(u.tmp.Name())
}
