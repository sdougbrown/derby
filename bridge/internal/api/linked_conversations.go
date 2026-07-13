package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/sdougbrown/derby/bridge/internal/conversations"
	"github.com/sdougbrown/derby/bridge/internal/domain"
	"github.com/sdougbrown/derby/bridge/internal/projects"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

type forkContextBody struct {
	Mode            string   `json:"mode"`
	MessageIDs      []string `json:"message_ids,omitempty"`
	ContextSHA256   string   `json:"context_sha256"`
	MessageCount    int      `json:"message_count"`
	ExcerptMarkdown string   `json:"excerpt_markdown,omitempty"`
}
type createForkRequest struct {
	Selection conversationSelectionBody `json:"selection"`
	Context   forkContextBody           `json:"context"`
}
type forkResultView struct {
	Conversation conversationView `json:"conversation"`
	Context      forkContextBody  `json:"context"`
}
type promotionPreviewRequest struct {
	Selection  conversationSelectionBody `json:"selection"`
	Objective  string                    `json:"objective"`
	MessageIDs []string                  `json:"message_ids,omitempty"`
}
type projectSnapshotView struct {
	ProjectID       string `json:"project_id"`
	ProjectRootHash string `json:"project_root_hash"`
	GitHeadSHA      string `json:"git_head_sha,omitempty"`
	TaskCount       int    `json:"task_count,omitempty"`
}
type promotionPreviewView struct {
	Selection            conversationSelectionView `json:"selection"`
	Objective            string                    `json:"objective"`
	SourceConversationID string                    `json:"source_conversation_id"`
	SourceJobIDs         []string                  `json:"source_job_ids,omitempty"`
	ContextSHA256        string                    `json:"context_sha256"`
	ExcerptMarkdown      string                    `json:"excerpt_markdown,omitempty"`
	ProjectSnapshot      projectSnapshotView       `json:"project_snapshot"`
}
type createPromotionRequest struct {
	Selection     conversationSelectionBody `json:"selection"`
	Objective     string                    `json:"objective"`
	ContextSHA256 string                    `json:"context_sha256"`
}
type promotionResultView struct {
	Conversation         conversationView `json:"conversation"`
	SourceConversationID string           `json:"source_conversation_id"`
	ContextSHA256        string           `json:"context_sha256"`
	Objective            string           `json:"objective,omitempty"`
}

