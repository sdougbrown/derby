package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/sdougbrown/derby/bridge/internal/events"
	"github.com/sdougbrown/derby/bridge/internal/jobs"
	"github.com/sdougbrown/derby/bridge/internal/ledger"
	"github.com/sdougbrown/derby/bridge/internal/lifecycle"
	"github.com/sdougbrown/derby/bridge/internal/platform"
	"github.com/sdougbrown/derby/bridge/internal/projects"
	"github.com/sdougbrown/derby/bridge/internal/runconfig"
	derbyruntime "github.com/sdougbrown/derby/bridge/internal/runtime"
	"github.com/sdougbrown/derby/bridge/internal/scheduler"
	"github.com/sdougbrown/derby/bridge/internal/store"
	"github.com/sdougbrown/derby/bridge/internal/uploads"
)

type ManagedInstances interface {
	Ensure(context.Context, string, lifecycle.ProjectBinding) (*lifecycle.Lease, error)
	PruneIdle(context.Context) (int, error)
	ShutdownAll(context.Context) error
}

type RuntimeOptions struct {
	Agent       derbyruntime.AgentRuntime
	Instances   ManagedInstances
	Segments    *lifecycle.SegmentStore
	CancelGrace time.Duration
}

type jobSupervisor struct {
	service     *CatalogService
	runtime     derbyruntime.AgentRuntime
	instances   ManagedInstances
	segments    *lifecycle.SegmentStore
	scheduler   *scheduler.Scheduler
	cancelGrace time.Duration
	stopMu      sync.Mutex
	idleCancel  context.CancelFunc
	idleDone    chan struct{}
}

func (s *CatalogService) StartRuntime(options RuntimeOptions) error {
	if options.Agent == nil {
		return nil
	}
	if options.Segments == nil {
		return fmt.Errorf("Pi segment store is required when runtime execution is enabled")
	}
	if options.CancelGrace <= 0 {
		options.CancelGrace = 2 * time.Second
	}
	supervisor := &jobSupervisor{service: s, runtime: options.Agent, instances: options.Instances, segments: options.Segments, cancelGrace: options.CancelGrace}
	scheduled, err := scheduler.NewScheduler(scheduler.Config{MaxConcurrentJobs: s.config.Limits.Jobs.MaxConcurrentJobs}, supervisor.execute)
	if err != nil {
		return err
	}
	supervisor.scheduler = scheduled
	s.mu.Lock()
	if s.supervisor != nil {
		s.mu.Unlock()
		return fmt.Errorf("runtime already started")
	}
	s.supervisor = supervisor
	snapshot, err := s.loadSnapshot()
	if err != nil {
		s.supervisor = nil
		s.mu.Unlock()
		return err
	}
	jobsToQueue := append([]jobs.Record(nil), snapshot.Work.Jobs...)
	seenJobs := make(map[string]bool, len(jobsToQueue))
	for _, job := range jobsToQueue {
		if seenJobs[job.JobID] {
			s.supervisor = nil
			s.mu.Unlock()
			return fmt.Errorf("duplicate job identity %s", job.JobID)
		}
		seenJobs[job.JobID] = true
	}
	changed := false
	for i := range snapshot.Work.Jobs {
		job := snapshot.Work.Jobs[i]
		journal, journalErr := events.OpenJournal(s.journalPath(job.JobID), streamID(job.JobID), job.JobID, s.config.Limits.Events.MaxJournalBytes, s.now)
		if journalErr != nil {
			s.supervisor = nil
			s.mu.Unlock()
			return fmt.Errorf("open runtime journal for %s: %w", job.JobID, journalErr)
		}
		ownership, ownershipErr := s.readOwnership(job.JobID)
		hasOwnership := ownershipErr == nil
		hadOwnership := hasOwnership
		if ownershipErr != nil && !os.IsNotExist(ownershipErr) {
			s.supervisor = nil
			s.mu.Unlock()
			return fmt.Errorf("read ownership for %s: %w", job.JobID, ownershipErr)
		}
		if hasOwnership {
			reconcileCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			result, _ := options.Agent.Reconcile(reconcileCtx, ownership)
			cancel()
			if result.State == derbyruntime.ReconcileGone || result.State == derbyruntime.ReconcileTerminated {
				if err := s.removeOwnership(job.JobID); err != nil {
					s.supervisor = nil
					s.mu.Unlock()
					return fmt.Errorf("remove reconciled ownership for %s: %w", job.JobID, err)
				}
				hasOwnership = false
			}
		}
		if job.State == jobs.StateWorking || job.State == jobs.StateCancelling || (job.State == jobs.StateQueued && hadOwnership) {
			previous := job.State
			job.State = jobs.StateRecovered
			job.UpdatedAt = s.nowRFC3339()
			code := "runtime_recovered"
			text := "runtime interrupted during bridge restart; explicit retry is required"
			statusID := deterministicID("msg", "runtimeStatus", job.JobID+":"+string(job.State))
			snapshot.Messages.Messages = upsertMessage(snapshot.Messages.Messages, messageRecord{MessageID: statusID, ConversationID: job.ConversationID, JobID: &job.JobID, Role: messageRoleStatus, CreatedAt: s.nowRFC3339(), Text: &text, StatusCode: &code})
			recoveredSnapshot := buildJobSnapshotPayload(job, snapshot.Messages.Messages, nil)
			currentSnapshot := func() (events.JobSnapshotPayload, error) { return recoveredSnapshot, nil }
			if _, _, err := s.appendJournalEvent(job.JobID, journal, func() (events.Envelope, error) {
				return journal.AppendState(jobs.StateRecovered, &previous, code, text)
			}, currentSnapshot); err != nil {
				s.supervisor = nil
				s.mu.Unlock()
				return fmt.Errorf("append recovered runtime journal for %s: %w", job.JobID, err)
			}
			if _, _, err := s.appendJournalEvent(job.JobID, journal, func() (events.Envelope, error) {
				return journal.AppendSnapshot(recoveredSnapshot)
			}, currentSnapshot); err != nil {
				s.supervisor = nil
				s.mu.Unlock()
				return fmt.Errorf("append recovered runtime snapshot for %s: %w", job.JobID, err)
			}
			snapshot.Work.Jobs[i] = job
			changed = true
		}
	}
	if changed {
		if err := s.writeCatalogTransaction(transactionTarget{path: s.paths.Work, value: snapshot.Work}, transactionTarget{path: s.paths.Messages, value: snapshot.Messages}); err != nil {
			s.supervisor = nil
			s.mu.Unlock()
			return err
		}
	}
	s.mu.Unlock()
	sort.Slice(jobsToQueue, func(i, j int) bool {
		if jobsToQueue[i].CreatedAt == jobsToQueue[j].CreatedAt {
			return jobsToQueue[i].JobID < jobsToQueue[j].JobID
		}
		return jobsToQueue[i].CreatedAt < jobsToQueue[j].CreatedAt
	})
	for _, job := range jobsToQueue {
		current, ok := s.runtimeJob(job.JobID)
		if ok && current.State == jobs.StateQueued {
			if _, err := os.Stat(s.ownershipPath(job.JobID)); err == nil {
				continue
			}
			if err := supervisor.scheduler.Submit(current); err != nil {
				stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				_ = supervisor.Stop(stopCtx)
				cancel()
				s.mu.Lock()
				s.supervisor = nil
				s.mu.Unlock()
				return err
			}
		}
	}
	if supervisor.instances != nil {
		idleCtx, idleCancel := context.WithCancel(context.Background())
		supervisor.idleCancel = idleCancel
		supervisor.idleDone = make(chan struct{})
		go supervisor.pruneIdleLoop(idleCtx)
	}
	return nil
}

