// Package source provides descriptor-rooted, no-symlink source inspection.
package source

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

var (
	ErrPathNotAllowed  = errors.New("source path not allowed")
	ErrNotFound        = errors.New("source path not found")
	ErrContentTooLarge = errors.New("source content too large")
	ErrNotText         = errors.New("source content is not UTF-8 text")
	ErrChanged         = errors.New("source changed during read")
	ErrStale           = errors.New("source content is stale")
	ErrLimit           = errors.New("source inspection limit reached")
)

const (
	MaxWireTextBytes = 1 << 20
	maxWalkEntries   = 10000
	maxWalkDepth     = 64
)

type Entry struct {
	Path       string
	Name       string
	Kind       string
	SizeBytes  int64
	ModifiedAt string
}

type TextFile struct {
	Path      string
	SizeBytes int64
	SHA256    string
	Text      string
	LineCount int
	identity  os.FileInfo
}

type Match struct {
	Path   string
	Line   int
	Column int
	Text   string
}

type Browser struct {
	rootPath          string
	root              *os.Root
	forbiddenSegments map[string]bool
	forbiddenPrefixes []string
	maxTextBytes      int64
}

func Open(rootPath string, forbiddenSegments, forbiddenPrefixes []string, maxTextBytes int) (*Browser, error) {
	before, err := os.Lstat(rootPath)
	if err != nil || !before.IsDir() || before.Mode()&os.ModeSymlink != 0 {
		return nil, ErrPathNotAllowed
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return nil, err
	}
	rootFile, err := root.Open(".")
	if err != nil {
		root.Close()
		return nil, err
	}
	opened, statErr := rootFile.Stat()
	closeErr := rootFile.Close()
	after, pathErr := os.Lstat(rootPath)
	if statErr != nil || closeErr != nil || pathErr != nil || after.Mode()&os.ModeSymlink != 0 || !os.SameFile(before, opened) || !os.SameFile(opened, after) {
		root.Close()
		return nil, ErrChanged
	}
	if maxTextBytes <= 0 {
		root.Close()
		return nil, fmt.Errorf("max text bytes must be positive")
	}
	segments := make(map[string]bool, len(forbiddenSegments))
	for _, value := range forbiddenSegments {
		segments[value] = true
	}
	return &Browser{rootPath: rootPath, root: root, forbiddenSegments: segments, forbiddenPrefixes: append([]string(nil), forbiddenPrefixes...), maxTextBytes: int64(maxTextBytes)}, nil
}

func (b *Browser) Close() error {
	if b == nil || b.root == nil {
		return nil
	}
	return b.root.Close()
}

func (b *Browser) ValidatePath(value string, allowEmpty bool) (string, error) {
	if value == "" && allowEmpty {
		return "", nil
	}
	if value == "" || len(value) > 4096 || !utf8.ValidString(value) || strings.IndexFunc(value, unicode.IsControl) >= 0 || strings.ContainsRune(value, 0) || strings.Contains(value, "\\") || strings.HasPrefix(value, "/") || strings.HasSuffix(value, "/") || strings.Contains(value, "//") {
		return "", ErrPathNotAllowed
	}
	segments := strings.Split(value, "/")
	for _, segment := range segments {
		if segment == "" || segment == "." || segment == ".." || strings.HasPrefix(segment, ".derby-edit-") || b.forbiddenSegments[segment] {
			return "", ErrPathNotAllowed
		}
		for _, prefix := range b.forbiddenPrefixes {
			if strings.HasPrefix(segment, prefix) {
				return "", ErrPathNotAllowed
			}
		}
	}
	if path.Clean(value) != value {
		return "", ErrPathNotAllowed
	}
	return value, nil
}

func (b *Browser) List(relative string) ([]Entry, error) {
	relative, err := b.ValidatePath(relative, true)
	if err != nil {
		return nil, err
	}
	name := relative
	if name == "" {
		name = "."
	}
	file, info, err := b.openNoSymlink(name, true)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	items, err := file.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	if err := b.verifyOpened(name, info); err != nil {
		return nil, err
	}
	result := make([]Entry, 0, len(items))
	for _, item := range items {
		child := item.Name()
		if _, err := b.ValidatePath(child, false); err != nil {
			continue
		}
		if item.Type()&os.ModeSymlink != 0 {
			continue
		}
		childInfo, err := item.Info()
		if err != nil {
			return nil, err
		}
		kind := ""
		size := int64(0)
		switch {
		case childInfo.IsDir():
			kind = "directory"
		case childInfo.Mode().IsRegular():
			kind, size = "file", childInfo.Size()
		default:
			continue
		}
		childPath := child
		if relative != "" {
			childPath = relative + "/" + child
		}
		if _, err := b.ValidatePath(childPath, false); err != nil {
			continue
		}
		result = append(result, Entry{Path: childPath, Name: child, Kind: kind, SizeBytes: size, ModifiedAt: childInfo.ModTime().UTC().Format(time.RFC3339)})
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Path < result[j].Path })
	return result, nil
}