func (s *CatalogService) handleCreateConversationFork(w http.ResponseWriter, r *http.Request) {
	key, apiErr := validateIdempotencyKey(r.Header.Get("Idempotency-Key"))
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	sourceID := r.PathValue("conversationId")
	if err := domain.ValidatePrefixedID("conversation_id", sourceID, "conv"); err != nil {
		WriteError(w, r, notFoundError("conversation not found"))
		return
	}
	var req createForkRequest
	if apiErr := decodeCatalogJSONBody(w, r, int64(s.config.Limits.HTTP.MaxJSONBodyBytes), &req, "invalid_request"); apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	if apiErr := validateLinkedSelection(req.Selection); apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	canonicalHash, err := canonicalRequestHash("createConversationFork", sourceID, req)
	if err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot, err := s.loadSnapshot()
	if err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	if replay, ok := findIdempotency(snapshot.Idempotency.Records, key); ok {
		if replay.CanonicalHash != canonicalHash {
			WriteError(w, r, idempotencyConflictError())
			return
		}
		writeStoredJSON(w, r, replay.Status, replay.Response, true)
		return
	}
	source, ok := findConversation(snapshot.Conversations.Conversations, sourceID)
	if !ok {
		WriteError(w, r, notFoundError("conversation not found"))
		return
	}
	if _, err := conversations.ValidateFork(source.Lock.State); err != nil {
		WriteError(w, r, &APIError{Status: http.StatusConflict, Code: "state_conflict", Message: "conversation is not forkable", Err: err})
		return
	}
	sourceJob, ok := latestJobForConversation(snapshot.Work.Jobs, sourceID)
	if !ok {
		WriteError(w, r, &APIError{Status: http.StatusConflict, Code: "state_conflict", Message: "fork source has no job history"})
		return
	}
	contextPackage, err := buildForkContext(snapshot.Messages.Messages, sourceID, req.Context)
	if err != nil {
		WriteError(w, r, &APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: "fork context does not match authoritative history", Err: err})
		return
	}
	resolved, selectionErr := resolveConversationSelection(snapshot, req.Selection)
	if selectionErr != nil {
		WriteError(w, r, selectionErr)
		return
	}
	conversationID := deterministicID("conv", "createConversationFork", sourceID+":"+key)
	title := source.Title
	if title == "" {
		title = "Conversation fork"
	} else {
		title += " fork"
	}
	conversation := buildConversationRecord(conversationID, s.nowRFC3339(), createConversationRequest{Title: &title, Selection: req.Selection}, resolved)
	conversation.ForkedFrom = &conversations.ForkLink{ConversationID: sourceID, JobID: sourceJob.JobID, Reason: "settings_change", ContextHash: contextPackage.ContextSHA256}
	if err := conversation.Validate(); err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	snapshot.Conversations.Conversations = append(snapshot.Conversations.Conversations, conversation)
	contextText := contextPackage.ExcerptMarkdown
	contextCode := "fork_context"
	snapshot.Messages.Messages = append(snapshot.Messages.Messages, messageRecord{MessageID: deterministicID("msg", "forkContext", conversationID), ConversationID: conversationID, Role: messageRoleStatus, CreatedAt: s.nowRFC3339(), Text: &contextText, StatusCode: &contextCode})
	result := forkResultView{Conversation: mapConversation(conversation, snapshot.Work.Jobs), Context: contextPackage}
	response, err := marshalSuccessEnvelope(result)
	if err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	snapshot.Idempotency.Records = append(snapshot.Idempotency.Records, idempotencyRecord{Key: key, CanonicalHash: canonicalHash, Status: http.StatusCreated, Response: response, StoredAt: s.nowRFC3339()})
	if err := s.writeCatalogTransaction(transactionTarget{path: s.paths.Conversations, value: snapshot.Conversations}, transactionTarget{path: s.paths.Messages, value: snapshot.Messages}, transactionTarget{path: s.paths.Idempotency, value: snapshot.Idempotency}); err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	writeStoredJSON(w, r, http.StatusCreated, response, false)
}

func (s *CatalogService) handlePreviewConversationPromotion(w http.ResponseWriter, r *http.Request) {
	sourceID := r.PathValue("conversationId")
	if err := domain.ValidatePrefixedID("conversation_id", sourceID, "conv"); err != nil {
		WriteError(w, r, notFoundError("conversation not found"))
		return
	}
	var req promotionPreviewRequest
	if apiErr := decodeCatalogJSONBody(w, r, int64(s.config.Limits.HTTP.MaxJSONBodyBytes), &req, "invalid_request"); apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	if len(req.MessageIDs) != 0 {
		WriteError(w, r, &APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: "selected promotion messages are not supported without a durable preview token"})
		return
	}
	if apiErr := validateObjectiveAndSelection(req.Objective, req.Selection); apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	snapshot, err := s.loadSnapshot()
	if err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	preview, apiErr := s.buildPromotionPreview(snapshot, sourceID, req.Selection, req.Objective)
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	WriteData(w, r, http.StatusOK, preview)
}

