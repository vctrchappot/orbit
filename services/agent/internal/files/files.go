package files

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	MaxFileBytes  = 5 << 20 // 5 MiB cap for previews, downloads, and uploads
	MaxListItems  = 500
	MaxPreviewRaw = 512 << 10 // 512 KiB max inline text preview hint
)

// Root describes one owner-allowlisted directory exposed by the agent.
type Root struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	ReadOnly bool   `json:"read_only"`
	// absPath is never serialized to the control plane unless explicitly needed;
	// keeping it unexported avoids leaking host directory layout unnecessarily.
	absPath string
}

type Entry struct {
	Name    string    `json:"name"`
	RelPath string    `json:"rel_path"`
	IsDir   bool      `json:"is_dir"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"mod_time"`
	Mode    string    `json:"mode"`
}

type Request struct {
	Op          string `json:"op"` // "list" | "read" | "write"
	RootID      string `json:"root_id"`
	RelPath     string `json:"rel_path"`
	DataBase64  string `json:"data_base64,omitempty"`
	ExpectedSHA string `json:"expected_sha256,omitempty"`
	Overwrite   bool   `json:"overwrite,omitempty"`
}

type Response struct {
	OK         bool    `json:"ok"`
	Error      string  `json:"error,omitempty"`
	ErrorCode  string  `json:"error_code,omitempty"`
	RootID     string  `json:"root_id,omitempty"`
	RelPath    string  `json:"rel_path,omitempty"`
	Entries    []Entry `json:"entries,omitempty"`
	Truncated  bool    `json:"truncated,omitempty"`
	Name       string  `json:"name,omitempty"`
	Size       int64   `json:"size,omitempty"`
	SHA256     string  `json:"sha256,omitempty"`
	IsText     bool    `json:"is_text,omitempty"`
	DataBase64 string  `json:"data_base64,omitempty"`
}

type Browser struct {
	roots      []Root
	byID       map[string]Root
	allowWrite bool
	// protected folders and files stay closed even inside a root.
	protected []string
}

// NewBrowser canonicalizes each configured root directory and drops invalid or
// non-directory entries. Empty input yields a disabled browser. The protected
// folders and files stay closed: whoever reads the agent's configuration can act
// as the device, and whoever writes it can allow themselves everything.
func NewBrowser(paths []string, allowWrite bool, protected ...string) *Browser {
	b := &Browser{
		byID:       make(map[string]Root),
		allowWrite: allowWrite,
		protected:  protected,
	}
	seen := make(map[string]bool)
	for i, raw := range paths {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		if strings.HasPrefix(p, "~/") || p == "~" {
			if home, err := os.UserHomeDir(); err == nil {
				if p == "~" {
					p = home
				} else {
					p = filepath.Join(home, p[2:])
				}
			}
		}
		abs, err := filepath.Abs(p)
		if err != nil {
			continue
		}
		resolved, err := filepath.EvalSymlinks(abs)
		if err != nil {
			continue
		}
		info, err := os.Stat(resolved)
		if err != nil || !info.IsDir() {
			continue
		}
		if seen[resolved] {
			continue
		}
		seen[resolved] = true

		label := filepath.Base(resolved)
		if label == "" || label == "." || label == string(filepath.Separator) {
			label = fmt.Sprintf("root-%d", i+1)
		}
		id := fmt.Sprintf("root_%d", len(b.roots)+1)
		r := Root{
			ID:       id,
			Label:    label,
			ReadOnly: !allowWrite,
			absPath:  resolved,
		}
		b.roots = append(b.roots, r)
		b.byID[id] = r
	}
	return b
}

func (b *Browser) Roots() []Root {
	if b == nil || len(b.roots) == 0 {
		return nil
	}
	out := make([]Root, len(b.roots))
	copy(out, b.roots)
	return out
}

func (b *Browser) AllowWrite() bool {
	return b != nil && b.allowWrite && len(b.roots) > 0
}

func (b *Browser) Handle(req Request) Response {
	if b == nil || len(b.roots) == 0 {
		return errResp("files_disabled", "No allowlisted file roots are configured on this agent (enable with --file-roots)")
	}
	root, ok := b.byID[strings.TrimSpace(req.RootID)]
	if !ok {
		return errResp("invalid_root", "Requested file root is not in the agent allowlist")
	}

	switch req.Op {
	case "list":
		return b.handleList(root, req.RelPath)
	case "read":
		return b.handleRead(root, req.RelPath)
	case "write":
		return b.handleWrite(root, req.RelPath, req.DataBase64, req.ExpectedSHA, req.Overwrite)
	default:
		return errResp("invalid_op", "Unsupported file operation")
	}
}

func errResp(code, msg string) Response {
	return Response{OK: false, ErrorCode: code, Error: msg}
}

