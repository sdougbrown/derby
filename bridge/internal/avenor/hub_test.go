package avenor

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func staticToken(token string) func() (string, error) {
	return func() (string, error) { return token, nil }
}

func TestHubGroupConflict(t *testing.T) {
	var gotPath, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		data, _ := io.ReadAll(r.Body)
		gotBody = string(data)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_, _ = io.WriteString(w, `{"code":"version-conflict","error":"summary version changed","current_version":7,"current_summary":"pinned","summary_updated_by":"horse","summary_updated_at":1700}`)
	}))
	defer srv.Close()

	hub := &Hub{URL: srv.URL, OperatorToken: staticToken("op-token")}
	_, err := hub.GroupUpdate(t.Context(), "build", "new summary", 3)
	var hubErr *HubError
	if !errors.As(err, &hubErr) {
		t.Fatalf("GroupUpdate error = %v, want *HubError", err)
	}
	if hubErr.Status != http.StatusConflict || hubErr.Code != "version-conflict" {
		t.Fatalf("hub error = %+v, want 409 version-conflict", hubErr)
	}
	if hubErr.Conflict == nil {
		t.Fatal("hub error carries no conflict body")
	}
	if hubErr.Conflict.CurrentVersion != 7 || hubErr.Conflict.CurrentSummary != "pinned" {
		t.Fatalf("conflict = %+v", *hubErr.Conflict)
	}
	if hubErr.Conflict.SummaryUpdatedBy != "horse" || hubErr.Conflict.SummaryUpdatedAt != 1700 {
		t.Fatalf("conflict attribution = %+v", *hubErr.Conflict)
	}
	if gotPath != "/groups/build/summary" {
		t.Fatalf("path = %q", gotPath)
	}
	if gotBody != `{"summary":"new summary","expected_version":3}` {
		t.Fatalf("update body = %q", gotBody)
	}
}