func (s *CatalogService) handleCreateConversationPromotion(w http.ResponseWriter, r *http.Request) {
	key, apiErr := validateIdempotencyKey(r.Header.Get("Idempotency-Key"))
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	sourceID := r.PathValue("conversationId")
	if err := domain.ValidatePrefixedID("conversation_id", sourceID, "conv"); err != nil {
		WriteError(w, r, notFoundError("conversation not found"))
		return
	}
	var req createPromotionRequest
	if apiErr := decodeCatalogJSONBody(w, r, int64(s.config.Limits.HTTP.MaxJSONBodyBytes), &req, "invalid_request"); apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	if apiErr := validateObjectiveAndSelection(req.Objective, req.Selection); apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	if err := domain.ValidateHex64("context_sha256", req.ContextSHA256); err != nil {
		WriteError(w, r, &APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: "context_sha256 is invalid", Err: err})
		return
	}
	canonicalHash, err := canonicalRequestHash("createConversationPromotion", sourceID, req)
	if err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot, err := s.loadSnapshot()
	if err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	if replay, ok := findIdempotency(snapshot.Idempotency.Records, key); ok {
		if replay.CanonicalHash != canonicalHash {
			WriteError(w, r, idempotencyConflictError())
			return
		}
		writeStoredJSON(w, r, replay.Status, replay.Response, true)
		return
	}
	preview, apiErr := s.buildPromotionPreview(snapshot, sourceID, req.Selection, req.Objective)
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	if preview.ContextSHA256 != req.ContextSHA256 {
		WriteError(w, r, &APIError{Status: http.StatusConflict, Code: "state_conflict", Message: "promotion context changed; review a new preview"})
		return
	}
	resolved, selectionErr := resolveConversationSelection(snapshot, req.Selection)
	if selectionErr != nil {
		WriteError(w, r, selectionErr)
		return
	}
	source, _ := findConversation(snapshot.Conversations.Conversations, sourceID)
	sourceJob, _ := latestJobForConversation(snapshot.Work.Jobs, sourceID)
	conversationID := deterministicID("conv", "createConversationPromotion", sourceID+":"+key)
	title := "Execute " + source.Title
	if strings.TrimSpace(source.Title) == "" {
		title = "Execute promoted work"
	}
	conversation := buildConversationRecord(conversationID, s.nowRFC3339(), createConversationRequest{Title: &title, Selection: req.Selection}, resolved)
	objectiveHash := hashString(req.Objective)
	excerptHash := hashString(preview.ExcerptMarkdown)
	conversation.Promotion = &conversations.PromotionLink{SourceConversationID: sourceID, SourceJobID: sourceJob.JobID, ObjectiveHash: objectiveHash, TranscriptExcerptHash: excerptHash, ProjectContextHash: preview.ContextSHA256}
	if err := conversation.Validate(); err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	snapshot.Conversations.Conversations = append(snapshot.Conversations.Conversations, conversation)
	contextText := preview.ExcerptMarkdown
	contextCode := "promotion_context"
	snapshot.Messages.Messages = append(snapshot.Messages.Messages, messageRecord{MessageID: deterministicID("msg", "promotionContext", conversationID), ConversationID: conversationID, Role: messageRoleStatus, CreatedAt: s.nowRFC3339(), Text: &contextText, StatusCode: &contextCode})
	objective := req.Objective
	snapshot.Messages.Messages = append(snapshot.Messages.Messages, messageRecord{MessageID: deterministicID("msg", "promotionObjective", conversationID), ConversationID: conversationID, Role: messageRoleUser, CreatedAt: s.nowRFC3339(), Text: &objective})
	result := promotionResultView{Conversation: mapConversation(conversation, snapshot.Work.Jobs), SourceConversationID: sourceID, ContextSHA256: preview.ContextSHA256, Objective: req.Objective}
	response, err := marshalSuccessEnvelope(result)
	if err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	snapshot.Idempotency.Records = append(snapshot.Idempotency.Records, idempotencyRecord{Key: key, CanonicalHash: canonicalHash, Status: http.StatusCreated, Response: response, StoredAt: s.nowRFC3339()})
	if err := s.writeCatalogTransaction(transactionTarget{path: s.paths.Conversations, value: snapshot.Conversations}, transactionTarget{path: s.paths.Messages, value: snapshot.Messages}, transactionTarget{path: s.paths.Idempotency, value: snapshot.Idempotency}); err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	writeStoredJSON(w, r, http.StatusCreated, response, false)
}

