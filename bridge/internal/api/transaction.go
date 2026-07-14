package api

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/sdougbrown/derby/bridge/internal/platform"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

const catalogTransactionSchema = "derby.catalog-transaction.v1"

type catalogTransaction struct {
	SchemaVersion string                   `json:"schema_version"`
	Files         []catalogTransactionFile `json:"files"`
}

type catalogTransactionFile struct {
	Name string          `json:"name"`
	Data json.RawMessage `json:"data"`
}

type transactionTarget struct {
	path  string
	value any
}

var catalogTransactionNames = map[string]bool{
	"approval-payloads.json": true,
	"approvals.json":         true,
	"automations.json":       true,
	"backends.json":          true,
	"conversations.json":     true,
	"idempotency.json":       true,
	"messages.json":          true,
	"owner-credential.json":  true,
	"projects.json":          true,
	"tasks.json":             true,
	"work.json":              true,
}

func (s *CatalogService) writeCatalogTransaction(targets ...transactionTarget) error {
	if len(targets) == 0 {
		return nil
	}
	if _, err := os.Lstat(s.paths.Transaction); err == nil {
		return fmt.Errorf("pending catalog transaction requires recovery")
	} else if !os.IsNotExist(err) {
		return err
	}
	transaction := catalogTransaction{SchemaVersion: catalogTransactionSchema, Files: make([]catalogTransactionFile, 0, len(targets))}
	seen := map[string]bool{}
	for _, target := range targets {
		name := filepath.Base(target.path)
		if !catalogTransactionNames[name] || filepath.Dir(target.path) != filepath.Dir(s.paths.Transaction) {
			return fmt.Errorf("unsupported catalog transaction target %q", target.path)
		}
		if seen[name] {
			return fmt.Errorf("duplicate catalog transaction target %q", name)
		}
		seen[name] = true
		data, err := json.Marshal(target.value)
		if err != nil {
			return err
		}
		transaction.Files = append(transaction.Files, catalogTransactionFile{Name: name, Data: data})
	}
	sort.Slice(transaction.Files, func(i, j int) bool { return transaction.Files[i].Name < transaction.Files[j].Name })
	if err := store.WriteJSONAtomic(s.paths.Transaction, transaction); err != nil {
		return err
	}
	return s.applyCatalogTransaction(transaction)
}

func (s *CatalogService) recoverCatalogTransaction() error {
	if _, err := os.Lstat(s.paths.Transaction); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	transaction, err := store.ReadJSON[catalogTransaction](s.paths.Transaction)
	if err != nil {
		return err
	}
	return s.applyCatalogTransaction(transaction)
}

func (s *CatalogService) applyCatalogTransaction(transaction catalogTransaction) error {
	if err := transaction.Validate(); err != nil {
		return err
	}
	root := filepath.Dir(s.paths.Transaction)
	for _, file := range transaction.Files {
		if err := store.WriteJSONAtomic(filepath.Join(root, file.Name), file.Data); err != nil {
			return err
		}
	}
	if err := os.Remove(s.paths.Transaction); err != nil {
		return err
	}
	return platform.SyncDir(root)
}

func (t catalogTransaction) Validate() error {
	if t.SchemaVersion != catalogTransactionSchema {
		return fmt.Errorf("unsupported catalog transaction schema %q", t.SchemaVersion)
	}
	if len(t.Files) == 0 || len(t.Files) > len(catalogTransactionNames) {
		return fmt.Errorf("catalog transaction files must not be empty")
	}
	seen := map[string]bool{}
	previous := ""
	for _, file := range t.Files {
		if !catalogTransactionNames[file.Name] || filepath.Base(file.Name) != file.Name {
			return fmt.Errorf("unsupported catalog transaction file %q", file.Name)
		}
		if seen[file.Name] || (previous != "" && file.Name <= previous) {
			return fmt.Errorf("catalog transaction files must be unique and sorted")
		}
		if len(file.Data) == 0 || !json.Valid(file.Data) {
			return fmt.Errorf("catalog transaction file %q contains invalid JSON", file.Name)
		}
		seen[file.Name] = true
		previous = file.Name
	}
	return nil
}
