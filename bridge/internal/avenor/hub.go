package avenor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	hubTimeout           = 5 * time.Second
	maxHubResponseBytes  = 1 << 20
	defaultOperatorLabel = "derby"
)

// ErrOperatorNotConfigured reports a group write attempted without an operator
// credential. It is returned before any request is sent.
var ErrOperatorNotConfigured = errors.New("avenor operator token not configured")

// Hub reads the Avenor broker HTTP surface and writes to its groups. Token
// funcs are called per request, so a rotated token file is picked up without
// rebuilding the hub.
type Hub struct {
	URL           string
	ObserverToken func() (string, error)
	OperatorToken func() (string, error)
	Label         string
	Client        *http.Client
}

// Conversation is one allowlisted row of GET /sessions.
type Conversation struct {
	ConversationID       string   `json:"conversation_id"`
	ParentConversationID string   `json:"parent_conversation_id,omitempty"`
	Label                string   `json:"label"`
	Node                 string   `json:"node,omitempty"`
	Kind                 string   `json:"kind,omitempty"`
	Status               string   `json:"status,omitempty"`
	Backend              string   `json:"backend,omitempty"`
	Model                string   `json:"model,omitempty"`
	Dir                  string   `json:"dir,omitempty"`
	SessionID            string   `json:"session_id,omitempty"`
	WorkingOn            string   `json:"working_on,omitempty"`
	PendingPermission    bool     `json:"pending_permission"`
	ActivityAt           int64    `json:"activity_at,omitempty"`
	LastSeen             int64    `json:"last_seen,omitempty"`
	Groups               []string `json:"groups,omitempty"`
}

// GroupSummary is one allowlisted row of GET /groups.
type GroupSummary struct {
	Name           string   `json:"name"`
	Scope          string   `json:"scope"`
	SummaryPreview string   `json:"summary_preview,omitempty"`
	SummaryVersion uint64   `json:"summary_version"`
	MemberCount    int      `json:"member_count"`
	MemberLabels   []string `json:"member_labels,omitempty"`
	PostCount      int      `json:"post_count"`
	LatestSeq      uint64   `json:"latest_seq"`
	UpdatedAt      int64    `json:"updated_at"`
	ClosedAt       int64    `json:"closed_at,omitempty"`
}

// GroupList is the GET /groups body.
type GroupList struct {
	Groups     []GroupSummary `json:"groups"`
	NextCursor string         `json:"next_cursor,omitempty"`
	HasMore    bool           `json:"has_more"`
}

// GroupMember is one allowlisted roster row.
type GroupMember struct {
	Label             string `json:"label,omitempty"`
	Node              string `json:"node,omitempty"`
	Repo              string `json:"repo,omitempty"`
	Status            string `json:"status,omitempty"`
	Model             string `json:"model,omitempty"`
	WorkingOn         string `json:"working_on,omitempty"`
	PendingPermission bool   `json:"pending_permission"`
	Role              string `json:"role,omitempty"`
	JoinedAt          int64  `json:"joined_at,omitempty"`
	Live              bool   `json:"live"`
}

// GroupPost is one allowlisted post row.
type GroupPost struct {
	Seq       uint64 `json:"seq"`
	At        int64  `json:"at"`
	FromLabel string `json:"from_label,omitempty"`
	FromNode  string `json:"from_node,omitempty"`
	Body      string `json:"body"`
}

// GroupRead is the allowlisted body of GET /groups/{name}/posts: the group
// snapshot with its roster, the requested post page and its paging state.
type GroupRead struct {
	Name             string        `json:"name"`
	Scope            string        `json:"scope"`
	Summary          string        `json:"summary,omitempty"`
	SummaryVersion   uint64        `json:"summary_version"`
	SummaryUpdatedBy string        `json:"summary_updated_by,omitempty"`
	SummaryUpdatedAt int64         `json:"summary_updated_at,omitempty"`
	CreatedAt        int64         `json:"created_at"`
	UpdatedAt        int64         `json:"updated_at"`
	ClosedAt         int64         `json:"closed_at,omitempty"`
	EarliestSeq      uint64        `json:"earliest_seq"`
	LatestSeq        uint64        `json:"latest_seq"`
	Members          []GroupMember `json:"members"`
	Posts            []GroupPost   `json:"posts"`
	NextSeq          uint64        `json:"next_seq"`
	HasMore          bool          `json:"has_more"`
	Truncated        bool          `json:"truncated"`
}

// GroupPostResult is the allowlisted result of a group post.
type GroupPostResult struct {
	Group GroupRead  `json:"group"`
	Post  *GroupPost `json:"post,omitempty"`
}