func (s *CatalogService) buildPromotionPreview(snapshot stateSnapshot, sourceID string, selection conversationSelectionBody, objective string) (promotionPreviewView, *APIError) {
	source, ok := findConversation(snapshot.Conversations.Conversations, sourceID)
	if !ok {
		return promotionPreviewView{}, notFoundError("conversation not found")
	}
	resolved, selectionErr := resolveConversationSelection(snapshot, selection)
	if selectionErr != nil {
		return promotionPreviewView{}, selectionErr
	}
	if _, err := conversations.ValidatePromotion(source.Lock.State, source.WorkflowKind, resolved.Preset.WorkflowKind, source.SelectedBackendKind); err != nil {
		return promotionPreviewView{}, &APIError{Status: http.StatusConflict, Code: "state_conflict", Message: "conversation cannot be promoted", Err: err}
	}
	if resolved.ProjectID == nil || resolved.Instance == nil {
		return promotionPreviewView{}, &APIError{Status: http.StatusUnprocessableEntity, Code: "incompatible_selection", Message: "promotion requires a project-bound backend"}
	}
	project, err := loadProject(snapshot, *resolved.ProjectID, s.paths.Projects)
	if err != nil {
		return promotionPreviewView{}, &APIError{Status: http.StatusUnprocessableEntity, Code: "capability_unavailable", Message: "promotion project is unavailable", Err: err}
	}
	messages := messagesForConversation(snapshot.Messages.Messages, sourceID)
	excerpt, messageIDs := renderContext(messages)
	sourceJobs := jobsForConversation(snapshot.Work.Jobs, sourceID)
	if len(sourceJobs) == 0 {
		return promotionPreviewView{}, &APIError{Status: http.StatusConflict, Code: "state_conflict", Message: "promotion source has no job history"}
	}
	jobIDs := make([]string, 0, len(sourceJobs))
	for _, job := range sourceJobs {
		if !job.State.Terminal() {
			return promotionPreviewView{}, &APIError{Status: http.StatusConflict, Code: "state_conflict", Message: "promotion requires settled source jobs"}
		}
		jobIDs = append(jobIDs, job.JobID)
	}
	taskCount, taskErr := s.projectTaskCount(project.ProjectID)
	if taskErr != nil {
		return promotionPreviewView{}, serviceUnavailableError(taskErr)
	}
	hashInput := struct {
		Selection            conversationSelectionBody `json:"selection"`
		Objective            string                    `json:"objective"`
		SourceConversationID string                    `json:"source_conversation_id"`
		SourceJobIDs         []string                  `json:"source_job_ids"`
		MessageIDs           []string                  `json:"message_ids"`
		Excerpt              string                    `json:"excerpt"`
		ProjectID            string                    `json:"project_id"`
		ProjectRootHash      string                    `json:"project_root_hash"`
		TaskCount            int                       `json:"task_count"`
	}{selection, objective, sourceID, jobIDs, messageIDs, excerpt, project.ProjectID, project.RootHash, taskCount}
	contextHash := hashJSON(hashInput)
	return promotionPreviewView{Selection: conversationSelectionView{PresetID: selection.PresetID, ProjectID: selection.ProjectID, AgentProfile: selection.AgentProfile, Model: selection.Model, ReasoningLevel: selection.ReasoningLevel}, Objective: objective, SourceConversationID: sourceID, SourceJobIDs: jobIDs, ContextSHA256: contextHash, ExcerptMarkdown: excerpt, ProjectSnapshot: projectSnapshotView{ProjectID: project.ProjectID, ProjectRootHash: project.RootHash, TaskCount: taskCount}}, nil
}