func cleanRel(rel string) (string, error) {
	rel = strings.ReplaceAll(strings.TrimSpace(rel), "\\", "/")
	rel = strings.TrimPrefix(rel, "/")
	if rel == "" || rel == "." {
		return "", nil
	}
	if strings.ContainsRune(rel, 0) {
		return "", errors.New("null byte in path")
	}
	cleaned := filepath.Clean(filepath.FromSlash(rel))
	if cleaned == "." {
		return "", nil
	}
	if cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) || filepath.IsAbs(cleaned) {
		return "", errors.New("path escapes allowlisted root")
	}
	return cleaned, nil
}

func isWithinRoot(rootAbs, targetAbs string) bool {
	rel, err := filepath.Rel(rootAbs, targetAbs)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// closed reports whether a path inside a root is protected, or belongs to SSH,
// whose keys have their own permission. A root that is itself a folder of SSH
// was chosen on purpose.
func (b *Browser) closed(root Root, resolved string) bool {
	parent, _ := os.Stat(filepath.Dir(resolved))
	for _, p := range b.protected {
		// The agent keeps notes next to its configuration, under names that begin alike.
		name := filepath.Base(resolved)
		if n := len(filepath.Base(p)); len(name) < n || !strings.EqualFold(name[:n], filepath.Base(p)) {
			continue
		}
		if dir, err := os.Stat(filepath.Dir(p)); err == nil && parent != nil && os.SameFile(dir, parent) {
			return true
		}
	}
	for dir := resolved; ; dir = filepath.Dir(dir) {
		if dir != root.absPath && isWithinRoot(root.absPath, dir) && strings.EqualFold(filepath.Base(dir), ".ssh") {
			return true
		}
		// Compared as files, because names may differ in case or by a link.
		if info, err := os.Stat(dir); err == nil && slices.ContainsFunc(b.protected, func(p string) bool {
			other, err := os.Stat(p)
			return err == nil && other.IsDir() && os.SameFile(info, other)
		}) {
			return true
		}
		if dir == filepath.Dir(dir) {
			return false
		}
	}
}

// resolveExisting ensures the path exists and its real (symlink-resolved) location stays within root.
func (b *Browser) resolveExisting(root Root, rel string) (string, string, error) {
	cleaned, err := cleanRel(rel)
	if err != nil {
		return "", "", err
	}
	joined := root.absPath
	if cleaned != "" {
		joined = filepath.Join(root.absPath, cleaned)
	}
	resolved, err := filepath.EvalSymlinks(joined)
	if err != nil {
		return "", "", err
	}
	if !isWithinRoot(root.absPath, resolved) {
		return "", "", errors.New("symlink target escapes allowlisted root")
	}
	if b.closed(root, resolved) {
		return "", "", errors.New("this folder is never shared")
	}
	relOut, err := filepath.Rel(root.absPath, resolved)
	if err != nil || relOut == "." {
		relOut = ""
	}
	return resolved, filepath.ToSlash(relOut), nil
}

func (b *Browser) handleList(root Root, rel string) Response {
	target, normRel, err := b.resolveExisting(root, rel)
	if err != nil {
		if os.IsNotExist(err) {
			return errResp("not_found", "Directory not found")
		}
		if os.IsPermission(err) {
			return errResp("permission_denied", "OS denied access to this directory")
		}
		return errResp("path_rejected", err.Error())
	}
	info, err := os.Stat(target)
	if err != nil {
		return errResp("stat_failed", err.Error())
	}
	if !info.IsDir() {
		return errResp("not_a_directory", "Target path is not a directory")
	}

	dirEntries, err := os.ReadDir(target)
	if err != nil {
		if os.IsPermission(err) {
			return errResp("permission_denied", "OS denied listing this directory")
		}
		return errResp("read_dir_failed", err.Error())
	}

	entries := make([]Entry, 0, len(dirEntries))
	for _, de := range dirEntries {
		// Skip symlinks pointing outside the allowlisted root.
		childPath := filepath.Join(target, de.Name())
		if de.Type()&os.ModeSymlink != 0 {
			resolved, err := filepath.EvalSymlinks(childPath)
			if err != nil || !isWithinRoot(root.absPath, resolved) {
				continue
			}
		}
		fi, err := de.Info()
		if err != nil {
			continue
		}
		mode := fi.Mode()
		// Only expose regular files and directories (skip sockets, pipes, devices).
		if !mode.IsDir() && !mode.IsRegular() {
			continue
		}
		entryRel := de.Name()
		if normRel != "" {
			entryRel = normRel + "/" + de.Name()
		}
		entries = append(entries, Entry{
			Name:    de.Name(),
			RelPath: entryRel,
			IsDir:   mode.IsDir(),
			Size:    fi.Size(),
			ModTime: fi.ModTime().UTC(),
			Mode:    mode.Perm().String(),
		})
	}

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})

	truncated := false
	if len(entries) > MaxListItems {
		entries = entries[:MaxListItems]
		truncated = true
	}

	return Response{
		OK:        true,
		RootID:    root.ID,
		RelPath:   normRel,
		Entries:   entries,
		Truncated: truncated,
	}
}