// OpenRegular opens an allowed regular file by descriptor without following symlinks.
func (b *Browser) OpenRegular(relative string) (*os.File, os.FileInfo, error) {
	relative, err := b.ValidatePath(relative, false)
	if err != nil {
		return nil, nil, err
	}
	return b.openNoSymlink(relative, false)
}

func (b *Browser) ReadText(relative string, wireLimit int64) (TextFile, error) {
	relative, err := b.ValidatePath(relative, false)
	if err != nil {
		return TextFile{}, err
	}
	limit := b.maxTextBytes
	if wireLimit > 0 && wireLimit < limit {
		limit = wireLimit
	}
	file, before, err := b.openNoSymlink(relative, false)
	if err != nil {
		return TextFile{}, err
	}
	defer file.Close()
	if before.Size() > limit {
		return TextFile{}, ErrContentTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return TextFile{}, err
	}
	if int64(len(data)) > limit {
		return TextFile{}, ErrContentTooLarge
	}
	after, err := file.Stat()
	if err != nil {
		return TextFile{}, err
	}
	if !os.SameFile(before, after) || before.Size() != after.Size() || int64(len(data)) != after.Size() || !before.ModTime().Equal(after.ModTime()) {
		return TextFile{}, ErrChanged
	}
	if err := b.verifyOpened(relative, after); err != nil {
		return TextFile{}, err
	}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return TextFile{}, ErrNotText
	}
	sum := sha256.Sum256(data)
	lineCount := 0
	if len(data) > 0 {
		lineCount = bytes.Count(data, []byte{'\n'})
		if data[len(data)-1] != '\n' {
			lineCount++
		}
	}
	return TextFile{Path: relative, SizeBytes: int64(len(data)), SHA256: hex.EncodeToString(sum[:]), Text: string(data), LineCount: lineCount, identity: after}, nil
}

func (b *Browser) ReplaceText(relative, expectedSHA, newText string, wireLimit int64) (TextFile, error) {
	if !utf8.ValidString(newText) || strings.IndexByte(newText, 0) >= 0 {
		return TextFile{}, ErrNotText
	}
	limit := b.maxTextBytes
	if wireLimit > 0 && wireLimit < limit {
		limit = wireLimit
	}
	if int64(len(newText)) > limit {
		return TextFile{}, ErrContentTooLarge
	}
	current, err := b.ReadText(relative, wireLimit)
	if err != nil {
		return TextFile{}, err
	}
	if current.SHA256 != expectedSHA {
		return TextFile{}, ErrStale
	}
	parent, base := path.Split(relative)
	parent = strings.TrimSuffix(parent, "/")
	sum := sha256.Sum256([]byte(newText))
	var nonce [12]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return TextFile{}, err
	}
	temporary := path.Join(parent, ".derby-edit-"+base+"-"+hex.EncodeToString(nonce[:]))
	file, err := b.root.OpenFile(temporary, os.O_CREATE|os.O_EXCL|os.O_WRONLY, current.identity.Mode().Perm())
	if err != nil {
		return TextFile{}, err
	}
	published := false
	defer func() {
		if !published {
			_ = b.root.Remove(temporary)
		}
	}()
	data := []byte(newText)
	written, writeErr := file.Write(data)
	if writeErr == nil && written != len(data) {
		writeErr = io.ErrShortWrite
	}
	if writeErr == nil {
		writeErr = file.Chmod(current.identity.Mode().Perm())
	}
	if writeErr == nil {
		writeErr = file.Sync()
	}
	if closeErr := file.Close(); writeErr == nil {
		writeErr = closeErr
	}
	if writeErr != nil {
		return TextFile{}, writeErr
	}
	pathInfo, err := b.root.Lstat(relative)
	if err != nil || pathInfo.Mode()&os.ModeSymlink != 0 || !os.SameFile(current.identity, pathInfo) {
		return TextFile{}, ErrChanged
	}
	verify, err := b.ReadText(relative, wireLimit)
	if err != nil {
		return TextFile{}, err
	}
	if verify.SHA256 != expectedSHA {
		return TextFile{}, ErrStale
	}
	if err := b.root.Rename(temporary, relative); err != nil {
		return TextFile{}, err
	}
	published = true
	directoryName := parent
	if directoryName == "" {
		directoryName = "."
	}
	directory, err := b.root.Open(directoryName)
	if err != nil {
		return TextFile{}, err
	}
	syncErr := directory.Sync()
	closeErr := directory.Close()
	if syncErr != nil {
		return TextFile{}, syncErr
	}
	if closeErr != nil {
		return TextFile{}, closeErr
	}
	return TextFile{Path: relative, SizeBytes: int64(len(data)), SHA256: hex.EncodeToString(sum[:]), Text: newText, LineCount: countLines(data)}, nil
}