// GroupListParams narrows GET /groups.
type GroupListParams struct {
	Scope         string
	IncludeClosed bool
	Cursor        string
	Limit         int
}

// GroupReadParams narrows GET /groups/{name}/posts.
type GroupReadParams struct {
	AfterSeq int64
	Limit    int
	Tail     bool
}

// Conflict is Avenor's summary version-conflict body.
type Conflict struct {
	CurrentVersion   uint64 `json:"current_version"`
	CurrentSummary   string `json:"current_summary"`
	SummaryUpdatedBy string `json:"summary_updated_by,omitempty"`
	SummaryUpdatedAt int64  `json:"summary_updated_at,omitempty"`
}

// HubError is an error response from the Avenor hub.
type HubError struct {
	Status   int
	Code     string
	Message  string
	Conflict *Conflict
}

func (e *HubError) Error() string {
	parts := []string{fmt.Sprintf("avenor hub: status %d", e.Status)}
	if e.Code != "" {
		parts = append(parts, e.Code)
	}
	if e.Message != "" {
		parts = append(parts, e.Message)
	}
	return strings.Join(parts, ": ")
}

// Conversations reads the hub's live conversation rows.
func (h *Hub) Conversations(ctx context.Context) ([]Conversation, error) {
	var body struct {
		Conversations []Conversation `json:"conversations"`
	}
	if err := h.get(ctx, "/sessions", nil, &body); err != nil {
		return nil, err
	}
	if body.Conversations == nil {
		body.Conversations = []Conversation{}
	}
	return body.Conversations, nil
}

// Groups reads one page of the hub's group list.
func (h *Hub) Groups(ctx context.Context, params GroupListParams) (GroupList, error) {
	query := url.Values{}
	if params.Scope != "" {
		query.Set("scope", params.Scope)
	}
	if params.IncludeClosed {
		query.Set("include_closed", "true")
	}
	if params.Cursor != "" {
		query.Set("cursor", params.Cursor)
	}
	if params.Limit > 0 {
		query.Set("limit", strconv.Itoa(params.Limit))
	}
	var body GroupList
	if err := h.get(ctx, "/groups", query, &body); err != nil {
		return GroupList{}, err
	}
	if body.Groups == nil {
		body.Groups = []GroupSummary{}
	}
	return body, nil
}

// GroupRead reads the group snapshot and one page of its posts.
func (h *Hub) GroupRead(ctx context.Context, name string, params GroupReadParams) (GroupRead, error) {
	query := url.Values{}
	if params.AfterSeq > 0 {
		query.Set("after_seq", strconv.FormatInt(params.AfterSeq, 10))
	}
	if params.Limit > 0 {
		query.Set("limit", strconv.Itoa(params.Limit))
	}
	if params.Tail {
		query.Set("tail", "true")
	}
	var body struct {
		Group     GroupRead   `json:"group"`
		Posts     []GroupPost `json:"posts"`
		NextSeq   uint64      `json:"next_seq"`
		HasMore   bool        `json:"has_more"`
		Truncated bool        `json:"truncated"`
	}
	path := "/groups/" + url.PathEscape(name) + "/posts"
	if err := h.get(ctx, path, query, &body); err != nil {
		return GroupRead{}, err
	}
	read := body.Group
	if body.Posts != nil {
		read.Posts = body.Posts
	} else if read.Posts == nil {
		read.Posts = []GroupPost{}
	}
	if read.Members == nil {
		read.Members = []GroupMember{}
	}
	read.NextSeq = body.NextSeq
	read.HasMore = body.HasMore
	read.Truncated = body.Truncated
	return read, nil
}

// GroupPost appends a message to a group using the operator credential.
func (h *Hub) GroupPost(ctx context.Context, name, body string, notify []string, notifyMembers bool) (GroupPostResult, error) {
	payload := struct {
		Body          string   `json:"body"`
		Notify        []string `json:"notify,omitempty"`
		NotifyMembers bool     `json:"notify_members"`
	}{Body: body, Notify: notify, NotifyMembers: notifyMembers}
	var out struct {
		Group GroupRead  `json:"group"`
		Post  *GroupPost `json:"post"`
	}
	if err := h.post(ctx, "/groups/"+url.PathEscape(name)+"/posts", payload, &out); err != nil {
		return GroupPostResult{}, err
	}
	return GroupPostResult{Group: out.Group, Post: out.Post}, nil
}

