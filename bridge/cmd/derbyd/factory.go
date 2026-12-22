package main

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"sync"

	"github.com/sdougbrown/derby/bridge/internal/domain"
	"github.com/sdougbrown/derby/bridge/internal/ledger"
	"github.com/sdougbrown/derby/bridge/internal/projects"
	"github.com/sdougbrown/derby/bridge/internal/store"
	"github.com/sdougbrown/poo/core"
	"github.com/sdougbrown/poo/session"
	"github.com/sdougbrown/poo/wire"
	"github.com/sdougbrown/poo/wire/protocol"
)

type sessionFactory struct {
	wire.Factory // Preserve native capabilities and behavior we don't override.
	lister       wire.SessionLister
	projects     func() ([]projects.ProjectRecord, error)
	workspaces   string
	profile      string
	bindings     *store.Bindings
	requests     *admissions
	openings     sync.WaitGroup
	publication  sync.RWMutex
}

func newSessionFactory(factory wire.Factory, lister wire.SessionLister, projects func() ([]projects.ProjectRecord, error), root, profile string) (*sessionFactory, error) {
	workspaces := filepath.Join(root, "workspaces")
	if err := store.EnsurePrivateDirectory(workspaces); err != nil {
		return nil, err
	}
	bindings, err := store.OpenBindings(filepath.Join(root, "bindings.json"))
	if err != nil {
		return nil, err
	}
	return &sessionFactory{Factory: factory, lister: lister, projects: projects, workspaces: workspaces, profile: profile, bindings: bindings}, nil
}

func (f *sessionFactory) DefaultProfile() string {
	if f.profile != "" {
		return f.profile
	}
	return f.Factory.DefaultProfile()
}

func (f *sessionFactory) Create(ctx context.Context, p protocol.CreateParams, env wire.FactoryEnv) (*core.Session, *wire.Info, error) {
	done, ok := f.requests.begin()
	if !ok {
		return nil, nil, unavailable(errDraining)
	}
	defer done()
	if p.SessionDir != "" {
		return nil, nil, sessionDirOverride
	}
	var projectID string
	if p.WorkingDir == "-" {
		workspace, err := os.MkdirTemp(f.workspaces, "session-")
		if err != nil {
			return nil, nil, unavailable(err)
		}
		p.WorkingDir = workspace
	} else {
		projectID = p.WorkingDir
		root, err := f.projectRoot(projectID)
		if err != nil {
			return nil, nil, err
		}
		p.WorkingDir = root
	}
	f.publication.Lock()
	defer f.publication.Unlock()
	if p.Profile == "" {
		p.Profile = f.profile
	}
	sess, info, err := f.Factory.Create(ctx, p, env)
	if err != nil {
		if projectID == "" {
			// The workspace is new and was never published. Remove it only if empty.
			_ = os.Remove(p.WorkingDir)
		}
		return nil, nil, err
	}
	return f.publish(sess, info, projectID)
}

var sessionDirOverride = &session.Error{Code: protocol.DataInvalidParams, Message: "session_dir overrides are not allowed"}

func unavailable(err error) error { return &session.Error{Code: "service_unavailable", Err: err} }

func (f *sessionFactory) projectRoot(id string) (string, error) {
	if err := domain.ValidateProjectID("project_id", id); err != nil {
		return "", &session.Error{Code: "path_not_allowed", Message: "working_dir must be a registered project slug or -"}
	}
	rows, err := f.projects()
	if err != nil {
		return "", unavailable(err)
	}
	for _, project := range rows {
		if project.ProjectID != id {
			continue
		}
		root, err := ledger.CanonicalRoot(project.RootPath)
		if err != nil || root != project.RootPath || ledger.RootHash(root) != project.RootHash {
			return "", &session.Error{Code: "service_unavailable", Message: "registered project root no longer matches", Err: err}
		}
		return root, nil
	}
	return "", &session.Error{Code: "not_found", Message: "project not found"}
}

func (f *sessionFactory) publish(sess *core.Session, info *wire.Info, projectID string) (*core.Session, *wire.Info, error) {
	if err := f.bindings.Publish(sess.ID(), projectID, ""); err != nil {
		return nil, nil, unavailable(errors.Join(err, sess.Close(), info.Release()))
	}
	f.trackOpening(info)
	return sess, info, nil
}

func (f *sessionFactory) trackOpening(info *wire.Info) {
	f.openings.Add(1)
	release := info.Release
	info.Release = sync.OnceValue(func() error {
		defer f.openings.Done()
		return release()
	})
}

func (f *sessionFactory) Load(ctx context.Context, p protocol.LoadParams, env wire.FactoryEnv) (*core.Session, *wire.Info, error) {
	done, ok := f.requests.begin()
	if !ok {
		return nil, nil, unavailable(errDraining)
	}
	defer done()
	if p.SessionDir != "" {
		return nil, nil, sessionDirOverride
	}
	if err := session.ValidateID(p.SessionID); err != nil {
		return nil, nil, err
	}
	sess, info, err := f.Factory.Load(ctx, p, env)
	if err == nil {
		f.trackOpening(info)
	}
	return sess, info, err
}

func (f *sessionFactory) ListSessions(ctx context.Context, p protocol.ListParams) (protocol.ListResult, error) {
	done, ok := f.requests.begin()
	if !ok {
		return protocol.ListResult{}, unavailable(errDraining)
	}
	defer done()
	// Native create and fork write the record before the project binding.
	f.publication.RLock()
	defer f.publication.RUnlock()
	lookup := f.bindings.View()
	// The native lister already reads and sorts the store once. Apply
	// visibility to that range before taking the caller's page.
	result, err := f.lister.ListSessions(ctx, protocol.ListParams{Before: p.Before, Limit: math.MaxInt})
	if err != nil {
		return protocol.ListResult{}, err
	}
	visible := result.Sessions[:0]
	for _, row := range result.Sessions {
		if b, ok := lookup(row.SessionID); ok && b.Deleted {
			continue
		}
		if len(visible) == p.Limit {
			return protocol.ListResult{Sessions: visible, HasMore: true}, nil
		}
		visible = append(visible, row)
	}
	return protocol.ListResult{Sessions: visible}, nil
}

func (f *sessionFactory) sessionDirectory(ctx context.Context, id string) (string, error) {
	page, err := f.ListSessions(ctx, protocol.ListParams{Limit: math.MaxInt})
	if err != nil {
		return "", err
	}
	for _, row := range page.Sessions {
		if row.SessionID == id && filepath.IsAbs(row.WorkingDir) {
			root, err := ledger.CanonicalRoot(row.WorkingDir)
			if err == nil && root == row.WorkingDir {
				return root, nil
			}
			return "", ledger.ErrUnsafe
		}
	}
	return "", os.ErrNotExist
}

func (f *sessionFactory) Fork(ctx context.Context, p protocol.ForkParams, env wire.FactoryEnv) (*core.Session, *wire.Info, error) {
	done, admitted := f.requests.begin()
	if !admitted {
		return nil, nil, unavailable(errDraining)
	}
	defer done()
	if p.SessionDir != "" {
		return nil, nil, sessionDirOverride
	}
	forker, ok := f.Factory.(wire.Forker)
	if !ok {
		return nil, nil, &session.Error{Code: protocol.DataUnsupportedMode, Message: "this session store does not support fork"}
	}
	f.publication.Lock()
	defer f.publication.Unlock()
	b, _ := f.bindings.Lookup(p.SessionID)
	sess, info, err := forker.Fork(ctx, p, env)
	if err != nil {
		return nil, nil, err
	}
	return f.publish(sess, info, b.ProjectID)
}