func buildForkContext(messages []messageRecord, conversationID string, request forkContextBody) (forkContextBody, error) {
	if request.MessageCount < 0 || request.MessageCount > 100 {
		return forkContextBody{}, fmt.Errorf("invalid message count")
	}
	source := messagesForConversation(messages, conversationID)
	var selected []messageRecord
	switch request.Mode {
	case "selected_messages":
		if len(request.MessageIDs) == 0 {
			return forkContextBody{}, fmt.Errorf("message_ids are required")
		}
		byID := map[string]messageRecord{}
		for _, message := range source {
			byID[message.MessageID] = message
		}
		seen := map[string]bool{}
		for _, id := range request.MessageIDs {
			if err := domain.ValidatePrefixedID("message_id", id, "msg"); err != nil {
				return forkContextBody{}, err
			}
			if seen[id] {
				return forkContextBody{}, fmt.Errorf("duplicate message id")
			}
			seen[id] = true
			message, ok := byID[id]
			if !ok {
				return forkContextBody{}, fmt.Errorf("message does not belong to source conversation")
			}
			selected = append(selected, message)
		}
	case "last_messages":
		if len(request.MessageIDs) != 0 {
			return forkContextBody{}, fmt.Errorf("last_messages cannot select IDs")
		}
		count := request.MessageCount
		if count > len(source) {
			count = len(source)
		}
		selected = slices.Clone(source[len(source)-count:])
	case "summary":
		return forkContextBody{}, fmt.Errorf("server-authored summaries are unavailable")
	default:
		return forkContextBody{}, fmt.Errorf("invalid context mode")
	}
	if request.MessageCount != len(selected) {
		return forkContextBody{}, fmt.Errorf("message_count mismatch")
	}
	excerpt, ids := renderContext(selected)
	if len(ids) != len(selected) {
		return forkContextBody{}, fmt.Errorf("selected context exceeds limit")
	}
	result := forkContextBody{Mode: request.Mode, MessageIDs: ids, MessageCount: len(selected), ExcerptMarkdown: excerpt}
	result.ContextSHA256 = hashJSON(struct {
		Mode       string   `json:"mode"`
		MessageIDs []string `json:"message_ids"`
		Excerpt    string   `json:"excerpt"`
	}{result.Mode, result.MessageIDs, result.ExcerptMarkdown})
	if request.ContextSHA256 != result.ContextSHA256 {
		return forkContextBody{}, fmt.Errorf("context hash mismatch")
	}
	return result, nil
}
func renderContext(messages []messageRecord) (string, []string) {
	var builder strings.Builder
	builder.WriteString("### Conversation context\n")
	ids := make([]string, 0, len(messages))
	for _, message := range messages {
		text := "[no text]"
		if message.Text != nil && *message.Text != "" {
			text = *message.Text
		}
		line := fmt.Sprintf("\n**%s:** %s\n", message.Role, text)
		if builder.Len()+len(line) > 65536 {
			break
		}
		builder.WriteString(line)
		ids = append(ids, message.MessageID)
	}
	return builder.String(), ids
}
func validateLinkedSelection(selection conversationSelectionBody) *APIError {
	return validateCreateConversationRequest(createConversationRequest{Selection: selection})
}
func validateObjectiveAndSelection(objective string, selection conversationSelectionBody) *APIError {
	if strings.TrimSpace(objective) == "" || utf8.RuneCountInString(objective) > 8192 {
		return &APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: "objective must contain 1 to 8192 characters"}
	}
	return validateLinkedSelection(selection)
}
func loadProject(_ stateSnapshot, projectID, path string) (projects.ProjectRecord, error) {
	catalog, err := store.ReadJSON[store.ProjectCatalog](path)
	if err != nil {
		return projects.ProjectRecord{}, err
	}
	if err := catalog.Validate(); err != nil {
		return projects.ProjectRecord{}, err
	}
	for _, project := range catalog.Projects {
		if project.ProjectID == projectID {
			return project, nil
		}
	}
	return projects.ProjectRecord{}, fmt.Errorf("project not found")
}
func (s *CatalogService) projectTaskCount(projectID string) (int, error) {
	catalog, err := store.ReadJSON[store.TaskCatalog](s.paths.Tasks)
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if err := catalog.Validate(); err != nil {
		return 0, err
	}
	count := 0
	for _, task := range catalog.Tasks {
		if task.ProjectID == projectID {
			count++
		}
	}
	return count, nil
}
func hashJSON(value any) string {
	encoded, _ := json.Marshal(value)
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}
func hashString(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}
