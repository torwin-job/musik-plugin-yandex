// Package filesave writes audio under a library root without leaving the root.
package filesave

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const MaxFileBytes = 1 << 30 // 1 GiB

var audioExts = map[string]struct{}{
	".mp3": {}, ".flac": {}, ".m4a": {}, ".wav": {}, ".ogg": {}, ".opus": {},
}

func SanitizeRelPath(raw string) (string, error) {
	raw = strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	raw = strings.TrimPrefix(raw, "/")
	if raw == "" {
		return "", errors.New("empty path")
	}
	parts := strings.Split(raw, "/")
	clean := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" || p == "." {
			continue
		}
		if p == ".." {
			return "", errors.New("invalid path")
		}
		if strings.HasPrefix(p, ".") {
			return "", errors.New("hidden path")
		}
		if strings.ContainsRune(p, 0) {
			return "", errors.New("invalid name")
		}
		clean = append(clean, p)
	}
	if len(clean) == 0 {
		return "", errors.New("empty path")
	}
	rel := filepath.Join(clean...)
	ext := strings.ToLower(filepath.Ext(rel))
	if _, ok := audioExts[ext]; !ok {
		return "", errors.New("unsupported format")
	}
	return rel, nil
}

func ResolveDest(root, rel string) (string, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", errors.New("library unavailable")
	}
	dest := filepath.Join(absRoot, rel)
	absDest, err := filepath.Abs(dest)
	if err != nil {
		return "", errors.New("invalid path")
	}
	relToRoot, err := filepath.Rel(absRoot, absDest)
	if err != nil || strings.HasPrefix(relToRoot, "..") || filepath.IsAbs(relToRoot) {
		return "", errors.New("invalid path")
	}
	return absDest, nil
}

func SaveFile(root, rel string, src io.Reader) (int64, error) {
	dest, err := ResolveDest(root, rel)
	if err != nil {
		return 0, err
	}
	absoluteRoot, err := filepath.Abs(root)
	if err != nil {
		return 0, err
	}
	relative, err := filepath.Rel(absoluteRoot, dest)
	if err != nil {
		return 0, err
	}
	contained, err := os.OpenRoot(absoluteRoot)
	if err != nil {
		return 0, errors.New("library unavailable")
	}
	defer contained.Close()
	if err := contained.MkdirAll(filepath.Dir(relative), 0o755); err != nil {
		return 0, errors.New("could not create directory")
	}

	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return 0, err
	}
	tmpName := filepath.Join(filepath.Dir(relative), ".upload-"+hex.EncodeToString(nonce[:])+".part")
	tmp, err := contained.OpenFile(tmpName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return 0, errors.New("could not create temporary file")
	}
	cleanup := true
	defer func() {
		_ = tmp.Close()
		if cleanup {
			_ = contained.Remove(tmpName)
		}
	}()

	n, err := io.Copy(tmp, io.LimitReader(src, MaxFileBytes+1))
	if err != nil {
		return 0, errors.New("write error")
	}
	if n > MaxFileBytes {
		return 0, errors.New("file too large")
	}
	if err := tmp.Chmod(0644); err != nil {
		return 0, errors.New("chmod error")
	}
	if err := tmp.Close(); err != nil {
		return 0, errors.New("write error")
	}
	if err := contained.Rename(tmpName, relative); err != nil {
		return 0, errors.New("could not save file")
	}
	cleanup = false
	return n, nil
}