func TestHubWritesSendOperatorLabel(t *testing.T) {
	var mu sync.Mutex
	var auths, labels, paths, bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		mu.Lock()
		auths = append(auths, r.Header.Get("Authorization"))
		labels = append(labels, r.Header.Get("X-Avenor-Operator-Label"))
		paths = append(paths, r.URL.Path)
		bodies = append(bodies, string(data))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"group":{"name":"build","scope":"hub","summary_version":9},"post":{"seq":42,"at":1700,"from_label":"derby","body":"hi"}}`)
	}))
	defer srv.Close()

	tokenFile := filepath.Join(t.TempDir(), "operator")
	if err := os.WriteFile(tokenFile, []byte("op-one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	hub := &Hub{
		URL: srv.URL,
		OperatorToken: func() (string, error) {
			data, err := os.ReadFile(tokenFile)
			return strings.TrimSpace(string(data)), err
		},
	}
	if _, err := hub.GroupPost(t.Context(), "build", "hi", []string{"horse"}, true); err != nil {
		t.Fatalf("GroupPost: %v", err)
	}
	if err := os.WriteFile(tokenFile, []byte("op-two\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := hub.GroupClose(t.Context(), "build", "done"); err != nil {
		t.Fatalf("GroupClose: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(auths) != 2 {
		t.Fatalf("requests = %d, want 2", len(auths))
	}
	if auths[0] != "Bearer op-one" || auths[1] != "Bearer op-two" {
		t.Fatalf("authorization headers = %v, want the token read at use time", auths)
	}
	for i, label := range labels {
		if label != "derby" {
			t.Fatalf("request %d operator label = %q, want derby", i, label)
		}
	}
	if paths[0] != "/groups/build/posts" || paths[1] != "/groups/build/close" {
		t.Fatalf("paths = %v", paths)
	}
	if bodies[0] != `{"body":"hi","notify":["horse"],"notify_members":true}` {
		t.Fatalf("post body = %q", bodies[0])
	}
	if bodies[1] != `{"reason":"done"}` {
		t.Fatalf("close body = %q", bodies[1])
	}
}

func TestHubWritesWithoutOperator(t *testing.T) {
	var requests int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	for _, tc := range []struct {
		name  string
		token func() (string, error)
	}{
		{name: "no token func"},
		{name: "empty token", token: staticToken("")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hub := &Hub{URL: srv.URL, OperatorToken: tc.token}
			if _, err := hub.GroupPost(t.Context(), "build", "hi", nil, false); !errors.Is(err, ErrOperatorNotConfigured) {
				t.Fatalf("GroupPost error = %v, want ErrOperatorNotConfigured", err)
			}
			if _, err := hub.GroupUpdate(t.Context(), "build", "s", 1); !errors.Is(err, ErrOperatorNotConfigured) {
				t.Fatalf("GroupUpdate error = %v, want ErrOperatorNotConfigured", err)
			}
			if _, err := hub.GroupClose(t.Context(), "build", ""); !errors.Is(err, ErrOperatorNotConfigured) {
				t.Fatalf("GroupClose error = %v, want ErrOperatorNotConfigured", err)
			}
		})
	}
	if requests != 0 {
		t.Fatalf("requests sent without an operator token = %d, want 0", requests)
	}
}

func TestHubReadsAllowlist(t *testing.T) {
	var mu sync.Mutex
	var requestURIs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requestURIs = append(requestURIs, r.RequestURI)
		mu.Unlock()
		if got := r.Header.Get("Authorization"); got != "Bearer observer" {
			t.Errorf("authorization = %q, want the observer token", got)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/sessions":
			_, _ = io.WriteString(w, `{"conversations":[{"conversation_id":"c1","label":"horse","node":"sparky","kind":"run","status":"working","backend":"poo","model":"m","dir":"/code","session_id":"ses_1","working_on":"gates","pending_permission":true,"activity_at":11,"last_seen":12,"groups":["build"],"tell_target":"secret","last_message_target":"secret","run_ids":["r1"]}]}`)
		case "/groups":
			_, _ = io.WriteString(w, `{"groups":[{"name":"build","scope":"hub","summary_preview":"pin","summary_version":2,"member_count":1,"member_labels":["horse"],"post_count":4,"latest_seq":9,"updated_at":10,"closed_at":0,"internal_note":"secret"}],"next_cursor":"c","has_more":true}`)
		default:
			_, _ = io.WriteString(w, `{"group":{"name":"build","scope":"hub","summary":"pin","summary_version":2,"summary_updated_by":"horse","summary_updated_at":5,"created_at":1,"updated_at":2,"earliest_seq":1,"latest_seq":9,"members":[{"label":"horse","node":"sparky","repo":"derby","status":"working","model":"m","working_on":"gates","pending_permission":false,"role":"member","joined_at":3,"live":true,"conversation_id":"secret"}],"private_field":"secret"},"posts":[{"seq":9,"at":10,"from_label":"horse","from_node":"sparky","body":"hi","from_conversation_id":"secret"}],"next_seq":9,"has_more":false,"truncated":true}`)
		}
	}))
	defer srv.Close()

	hub := &Hub{URL: srv.URL, ObserverToken: staticToken("observer")}

	conversations, err := hub.Conversations(t.Context())
	if err != nil {
		t.Fatalf("Conversations: %v", err)
	}
	groups, err := hub.Groups(t.Context(), GroupListParams{Scope: "all", IncludeClosed: true, Cursor: "b", Limit: 25})
	if err != nil {
		t.Fatalf("Groups: %v", err)
	}
	read, err := hub.GroupRead(t.Context(), "ops board", GroupReadParams{AfterSeq: 4, Limit: 10, Tail: true})
	if err != nil {
		t.Fatalf("GroupRead: %v", err)
	}

	if len(conversations) != 1 || conversations[0].WorkingOn != "gates" || !conversations[0].PendingPermission {
		t.Fatalf("conversations = %+v", conversations)
	}
	if len(groups.Groups) != 1 || !groups.HasMore || groups.NextCursor != "c" {
		t.Fatalf("groups = %+v", groups)
	}
	if read.Name != "build" || read.Summary != "pin" || !read.Truncated || read.NextSeq != 9 {
		t.Fatalf("group read = %+v", read)
	}
	if len(read.Members) != 1 || read.Members[0].Role != "member" || !read.Members[0].Live {
		t.Fatalf("members = %+v", read.Members)
	}
	if len(read.Posts) != 1 || read.Posts[0].Body != "hi" {
		t.Fatalf("posts = %+v", read.Posts)
	}

	encoded, err := json.Marshal(struct {
		Conversations []Conversation `json:"conversations"`
		Groups        GroupList      `json:"groups"`
		Read          GroupRead      `json:"read"`
	}{conversations, groups, read})
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"secret", "tell_target", "last_message_target", "run_ids", "internal_note", "conversation_id\":\"secret"} {
		if strings.Contains(string(encoded), forbidden) {
			t.Fatalf("allowlisted output contains %q: %s", forbidden, encoded)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if len(requestURIs) != 3 {
		t.Fatalf("requests = %v", requestURIs)
	}
	if requestURIs[1] != "/groups?cursor=b&include_closed=true&limit=25&scope=all" {
		t.Fatalf("group list query = %q", requestURIs[1])
	}
	if !strings.HasPrefix(requestURIs[2], "/groups/ops%20board/posts?") {
		t.Fatalf("group read path = %q", requestURIs[2])
	}
	for _, want := range []string{"after_seq=4", "limit=10", "tail=true"} {
		if !strings.Contains(requestURIs[2], want) {
			t.Fatalf("group read query = %q, missing %s", requestURIs[2], want)
		}
	}
}