// GroupUpdate replaces a group's pinned summary at expectedVersion. A version
// conflict comes back as a HubError carrying Conflict.
func (h *Hub) GroupUpdate(ctx context.Context, name, summary string, expectedVersion uint64) (GroupRead, error) {
	payload := struct {
		Summary         string `json:"summary"`
		ExpectedVersion uint64 `json:"expected_version"`
	}{Summary: summary, ExpectedVersion: expectedVersion}
	var out struct {
		Group GroupRead `json:"group"`
	}
	if err := h.post(ctx, "/groups/"+url.PathEscape(name)+"/summary", payload, &out); err != nil {
		return GroupRead{}, err
	}
	return out.Group, nil
}

// GroupClose closes a group with an optional reason.
func (h *Hub) GroupClose(ctx context.Context, name, reason string) (GroupRead, error) {
	payload := struct {
		Reason string `json:"reason,omitempty"`
	}{Reason: reason}
	var out struct {
		Group GroupRead `json:"group"`
	}
	if err := h.post(ctx, "/groups/"+url.PathEscape(name)+"/close", payload, &out); err != nil {
		return GroupRead{}, err
	}
	return out.Group, nil
}

// observerToken resolves the read credential. A missing token func means the
// hub is read unauthenticated; a token func error is reported, not swallowed.
func (h *Hub) observerToken() (string, error) {
	if h.ObserverToken == nil {
		return "", nil
	}
	token, err := h.ObserverToken()
	if err != nil {
		return "", fmt.Errorf("avenor observer token: %w", err)
	}
	return token, nil
}

func (h *Hub) label() string {
	if h.Label != "" {
		return h.Label
	}
	return defaultOperatorLabel
}

// operatorToken resolves the write credential. A missing token func, an empty
// token and a read error all mean "not configured" and never send a request.
func (h *Hub) operatorToken() (string, error) {
	if h.OperatorToken == nil {
		return "", ErrOperatorNotConfigured
	}
	token, err := h.OperatorToken()
	if err != nil {
		return "", fmt.Errorf("avenor operator token: %w", err)
	}
	if token == "" {
		return "", ErrOperatorNotConfigured
	}
	return token, nil
}

func (h *Hub) get(ctx context.Context, path string, query url.Values, out any) error {
	token, err := h.observerToken()
	if err != nil {
		return err
	}
	return h.do(ctx, http.MethodGet, path, query, nil, token, out)
}

func (h *Hub) post(ctx context.Context, path string, payload any, out any) error {
	token, err := h.operatorToken()
	if err != nil {
		return err
	}
	return h.do(ctx, http.MethodPost, path, nil, payload, token, out)
}

func (h *Hub) do(ctx context.Context, method, path string, query url.Values, payload any, token string, out any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, hubTimeout)
	defer cancel()

	target := strings.TrimRight(h.URL, "/") + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	var body io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return fmt.Errorf("avenor hub: encode request: %w", err)
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return fmt.Errorf("avenor hub: build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if method == http.MethodPost {
		req.Header.Set("X-Avenor-Operator-Label", h.label())
	}

	client := h.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("avenor hub: %s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxHubResponseBytes+1))
	if err != nil {
		return fmt.Errorf("avenor hub: read response: %w", err)
	}
	if len(data) > maxHubResponseBytes {
		return fmt.Errorf("avenor hub: response exceeds %d bytes", maxHubResponseBytes)
	}
	if resp.StatusCode >= 400 {
		return newHubError(resp.StatusCode, data)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("avenor hub: decode response: %w", err)
	}
	return nil
}

// newHubError maps Avenor's coded error bodies onto HubError. Version
// conflicts carry the current summary so the caller can show a banner.
func newHubError(status int, data []byte) error {
	var body struct {
		Code             string `json:"code"`
		Error            string `json:"error"`
		Message          string `json:"message"`
		CurrentVersion   uint64 `json:"current_version"`
		CurrentSummary   string `json:"current_summary"`
		SummaryUpdatedBy string `json:"summary_updated_by"`
		SummaryUpdatedAt int64  `json:"summary_updated_at"`
	}
	if len(data) > 0 {
		_ = json.Unmarshal(data, &body)
	}
	hubErr := &HubError{Status: status, Code: body.Code, Message: firstNonEmptyText(body.Error, body.Message)}
	if status == http.StatusConflict || body.Code == "version-conflict" {
		hubErr.Conflict = &Conflict{
			CurrentVersion:   body.CurrentVersion,
			CurrentSummary:   body.CurrentSummary,
			SummaryUpdatedBy: body.SummaryUpdatedBy,
			SummaryUpdatedAt: body.SummaryUpdatedAt,
		}
	}
	if hubErr.Message == "" {
		hubErr.Message = http.StatusText(status)
	}
	return hubErr
}

func firstNonEmptyText(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