func countLines(data []byte) int {
	if len(data) == 0 {
		return 0
	}
	count := bytes.Count(data, []byte{'\n'})
	if data[len(data)-1] != '\n' {
		count++
	}
	return count
}

func (b *Browser) WalkText(ctx context.Context, start, fileGlob string, visit func(TextFile) bool) (bool, error) {
	start, err := b.ValidatePath(start, true)
	if err != nil {
		return false, err
	}
	if fileGlob != "" {
		if _, err := path.Match(fileGlob, "probe"); err != nil {
			return false, err
		}
	}
	queue := []string{start}
	seen := 0
	for len(queue) > 0 {
		if err := ctx.Err(); err != nil {
			return true, nil
		}
		directory := queue[0]
		queue = queue[1:]
		depth := 0
		if directory != "" {
			depth = strings.Count(directory, "/") + 1
		}
		if depth > maxWalkDepth {
			return true, nil
		}
		entries, err := b.List(directory)
		if err != nil {
			if directory != "" && errors.Is(err, ErrPathNotAllowed) {
				file, fileErr := b.ReadText(directory, b.maxTextBytes)
				if fileErr != nil {
					return false, fileErr
				}
				if fileGlob != "" {
					full, _ := path.Match(fileGlob, file.Path)
					base, _ := path.Match(fileGlob, path.Base(file.Path))
					if !full && !base {
						return false, nil
					}
				}
				return !visit(file), nil
			}
			return false, err
		}
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return true, nil
			}
			seen++
			if seen > maxWalkEntries {
				return true, nil
			}
			if entry.Kind == "directory" {
				queue = append(queue, entry.Path)
				continue
			}
			if fileGlob != "" {
				fullMatch, _ := path.Match(fileGlob, entry.Path)
				baseMatch, _ := path.Match(fileGlob, path.Base(entry.Path))
				if !fullMatch && !baseMatch {
					continue
				}
			}
			text, err := b.ReadText(entry.Path, b.maxTextBytes)
			if errors.Is(err, ErrContentTooLarge) || errors.Is(err, ErrNotText) || errors.Is(err, ErrChanged) || errors.Is(err, ErrPathNotAllowed) {
				continue
			}
			if err != nil {
				return false, err
			}
			if !visit(text) {
				return true, nil
			}
		}
		sort.Strings(queue)
	}
	return false, nil
}

func (b *Browser) openNoSymlink(relative string, directory bool) (*os.File, os.FileInfo, error) {
	var pathInfo os.FileInfo
	if relative != "." {
		current := ""
		for index, segment := range strings.Split(relative, "/") {
			if current == "" {
				current = segment
			} else {
				current += "/" + segment
			}
			info, err := b.root.Lstat(current)
			if os.IsNotExist(err) {
				return nil, nil, ErrNotFound
			}
			if err != nil {
				return nil, nil, err
			}
			if info.Mode()&os.ModeSymlink != 0 {
				return nil, nil, ErrPathNotAllowed
			}
			pathInfo = info
			if index < len(strings.Split(relative, "/"))-1 && !info.IsDir() {
				return nil, nil, ErrNotFound
			}
		}
	}
	if pathInfo != nil && ((directory && !pathInfo.IsDir()) || (!directory && !pathInfo.Mode().IsRegular())) {
		return nil, nil, ErrPathNotAllowed
	}
	file, err := b.root.Open(relative)
	if os.IsNotExist(err) {
		return nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %v", ErrPathNotAllowed, err)
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, nil, err
	}
	if (directory && !info.IsDir()) || (!directory && !info.Mode().IsRegular()) {
		file.Close()
		return nil, nil, ErrPathNotAllowed
	}
	if err := b.verifyOpened(relative, info); err != nil {
		file.Close()
		return nil, nil, err
	}
	return file, info, nil
}

func (b *Browser) verifyOpened(relative string, opened os.FileInfo) error {
	info, err := b.root.Lstat(relative)
	if os.IsNotExist(err) {
		return ErrChanged
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !os.SameFile(opened, info) {
		return ErrPathNotAllowed
	}
	return nil
}