func (b *Browser) handleRead(root Root, rel string) Response {
	if strings.TrimSpace(rel) == "" {
		return errResp("invalid_path", "File path is required")
	}
	target, normRel, err := b.resolveExisting(root, rel)
	if err != nil {
		if os.IsNotExist(err) {
			return errResp("not_found", "File not found")
		}
		if os.IsPermission(err) {
			return errResp("permission_denied", "OS denied access to this file")
		}
		return errResp("path_rejected", err.Error())
	}
	info, err := os.Stat(target)
	if err != nil {
		return errResp("stat_failed", err.Error())
	}
	if !info.Mode().IsRegular() {
		return errResp("not_a_file", "Only regular files can be read")
	}
	if info.Size() > MaxFileBytes {
		return errResp("file_too_large", fmt.Sprintf("File exceeds the %d MiB transfer limit", MaxFileBytes>>20))
	}

	f, err := os.Open(target)
	if err != nil {
		if os.IsPermission(err) {
			return errResp("permission_denied", "OS denied reading this file")
		}
		return errResp("read_failed", err.Error())
	}
	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, MaxFileBytes+1))
	if err != nil {
		return errResp("read_failed", err.Error())
	}
	if len(data) > MaxFileBytes {
		return errResp("file_too_large", fmt.Sprintf("File exceeds the %d MiB transfer limit", MaxFileBytes>>20))
	}

	sum := sha256.Sum256(data)
	return Response{
		OK:         true,
		RootID:     root.ID,
		RelPath:    normRel,
		Name:       filepath.Base(target),
		Size:       int64(len(data)),
		SHA256:     hex.EncodeToString(sum[:]),
		IsText:     looksLikeText(data),
		DataBase64: base64.StdEncoding.EncodeToString(data),
	}
}

func (b *Browser) handleWrite(root Root, rel, dataB64, expectedSHA string, overwrite bool) Response {
	if !b.allowWrite {
		return errResp("write_disabled", "File uploads are disabled on this agent (enable with --allow-file-write)")
	}
	cleaned, err := cleanRel(rel)
	if err != nil || cleaned == "" {
		return errResp("invalid_path", "A valid relative file path is required")
	}
	data, err := base64.StdEncoding.DecodeString(dataB64)
	if err != nil {
		return errResp("invalid_encoding", "File data must be valid base64")
	}
	if len(data) > MaxFileBytes {
		return errResp("file_too_large", fmt.Sprintf("Upload exceeds the %d MiB limit", MaxFileBytes>>20))
	}
	sum := sha256.Sum256(data)
	actualSHA := hex.EncodeToString(sum[:])
	if expectedSHA != "" && !strings.EqualFold(strings.TrimSpace(expectedSHA), actualSHA) {
		return errResp("checksum_mismatch", "Uploaded file checksum did not match expected SHA-256")
	}

	// Verify parent directory exists and resolves inside the allowlisted root.
	parentRel := filepath.Dir(cleaned)
	if parentRel == "." {
		parentRel = ""
	}
	parentAbs, _, err := b.resolveExisting(root, parentRel)
	if err != nil {
		return errResp("parent_not_found", "Target directory does not exist inside the allowlisted root")
	}
	parentInfo, err := os.Stat(parentAbs)
	if err != nil || !parentInfo.IsDir() {
		return errResp("parent_not_directory", "Target parent is not a directory")
	}

	baseName := filepath.Base(cleaned)
	if baseName == "." || baseName == ".." || baseName == "" {
		return errResp("invalid_path", "Invalid filename")
	}
	targetAbs := filepath.Join(parentAbs, baseName)
	if !isWithinRoot(root.absPath, targetAbs) || b.closed(root, targetAbs) {
		return errResp("path_rejected", "This place is not open for uploads")
	}

	if fi, err := os.Lstat(targetAbs); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 || fi.IsDir() {
			return errResp("invalid_target", "Refusing to overwrite a directory or symlink")
		}
		if !overwrite {
			return errResp("already_exists", "File already exists; confirm overwrite to replace it")
		}
	}

	tmp, err := os.CreateTemp(parentAbs, ".computehub-upload-*")
	if err != nil {
		return errResp("write_failed", "Failed to create temporary file: "+err.Error())
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return errResp("write_failed", err.Error())
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return errResp("write_failed", err.Error())
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		_ = os.Remove(tmpPath)
		return errResp("write_failed", err.Error())
	}
	if err := os.Rename(tmpPath, targetAbs); err != nil {
		_ = os.Remove(tmpPath)
		return errResp("write_failed", err.Error())
	}

	relOut, _ := filepath.Rel(root.absPath, targetAbs)
	return Response{
		OK:      true,
		RootID:  root.ID,
		RelPath: filepath.ToSlash(relOut),
		Name:    baseName,
		Size:    int64(len(data)),
		SHA256:  actualSHA,
	}
}

func looksLikeText(data []byte) bool {
	if len(data) == 0 {
		return true
	}
	sample := data
	if len(sample) > 8192 {
		sample = sample[:8192]
	}
	for _, b := range sample {
		if b == 0 {
			return false
		}
	}
	return utf8.Valid(sample)
}
