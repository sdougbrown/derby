package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

// BindPastedFiles accepts a session ID, never a client-selected destination.
func (s *CatalogService) BindPastedFiles(mux *http.ServeMux, directory func(context.Context, string) (string, error)) {
	mux.HandleFunc("POST /api/v1/pasted-files", func(w http.ResponseWriter, r *http.Request) {
		fail := func(status int, code string) {
			WriteError(w, r, &APIError{Status: status, Code: code, Message: "Cannot attach pasted file"})
		}
		if r.Header.Get("Content-Type") != "application/octet-stream" {
			WriteError(w, r, unsupportedUploadContentTypeError())
			return
		}
		id, name := r.URL.Query().Get("session_id"), r.URL.Query().Get("filename")
		if id == "" || len(name) > 255 || strings.Trim(name, ". ") == "" || strings.ContainsAny(name, `/\`) || strings.IndexFunc(name, unicode.IsControl) >= 0 {
			fail(http.StatusBadRequest, "invalid_request")
			return
		}
		limit := maxUploadBytes(s.config)
		if r.ContentLength > limit {
			fail(http.StatusRequestEntityTooLarge, "request_too_large")
			return
		}
		root, err := directory(r.Context(), id)
		if errors.Is(err, os.ErrNotExist) {
			fail(http.StatusNotFound, "not_found")
			return
		}
		if err != nil {
			fail(http.StatusServiceUnavailable, "service_unavailable")
			return
		}
		path, err := landFile(root, safeNormalizeFilename(name), http.MaxBytesReader(w, r.Body, limit))
		var tooLarge *http.MaxBytesError
		switch {
		case errors.As(err, &tooLarge):
			fail(http.StatusRequestEntityTooLarge, "request_too_large")
		case err != nil:
			fail(http.StatusServiceUnavailable, "service_unavailable")
		default:
			WriteData(w, r, http.StatusCreated, map[string]string{"path": path})
		}
	})
}

func landFile(root, name string, input io.Reader) (string, error) {
	before, err := os.Lstat(root)
	if err != nil || !before.IsDir() {
		return "", os.ErrInvalid
	}
	work, err := os.OpenRoot(root)
	if err != nil {
		return "", err
	}
	defer work.Close()
	if opened, err := work.Stat("."); err != nil || !os.SameFile(before, opened) {
		return "", os.ErrInvalid
	}
	if err := work.Mkdir("attachments", 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	info, err := work.Lstat("attachments")
	if err != nil || !info.IsDir() {
		return "", os.ErrInvalid
	}
	dir, err := work.OpenRoot("attachments")
	if err != nil {
		return "", err
	}
	defer dir.Close()
	if opened, err := dir.Stat("."); err != nil || !os.SameFile(info, opened) {
		return "", os.ErrInvalid
	}
	if err := writeNew(dir, ".gitignore", strings.NewReader("*\n")); errors.Is(err, os.ErrExist) {
		if ignore, err := dir.Lstat(".gitignore"); err != nil || !ignore.Mode().IsRegular() {
			return "", os.ErrInvalid
		}
	} else if err != nil {
		return "", err
	}
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for n := 0; n < 10000; n++ {
		candidate := name
		if n > 0 {
			suffix := fmt.Sprintf("-%d", n)
			if len(ext)+len(suffix) >= 255 {
				stem, ext = name, ""
			}
			candidate = stem[:min(len(stem), 255-len(ext)-len(suffix))] + suffix + ext
		}
		err := writeNew(dir, candidate, input)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		return "attachments/" + candidate, nil
	}
	return "", os.ErrExist
}

func writeNew(dir *os.Root, name string, input io.Reader) error {
	file, err := dir.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = io.Copy(file, input)
	if err = errors.Join(err, file.Close()); err != nil {
		_ = dir.Remove(name)
	}
	return err
}