func (s *CatalogService) StopRuntime(ctx context.Context) error {
	if err := s.StopUploadMaintenance(ctx); err != nil {
		return err
	}
	s.mu.RLock()
	supervisor := s.supervisor
	s.mu.RUnlock()
	if supervisor == nil {
		return nil
	}
	if err := supervisor.Stop(ctx); err != nil {
		return err
	}
	root, _ := s.runtimeControlRoot()
	_ = os.Remove(root)
	return nil
}
func (s *jobSupervisor) pruneIdleLoop(ctx context.Context) {
	defer close(s.idleDone)
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_, _ = s.instances.PruneIdle(ctx)
		}
	}
}

func (s *jobSupervisor) Stop(ctx context.Context) error {
	s.stopMu.Lock()
	defer s.stopMu.Unlock()
	if s.idleCancel != nil {
		s.idleCancel()
		select {
		case <-s.idleDone:
			s.idleCancel = nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if err := s.scheduler.Stop(ctx); err != nil {
		return err
	}
	if err := s.runtime.Shutdown(ctx); err != nil {
		return err
	}
	if s.instances != nil {
		return s.instances.ShutdownAll(ctx)
	}
	return nil
}

func (s *jobSupervisor) execute(ctx context.Context, scheduled jobs.Record) error {
	if current, ok := s.service.runtimeJob(scheduled.JobID); ok && current.State == jobs.StateCancelling {
		return errors.Join(context.Canceled, s.service.transitionRuntimeJob(current.JobID, jobs.ActionFinalizeCancel, "cancelled", "cancelled before launch"))
	}
	job, prompt, err := s.service.prepareRuntimeJob(scheduled.JobID)
	if err != nil {
		return errors.Join(err, s.service.failQueuedJob(scheduled.JobID, "launch_validation_failed"))
	}
	journal, err := events.OpenJournal(s.service.journalPath(job.JobID), streamID(job.JobID), job.JobID, s.service.config.Limits.Events.MaxJournalBytes, s.service.now)
	if err != nil {
		return errors.Join(err, s.service.failQueuedJob(job.JobID, "journal_unavailable"))
	}
	messageID := deterministicID("msg", "assistantAnswer", job.JobID)
	answer := events.NewBoundedText(1 << 20)
	answerStarted := false
	answerOverride := func() *string {
		if !answerStarted {
			return nil
		}
		text := answer.String()
		return &text
	}
	currentSnapshot := func() (events.JobSnapshotPayload, error) {
		return s.service.currentJobSnapshot(job.JobID, answerOverride())
	}
	request, lease, err := s.launchRequest(ctx, job, prompt)
	if err != nil {
		return errors.Join(err, s.finishFailure(job, journal, messageID, "backend_unavailable", nil))
	}
	if lease != nil {
		defer lease.Release()
	}
	if ctx.Err() != nil {
		return errors.Join(ctx.Err(), s.finishCancellation(job, journal, messageID, nil))
	}
	run, err := s.runtime.Launch(ctx, request, func(ownership derbyruntime.ProcessOwnership) error { return s.service.persistOwnership(ownership) })
	if err != nil {
		s.reconcileLaunchOwnership(job.JobID)
		return errors.Join(err, s.finishFailure(job, journal, messageID, "launch_failed", nil))
	}
	if ctx.Err() != nil {
		result := s.stopRun(run)
		cleanupErr := s.service.removeOwnershipIfExited(job.JobID, result)
		return errors.Join(ctx.Err(), result.Err, cleanupErr, s.finishCancellation(job, journal, messageID, nil))
	}
	// The queued job is durable launch intent. Avenor ownership is persisted by
	// Launch before Derby advances the authoritative job to working.
	if err := s.service.transitionRuntimeJob(job.JobID, jobs.ActionStart, "", ""); err != nil {
		result := s.stopRun(run)
		cleanupErr := s.service.removeOwnershipIfExited(job.JobID, result)
		return errors.Join(err, result.Err, cleanupErr, s.finishFailure(job, journal, messageID, "state_transition_failed", nil))
	}
	previous := jobs.StateQueued
	if _, _, err := s.service.appendJournalEvent(job.JobID, journal, func() (events.Envelope, error) {
		return journal.AppendState(jobs.StateWorking, &previous, "", "")
	}, currentSnapshot); err != nil {
		result := s.stopRun(run)
		cleanupErr := s.service.removeOwnershipIfExited(job.JobID, result)
		return errors.Join(err, result.Err, cleanupErr, s.finishFailure(job, journal, messageID, "journal_unavailable", nil))
	}
	lastProjectionFlush := time.Time{}
	lastSnapshotFlush := time.Time{}
	if err := s.service.maybeCheckpointJobSnapshot(job.JobID, nil, journal, &lastSnapshotFlush, true); err != nil {
		result := s.stopRun(run)
		cleanupErr := s.service.removeOwnershipIfExited(job.JobID, result)
		return errors.Join(err, result.Err, cleanupErr, s.finishFailure(job, journal, messageID, "journal_unavailable", nil))
	}
	for {
		select {
		case event, ok := <-run.Events():
			if !ok {
				goto finished
			}
			switch event.Kind {
			case derbyruntime.EventSessionStarted:
				var generation *string
				if request.BackendGeneration != "" {
					generation = &request.BackendGeneration
				}
				if _, err := s.segments.Record(job.ConversationID, job.JobID, job.ResolvedRunConfig.BackendKind, job.ResolvedRunConfig.BackendInstanceID, generation, event.SessionID); err != nil {
					result := s.stopRun(run)
					cleanupErr := s.service.removeOwnershipIfExited(job.JobID, result)
					return errors.Join(err, result.Err, cleanupErr, s.finishFailure(job, journal, messageID, "session_persist_failed", answerOverride()))
				}
			case derbyruntime.EventAnswerDelta:
				accepted := answer.Append(event.Text)
				if accepted == "" {
					continue
				}
				skipCurrentJournal := false
				if !answerStarted {
					if _, absorbed, err := s.service.appendJournalEvent(job.JobID, journal, func() (events.Envelope, error) {
						return journal.AppendAnswerStart(messageID)
					}, currentSnapshot); err != nil {
						result := s.stopRun(run)
						cleanupErr := s.service.removeOwnershipIfExited(job.JobID, result)
						return errors.Join(err, result.Err, cleanupErr, s.finishFailure(job, journal, messageID, "journal_limit", answerOverride()))
					} else {
						skipCurrentJournal = absorbed
					}
					answerStarted = true
				}
				if !skipCurrentJournal {
					for _, delta := range splitEventDelta(accepted) {
						if _, absorbed, err := s.service.appendJournalEvent(job.JobID, journal, func() (events.Envelope, error) {
							return journal.AppendAnswerDelta(messageID, delta)
						}, currentSnapshot); err != nil {
							result := s.stopRun(run)
							cleanupErr := s.service.removeOwnershipIfExited(job.JobID, result)
							return errors.Join(err, result.Err, cleanupErr, s.finishFailure(job, journal, messageID, "journal_limit", answerOverride()))
						} else if absorbed {
							break
						}
					}
				}
				if err := s.service.maybePersistAnswer(job, messageID, answer.String(), &lastProjectionFlush, false); err != nil {
					result := s.stopRun(run)
					cleanupErr := s.service.removeOwnershipIfExited(job.JobID, result)
					return errors.Join(err, result.Err, cleanupErr, s.finishFailure(job, journal, messageID, "projection_write_failed", answerOverride()))
				}
				if err := s.service.maybeCheckpointJobSnapshot(job.JobID, answerOverride(), journal, &lastSnapshotFlush, false); err != nil {
					result := s.stopRun(run)
					cleanupErr := s.service.removeOwnershipIfExited(job.JobID, result)
					return errors.Join(err, result.Err, cleanupErr, s.finishFailure(job, journal, messageID, "journal_unavailable", answerOverride()))
				}
			}
		case <-ctx.Done():
			requestErr := s.service.requestRuntimeCancel(job.JobID)
			previous := jobs.StateWorking
			_, _, journalErr := s.service.appendJournalEvent(job.JobID, journal, func() (events.Envelope, error) {
				return journal.AppendState(jobs.StateCancelling, &previous, "cancel_requested", "")
			}, currentSnapshot)
			result := s.stopRun(run)
			cleanupErr := s.service.removeOwnershipIfExited(job.JobID, result)
			return errors.Join(ctx.Err(), requestErr, journalErr, result.Err, cleanupErr, s.finishCancellation(job, journal, messageID, answerOverride()))
		}
	}
finished:
	waitCtx, cancel := context.WithTimeout(context.Background(), s.cancelGrace+2*time.Second)
	result := run.Wait(waitCtx)
	cancel()
	cleanupErr := s.service.removeOwnershipIfExited(job.JobID, result)
	if answerStarted {
		if _, _, err := s.service.appendJournalEvent(job.JobID, journal, func() (events.Envelope, error) {
			return journal.AppendAnswerEnd(messageID, answer.String(), finishReason(result.Reason))
		}, currentSnapshot); err != nil {
			return errors.Join(err, result.Err, cleanupErr, s.finishFailure(job, journal, messageID, "journal_limit", answerOverride()))
		}
		if err := s.service.maybePersistAnswer(job, messageID, answer.String(), &lastProjectionFlush, true); err != nil {
			return errors.Join(err, result.Err, cleanupErr, s.finishFailure(job, journal, messageID, "projection_write_failed", answerOverride()))
		}
	}
	if result.Reason == derbyruntime.FinishCancelled {
		return errors.Join(result.Err, cleanupErr, s.finishCancellation(job, journal, messageID, answerOverride()))
	}
	if result.Reason == derbyruntime.FinishEndTurn {
		state, previous, err := s.service.finalizeRuntimeSuccess(job.JobID)
		if err != nil {
			return errors.Join(cleanupErr, err)
		}
		if previous.Terminal() {
			return cleanupErr
		}
		reasonCode, message := "", ""
		if state == jobs.StateCancelled {
			reasonCode, message = "cancelled", "runtime cancelled"
		}
		if _, _, err := s.service.appendJournalEvent(job.JobID, journal, func() (events.Envelope, error) {
			return journal.AppendState(state, &previous, reasonCode, message)
		}, currentSnapshot); err != nil {
			return errors.Join(cleanupErr, err)
		}
		return errors.Join(cleanupErr, s.service.maybeCheckpointJobSnapshot(job.JobID, answerOverride(), journal, &lastSnapshotFlush, true))
	}
	err = result.Err
	if err == nil {
		err = fmt.Errorf("runtime stopped: %s", result.StopReason)
	}
	code := result.FailureCode
	if code == "" {
		code = "runtime_failed"
	}
	return errors.Join(err, cleanupErr, s.finishFailure(job, journal, messageID, code, answerOverride()))
}

func (s *jobSupervisor) launchRequest(ctx context.Context, job jobs.Record, prompt promptRecord) (derbyruntime.LaunchRequest, *lifecycle.Lease, error) {
	rawPath := s.service.rawEventPath(job.JobID)
	socketPath, err := s.service.controlSocketPath(job.JobID)
	if err != nil {
		return derbyruntime.LaunchRequest{}, nil, err
	}
	request := derbyruntime.LaunchRequest{JobID: job.JobID, ConversationID: job.ConversationID, ResolvedConfig: job.ResolvedRunConfig, Prompt: deref(prompt.Text), EventPath: rawPath, ControlSocket: socketPath}
	if len(prompt.Attachments) > 0 {
		attachmentPaths, attachmentErr := s.service.prepareAttachmentPaths(job.JobID, prompt.Attachments)
		if attachmentErr != nil {
			return request, nil, attachmentErr
		}
		request.AttachmentPaths = attachmentPaths
	}
	if job.ResolvedRunConfig.BackendKind == runconfig.BackendPi {
		if session, ok := s.segments.ResumeSession(job.ConversationID, job.ResolvedRunConfig.BackendKind, nil, nil); ok {
			request.ResumeSessionID = session
			if contextual, contextErr := s.service.projectPromptForResume(job, prompt); contextErr != nil {
				return request, nil, contextErr
			} else {
				request.Prompt = contextual
			}
		} else if aggregated, aggregateErr := s.service.aggregateRuntimePrompt(job, prompt); aggregateErr != nil {
			return request, nil, aggregateErr
		} else {
			request.Prompt = aggregated
		}
		work := filepath.Join(s.service.config.Roots.CacheRoot, "pi", job.ConversationID)
		if err := os.MkdirAll(work, 0o700); err != nil {
			return request, nil, err
		}
		request.WorkingDirectory = work
		return request, nil, nil
	}
	if job.ResolvedRunConfig.BackendKind == runconfig.BackendDirect {
		aggregated, aggregateErr := s.service.aggregateRuntimePrompt(job, prompt)
		if aggregateErr != nil {
			return request, nil, aggregateErr
		}
		request.Prompt = aggregated
		return request, nil, nil
	}
	if job.ResolvedRunConfig.BackendKind != runconfig.BackendOpenCodeHTTP {
		return request, nil, derbyruntime.LaunchError{Code: derbyruntime.LaunchCodeBackendUnavailable, Message: "backend kind is not launchable"}
	}
	if s.instances == nil {
		return request, nil, fmt.Errorf("managed OpenCode runtime is unavailable")
	}
	project, bindingErr := s.service.resolveProjectBinding(job.ResolvedRunConfig)
	if bindingErr != nil {
		return request, nil, bindingErr
	}
	lease, err := s.instances.Ensure(ctx, *job.ResolvedRunConfig.BackendInstanceID, lifecycle.ProjectBinding{ProjectID: project.ProjectID, RootPath: project.RootPath, RootHash: project.RootHash})
	if err != nil {
		return request, nil, err
	}
	request.ServerURL = lease.Record.ServerURL
	request.BackendGeneration = instanceGeneration(lease.Record)
	if session, ok := s.segments.ResumeSession(job.ConversationID, job.ResolvedRunConfig.BackendKind, job.ResolvedRunConfig.BackendInstanceID, &request.BackendGeneration); ok {
		request.ResumeSessionID = session
		if contextual, contextErr := s.service.projectPromptForResume(job, prompt); contextErr != nil {
			lease.Release()
			return request, nil, contextErr
		} else {
			request.Prompt = contextual
		}
	} else if aggregated, aggregateErr := s.service.aggregateRuntimePrompt(job, prompt); aggregateErr != nil {
		lease.Release()
		return request, nil, aggregateErr
	} else {
		request.Prompt = aggregated
	}
	return request, lease, nil
}

func (s *jobSupervisor) stopRun(run derbyruntime.Run) derbyruntime.Result {
	timeout := 2*s.cancelGrace + 12*time.Second
	cancelCtx, cancel := context.WithTimeout(context.Background(), timeout)
	cancelErr := run.Cancel(cancelCtx, s.cancelGrace)
	result := run.Wait(cancelCtx)
	cancel()
	result.Err = errors.Join(result.Err, cancelErr)
	return result
}

func (s *jobSupervisor) reconcileLaunchOwnership(jobID string) {
	ownership, err := s.service.readOwnership(jobID)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	result, _ := s.runtime.Reconcile(ctx, ownership)
	cancel()
	if result.State == derbyruntime.ReconcileGone || result.State == derbyruntime.ReconcileTerminated {
		_ = s.service.removeOwnership(jobID)
	}
}

func (s *jobSupervisor) finishFailure(job jobs.Record, journal *events.Journal, messageID, code string, answerOverride *string) error {
	message := "runtime stopped: " + code
	state, previous, err := s.service.finalizeRuntimeFailure(job.JobID, code, message)
	if err != nil || previous.Terminal() {
		return err
	}
	currentSnapshot := func() (events.JobSnapshotPayload, error) {
		return s.service.currentJobSnapshot(job.JobID, answerOverride)
	}
	if previous == jobs.StateQueued && state == jobs.StateFailed {
		queued := jobs.StateQueued
		if _, _, err := s.service.appendJournalEvent(job.JobID, journal, func() (events.Envelope, error) {
			return journal.AppendState(jobs.StateWorking, &queued, "", "")
		}, currentSnapshot); err != nil {
			return err
		}
		previous = jobs.StateWorking
	}
	if state == jobs.StateCancelled {
		code = "cancelled"
		message = "runtime cancelled"
	}
	if _, _, err := s.service.appendJournalEvent(job.JobID, journal, func() (events.Envelope, error) {
		return journal.AppendState(state, &previous, code, message)
	}, currentSnapshot); err != nil {
		return err
	}
	if answerOverride != nil {
		if err := s.service.persistAnswer(job, messageID, *answerOverride); err != nil {
			return err
		}
	}
	return s.service.maybeCheckpointJobSnapshot(job.JobID, answerOverride, journal, nil, true)
}
func (s *jobSupervisor) finishCancellation(job jobs.Record, journal *events.Journal, messageID string, answerOverride *string) error {
	requestErr := s.service.requestRuntimeCancel(job.JobID)
	transitionErr := s.service.transitionRuntimeJob(job.JobID, jobs.ActionFinalizeCancel, "cancelled", "runtime cancelled")
	current, ok := s.service.runtimeJob(job.JobID)
	if !ok || current.State != jobs.StateCancelled {
		return errors.Join(requestErr, transitionErr)
	}
	currentSnapshot := func() (events.JobSnapshotPayload, error) {
		return s.service.currentJobSnapshot(job.JobID, answerOverride)
	}
	previous := jobs.StateCancelling
	_, _, journalErr := s.service.appendJournalEvent(job.JobID, journal, func() (events.Envelope, error) {
		return journal.AppendState(jobs.StateCancelled, &previous, "cancelled", "runtime cancelled")
	}, currentSnapshot)
	answerErr := error(nil)
	if answerOverride != nil {
		answerErr = s.service.persistAnswer(job, messageID, *answerOverride)
	}
	snapshotErr := s.service.maybeCheckpointJobSnapshot(job.JobID, answerOverride, journal, nil, true)
	return errors.Join(requestErr, transitionErr, journalErr, answerErr, snapshotErr)
}

func (s *CatalogService) prepareRuntimeJob(jobID string) (jobs.Record, promptRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	snapshot, err := s.loadSnapshot()
	if err != nil {
		return jobs.Record{}, promptRecord{}, err
	}
	job, ok := findJob(snapshot.Work.Jobs, jobID)
	if !ok || job.State != jobs.StateQueued {
		return jobs.Record{}, promptRecord{}, fmt.Errorf("job is not queued")
	}
	if err := validateResolvedLaunch(snapshot, job); err != nil {
		return jobs.Record{}, promptRecord{}, err
	}
	if s.supervisor != nil {
		if err := s.supervisor.runtime.ValidateConfig(job.ResolvedRunConfig); err != nil {
			return jobs.Record{}, promptRecord{}, err
		}
	}
	prompt := jobPrompt(snapshot.Messages.Messages, jobID)
	if prompt.Text == nil || strings.TrimSpace(*prompt.Text) == "" {
		return jobs.Record{}, promptRecord{}, fmt.Errorf("job prompt is unavailable")
	}
	return job, prompt, nil
}
func validateResolvedLaunch(snapshot stateSnapshot, job jobs.Record) error {
	config := job.ResolvedRunConfig
	if config.CapabilitySnapshot.Revision != snapshot.Backends.CapabilityRevision {
		return fmt.Errorf("capability revision is stale")
	}
	preset, ok := findPreset(snapshot.RunPresets.Presets, config.PresetID)
	if !ok || preset.ConfigRevision != config.ConfigRevision {
		return fmt.Errorf("preset revision is stale")
	}
	backend, ok := findBackend(snapshot.Backends.Backends, config.BackendKind)
	if !ok || backend.Availability != runconfig.AvailabilityAvailable {
		return fmt.Errorf("backend is unavailable")
	}
	if !backend.Capabilities.SupportsWorkflow(config.WorkflowKind) {
		return fmt.Errorf("workflow is unavailable")
	}
	if config.AgentProfile != nil && !backend.Capabilities.HasProfile(*config.AgentProfile) {
		return fmt.Errorf("profile is unavailable")
	}
	if config.Model != nil && !backend.Capabilities.HasModel(*config.Model) {
		return fmt.Errorf("model is unavailable")
	}
	if config.BackendKind == runconfig.BackendOpenCodeHTTP {
		if config.BackendInstanceID == nil || config.ProjectID == nil || config.ProjectRootHash == nil {
			return fmt.Errorf("project-bound instance is incomplete")
		}
		instance, ok := findBackendInstance(snapshot.Backends.Instances, *config.BackendInstanceID)
		if !ok || instance.Availability != runconfig.AvailabilityAvailable || instance.ProjectID != *config.ProjectID || instance.ProjectRootHash != *config.ProjectRootHash {
			return fmt.Errorf("project-instance mismatch")
		}
	}
	if config.FallbackPolicy != runconfig.FallbackPolicyForbidden {
		return fmt.Errorf("runtime fallback is forbidden")
	}
	return nil
}

func (s *CatalogService) transitionRuntimeJob(jobID string, action jobs.Action, reasonCode, message string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot, err := s.loadSnapshot()
	if err != nil {
		return err
	}
	job, index := findJobIndex(snapshot.Work.Jobs, jobID)
	if index < 0 {
		return fmt.Errorf("job not found")
	}
	outcome, err := jobs.ApplyTransition(job.State, action)
	if err != nil {
		if job.State.Terminal() {
			return nil
		}
		return err
	}
	job.State = outcome.ToState
	job.UpdatedAt = s.nowRFC3339()
	snapshot.Work.Jobs[index] = job
	if reasonCode != "" {
		statusID := deterministicID("msg", "runtimeStatus", jobID+":"+string(job.State))
		text := message
		snapshot.Messages.Messages = upsertMessage(snapshot.Messages.Messages, messageRecord{MessageID: statusID, ConversationID: job.ConversationID, JobID: &job.JobID, Role: messageRoleStatus, CreatedAt: s.nowRFC3339(), Text: &text, StatusCode: &reasonCode})
	}
	return s.writeCatalogTransaction(transactionTarget{path: s.paths.Work, value: snapshot.Work}, transactionTarget{path: s.paths.Messages, value: snapshot.Messages})
}
func (s *CatalogService) finalizeRuntimeSuccess(jobID string) (jobs.State, jobs.State, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot, err := s.loadSnapshot()
	if err != nil {
		return "", "", err
	}
	job, index := findJobIndex(snapshot.Work.Jobs, jobID)
	if index < 0 {
		return "", "", fmt.Errorf("job not found")
	}
	previous := job.State
	var action jobs.Action
	reasonCode, message := "", ""
	switch previous {
	case jobs.StateWorking:
		action = jobs.ActionComplete
	case jobs.StateCancelling:
		action = jobs.ActionFinalizeCancel
		reasonCode, message = "cancelled", "runtime cancelled"
	default:
		if previous.Terminal() {
			return previous, previous, nil
		}
		return "", "", fmt.Errorf("job cannot finish from %s", previous)
	}
	outcome, err := jobs.ApplyTransition(previous, action)
	if err != nil {
		return "", "", err
	}
	job.State = outcome.ToState
	job.UpdatedAt = s.nowRFC3339()
	snapshot.Work.Jobs[index] = job
	if job.State == jobs.StateCompleted {
		for uploadIndex := range snapshot.Work.Uploads {
			upload := snapshot.Work.Uploads[uploadIndex]
			if upload.State != uploads.StateClaimed || upload.ClaimedJobID == nil || *upload.ClaimedJobID != jobID {
				continue
			}
			claimOutcome, transitionErr := uploads.ApplyTransition(upload.State, uploads.ActionConsumeClaim, true)
			if transitionErr != nil {
				return "", "", transitionErr
			}
			consumedAt := s.nowRFC3339()
			upload.State = claimOutcome.ToState
			upload.ConsumedAt = &consumedAt
			if err := upload.Validate(); err != nil {
				return "", "", err
			}
			snapshot.Work.Uploads[uploadIndex] = upload
		}
	}
	if reasonCode != "" {
		statusID := deterministicID("msg", "runtimeStatus", jobID+":"+string(job.State))
		text := message
		snapshot.Messages.Messages = upsertMessage(snapshot.Messages.Messages, messageRecord{MessageID: statusID, ConversationID: job.ConversationID, JobID: &job.JobID, Role: messageRoleStatus, CreatedAt: s.nowRFC3339(), Text: &text, StatusCode: &reasonCode})
	}
	if err := s.writeCatalogTransaction(transactionTarget{path: s.paths.Work, value: snapshot.Work}, transactionTarget{path: s.paths.Messages, value: snapshot.Messages}); err != nil {
		return "", "", err
	}
	return job.State, previous, nil
}

func (s *CatalogService) finalizeRuntimeFailure(jobID, reasonCode, message string) (jobs.State, jobs.State, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot, err := s.loadSnapshot()
	if err != nil {
		return "", "", err
	}
	job, index := findJobIndex(snapshot.Work.Jobs, jobID)
	if index < 0 {
		return "", "", fmt.Errorf("job not found")
	}
	previous := job.State
	switch job.State {
	case jobs.StateWorking:
		outcome, transitionErr := jobs.ApplyTransition(job.State, jobs.ActionFail)
		if transitionErr != nil {
			return "", "", transitionErr
		}
		job.State = outcome.ToState
	case jobs.StateCancelling:
		outcome, transitionErr := jobs.ApplyTransition(job.State, jobs.ActionFinalizeCancel)
		if transitionErr != nil {
			return "", "", transitionErr
		}
		job.State = outcome.ToState
	case jobs.StateQueued:
		started, transitionErr := jobs.ApplyTransition(job.State, jobs.ActionStart)
		if transitionErr != nil {
			return "", "", transitionErr
		}
		failed, transitionErr := jobs.ApplyTransition(started.ToState, jobs.ActionFail)
		if transitionErr != nil {
			return "", "", transitionErr
		}
		job.State = failed.ToState
	default:
		return job.State, previous, nil
	}
	job.UpdatedAt = s.nowRFC3339()
	snapshot.Work.Jobs[index] = job
	statusID := deterministicID("msg", "runtimeStatus", jobID+":"+string(job.State))
	text := message
	snapshot.Messages.Messages = upsertMessage(snapshot.Messages.Messages, messageRecord{MessageID: statusID, ConversationID: job.ConversationID, JobID: &job.JobID, Role: messageRoleStatus, CreatedAt: s.nowRFC3339(), Text: &text, StatusCode: &reasonCode})
	if err := s.writeCatalogTransaction(transactionTarget{path: s.paths.Work, value: snapshot.Work}, transactionTarget{path: s.paths.Messages, value: snapshot.Messages}); err != nil {
		return "", "", err
	}
	return job.State, previous, nil
}

func (s *CatalogService) requestRuntimeCancel(jobID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot, err := s.loadSnapshot()
	if err != nil {
		return err
	}
	job, index := findJobIndex(snapshot.Work.Jobs, jobID)
	if index < 0 {
		return fmt.Errorf("job not found")
	}
	outcome, err := jobs.ApplyTransition(job.State, jobs.ActionRequestCancel)
	if err != nil {
		return err
	}
	if outcome.Kind == jobs.OutcomeNoChange {
		return nil
	}
	job.State = outcome.ToState
	job.UpdatedAt = s.nowRFC3339()
	snapshot.Work.Jobs[index] = job
	return s.writeCatalogTransaction(transactionTarget{path: s.paths.Work, value: snapshot.Work})
}
func (s *CatalogService) failQueuedJob(jobID, code string) error {
	_, _, err := s.finalizeRuntimeFailure(jobID, code, "runtime stopped: "+code)
	return err
}
func (s *CatalogService) persistAnswer(job jobs.Record, messageID, text string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot, err := s.loadSnapshot()
	if err != nil {
		return err
	}
	message := messageRecord{MessageID: messageID, ConversationID: job.ConversationID, JobID: &job.JobID, Role: messageRoleAssistant, CreatedAt: s.nowRFC3339(), Text: &text}
	snapshot.Messages.Messages = upsertMessage(snapshot.Messages.Messages, message)
	return s.writeCatalogTransaction(transactionTarget{path: s.paths.Messages, value: snapshot.Messages})
}
func upsertMessage(messages []messageRecord, message messageRecord) []messageRecord {
	for i := range messages {
		if messages[i].MessageID == message.MessageID {
			message.CreatedAt = messages[i].CreatedAt
			messages[i] = message
			return messages
		}
	}
	return append(messages, message)
}

func (s *CatalogService) projectPromptForResume(job jobs.Record, current promptRecord) (string, error) {
	if job.ResolvedRunConfig.ProjectID == nil {
		return deref(current.Text), nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	snapshot, err := s.loadSnapshot()
	if err != nil {
		return "", err
	}
	message, ok := findProjectContextMessage(snapshot.Messages.Messages, job.JobID)
	if !ok || message.Text == nil || validateProjectContextText(*message.Text) != nil {
		return "", fmt.Errorf("authoritative project context is unavailable")
	}
	result := *message.Text + "\n\n### Current request\n" + deref(current.Text)
	if len(result) > 1<<20 {
		return "", fmt.Errorf("aggregated runtime prompt exceeds limit")
	}
	return result, nil
}

func (s *CatalogService) aggregateRuntimePrompt(job jobs.Record, current promptRecord) (string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	snapshot, err := s.loadSnapshot()
	if err != nil {
		return "", err
	}
	messages := messagesForConversation(snapshot.Messages.Messages, job.ConversationID)
	projectContextText := ""
	if job.ResolvedRunConfig.ProjectID != nil {
		contextMessage, ok := findProjectContextMessage(messages, job.JobID)
		if !ok || contextMessage.Text == nil || validateProjectContextText(*contextMessage.Text) != nil {
			return "", fmt.Errorf("authoritative project context is unavailable")
		}
		projectContextText = *contextMessage.Text
	}
	prior := make([]messageRecord, 0, len(messages))
	for _, message := range messages {
		if message.JobID != nil && *message.JobID == job.JobID {
			continue
		}
		if message.Role == messageRoleStatus && (message.StatusCode == nil || (*message.StatusCode != "fork_context" && *message.StatusCode != "promotion_context")) {
			continue
		}
		if message.Text != nil && *message.Text != "" {
			prior = append(prior, message)
		}
	}
	const maxPromptBytes = 1 << 20
	currentText := deref(current.Text)
	if len(prior) == 0 && projectContextText == "" {
		if len(currentText) > maxPromptBytes {
			return "", fmt.Errorf("aggregated runtime prompt exceeds limit")
		}
		return currentText, nil
	}
	var builder strings.Builder
	if projectContextText != "" {
		builder.WriteString(projectContextText)
		builder.WriteString("\n\n")
	}
	if len(prior) > 0 {
		builder.WriteString("### Authoritative Derby conversation context\n")
	}
	for _, message := range prior {
		line := fmt.Sprintf("\n**%s:** %s\n", message.Role, *message.Text)
		if builder.Len()+len(line)+len(currentText)+len("\n### Current request\n") > maxPromptBytes {
			return "", fmt.Errorf("authoritative runtime context exceeds prompt limit")
		}
		builder.WriteString(line)
	}
	builder.WriteString("\n### Current request\n")
	builder.WriteString(currentText)
	if builder.Len() > maxPromptBytes {
		return "", fmt.Errorf("aggregated runtime prompt exceeds limit")
	}
	return builder.String(), nil
}

func (s *CatalogService) resolveProjectBinding(config runconfig.ResolvedRunConfig) (projects.ProjectRecord, error) {
	catalog, err := store.ReadJSON[store.ProjectCatalog](s.paths.Projects)
	if err != nil {
		return projects.ProjectRecord{}, err
	}
	if err := catalog.Validate(); err != nil {
		return projects.ProjectRecord{}, err
	}
	for _, project := range catalog.Projects {
		if config.ProjectID != nil && project.ProjectID == *config.ProjectID {
			if config.ProjectRootHash == nil || project.RootHash != *config.ProjectRootHash {
				return projects.ProjectRecord{}, fmt.Errorf("project root hash mismatch")
			}
			canonical, err := ledger.CanonicalRoot(project.RootPath)
			if err != nil {
				return projects.ProjectRecord{}, err
			}
			if canonical != project.RootPath || ledger.RootHash(canonical) != project.RootHash {
				return projects.ProjectRecord{}, fmt.Errorf("project catalog root identity mismatch")
			}
			project.RootPath = canonical
			return project, nil
		}
	}
	return projects.ProjectRecord{}, fmt.Errorf("project not found")
}
func (s *CatalogService) persistOwnership(ownership derbyruntime.ProcessOwnership) error {
	if err := ownership.Validate(); err != nil {
		return err
	}
	path := s.ownershipPath(ownership.JobID)
	parentInfo, err := os.Lstat(filepath.Dir(path))
	if err != nil || !parentInfo.IsDir() || parentInfo.Mode()&os.ModeSymlink != 0 || parentInfo.Mode().Perm() != 0o700 || !platform.OwnedByCurrentUser(parentInfo) {
		return fmt.Errorf("runtime ownership directory is unsafe")
	}
	if info, err := os.Lstat(path); err == nil {
		return fmt.Errorf("runtime ownership already exists (%s)", info.Mode())
	} else if !os.IsNotExist(err) {
		return err
	}
	return store.WriteJSONAtomic(path, ownership)
}
func (s *CatalogService) readOwnership(jobID string) (derbyruntime.ProcessOwnership, error) {
	path := s.ownershipPath(jobID)
	info, err := os.Lstat(path)
	if err != nil {
		return derbyruntime.ProcessOwnership{}, err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm() != 0o600 || !platform.OwnedByCurrentUser(info) {
		return derbyruntime.ProcessOwnership{}, fmt.Errorf("runtime ownership file is unsafe")
	}
	ownership, err := store.ReadJSON[derbyruntime.ProcessOwnership](path)
	if err != nil {
		return derbyruntime.ProcessOwnership{}, err
	}
	if ownership.JobID != jobID {
		return derbyruntime.ProcessOwnership{}, fmt.Errorf("ownership job identity mismatch")
	}
	if err := ownership.Validate(); err != nil {
		return derbyruntime.ProcessOwnership{}, err
	}
	return ownership, nil
}
func (s *CatalogService) removeOwnershipIfExited(jobID string, result derbyruntime.Result) error {
	if !result.ProcessExited {
		return nil
	}
	return s.removeOwnership(jobID)
}
func (s *CatalogService) removeOwnership(jobID string) error {
	if _, err := s.readOwnership(jobID); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	path := s.ownershipPath(jobID)
	if err := os.Remove(path); err != nil {
		return err
	}
	return platform.SyncDir(filepath.Dir(path))
}
func (s *CatalogService) runtimeJob(jobID string) (jobs.Record, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	snapshot, err := s.loadSnapshot()
	if err != nil {
		return jobs.Record{}, false
	}
	return findJob(snapshot.Work.Jobs, jobID)
}
func (s *CatalogService) ownershipPath(jobID string) string {
	return filepath.Join(s.config.Roots.StateRoot, "events", jobID+".ownership.json")
}
func (s *CatalogService) journalPath(jobID string) string {
	return filepath.Join(s.config.Roots.StateRoot, "events", jobID+".ndjson")
}
func (s *CatalogService) rawEventPath(jobID string) string {
	return filepath.Join(s.config.Roots.CacheRoot, "events", jobID+".avenor.pipe")
}
func (s *CatalogService) runtimeControlRoot() (string, bool) {
	root := filepath.Join(s.config.Roots.CacheRoot, "control")
	if len(filepath.Join(root, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.sock")) <= 100 {
		return root, false
	}
	sum := sha256.Sum256([]byte(s.config.Roots.StateRoot))
	return filepath.Join("/tmp", fmt.Sprintf("derby-%d-%s", os.Getuid(), hex.EncodeToString(sum[:6]))), true
}

func (s *CatalogService) controlSocketPath(jobID string) (string, error) {
	root, _ := s.runtimeControlRoot()
	candidate := filepath.Join(root, jobID[len("job_"):]+".sock")
	if len(candidate) > 100 {
		return "", fmt.Errorf("cannot allocate portable control socket path")
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", err
	}
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || !platform.OwnedByCurrentUser(info) {
		return "", fmt.Errorf("control socket root is unsafe")
	}
	if err := os.Chmod(root, 0o700); err != nil {
		return "", err
	}
	return candidate, nil
}
func instanceGeneration(record lifecycle.InstanceRecord) string {
	return hashJSON(struct {
		PID           int    `json:"pid"`
		StartedAt     string `json:"started_at"`
		CommandSHA256 string `json:"command_sha256"`
	}{record.PID, record.StartedAt, record.CommandSHA256})
}

func streamID(jobID string) string {
	sum := sha256.Sum256([]byte(jobID))
	return "str_" + hex.EncodeToString(sum[:8])
}
func splitEventDelta(value string) []string {
	const max = 32768
	result := []string{}
	for value != "" {
		if utf8.RuneCountInString(value) <= max {
			return append(result, value)
		}
		index := 0
		count := 0
		for index < len(value) && count < max {
			_, size := utf8.DecodeRuneInString(value[index:])
			index += size
			count++
		}
		result = append(result, value[:index])
		value = value[index:]
	}
	return result
}
func finishReason(reason derbyruntime.FinishReason) string {
	switch reason {
	case derbyruntime.FinishEndTurn:
		return "end_turn"
	case derbyruntime.FinishCancelled:
		return "cancelled"
	case derbyruntime.FinishTimeout:
		return "timeout"
	case derbyruntime.FinishRecovered:
		return "recovered"
	default:
		return "failed"
	}
}
func deref(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
