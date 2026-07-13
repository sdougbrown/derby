package fakenotify

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/platform"
)

var _ platform.Notifier = (*Service)(nil)

type Service struct {
	Root        string
	ArchivePath string
	tempRoot    bool
}

type archivedNotification struct {
	Title     string    `json:"title"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"created_at"`
}

func NewService(root string) (*Service, error) {
	cleaned, tempRoot, err := ensureRoot(root)
	if err != nil {
		return nil, err
	}

	return &Service{
		Root:        cleaned,
		ArchivePath: filepath.Join(cleaned, "notifications.ndjson"),
		tempRoot:    tempRoot,
	}, nil
}

func (s *Service) Notify(notification platform.Notification) error {
	record, err := json.Marshal(archivedNotification{
		Title:     notification.Title,
		Body:      notification.Body,
		CreatedAt: time.Now().UTC(),
	})
	if err != nil {
		return err
	}

	file, err := os.OpenFile(s.ArchivePath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer file.Close()

	_, err = file.Write(append(record, '\n'))
	return err
}

func (s *Service) Cleanup() error {
	if s.tempRoot {
		return os.RemoveAll(s.Root)
	}
	return nil
}

func ensureRoot(root string) (string, bool, error) {
	if strings.TrimSpace(root) == "" {
		created, err := os.MkdirTemp("", "derby-fake-notify-*")
		return created, true, err
	}
	cleaned := filepath.Clean(root)
	if err := os.MkdirAll(cleaned, 0o700); err != nil {
		return "", false, err
	}
	return cleaned, false, nil
}
