package opensearch

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"emperror.dev/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/webcenter-fr/eino-ext/libs/toolkit/osclient"
	"github.com/webcenter-fr/go-mcp-platform/internal/approval/store"
	"github.com/webcenter-fr/go-mcp-platform/internal/approval/store/storetest"
)

const approvalProtocolIndex = "approval-records-test"

func TestOpenSearchStoreConformance(t *testing.T) {
	url := os.Getenv("OPENSEARCH_URL")
	if url == "" {
		t.Skip("OPENSEARCH_URL is not set; skipping OpenSearch integration test")
	}
	storetest.Run(t, func(t *testing.T) store.ApprovalStore {
		s, err := New(context.Background(), &Config{
			Config: osclient.Config{URLs: []string{url}},
			Index:  "approval-records-test",
		})
		require.NoError(t, err)
		return s
	})
}

// approvalAPIStub is a protocol fake for the two OpenSearch endpoints the
// approval store uses: the index-exists HEAD and the document PUT/GET pair.
type approvalAPIStub struct {
	t  *testing.T
	mu sync.Mutex
	// records holds the stored _source documents keyed by document ID.
	records map[string]storedRecord
}

func writeApprovalJSON(t *testing.T, w http.ResponseWriter, status int, value any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	assert.NoError(t, json.NewEncoder(w).Encode(value))
}

func (s *approvalAPIStub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/")
	parts := strings.Split(path, "/")

	switch {
	case r.Method == http.MethodHead && len(parts) == 1 && parts[0] == approvalProtocolIndex:
		// The index already exists, so New must not create it.
		w.WriteHeader(http.StatusOK)
	case r.Method == http.MethodPut && len(parts) == 3 && parts[0] == approvalProtocolIndex && parts[1] == "_doc":
		assert.Equal(s.t, "true", r.URL.Query().Get("refresh"), "the index call must force a refresh")
		var rec storedRecord
		assert.NoError(s.t, json.NewDecoder(r.Body).Decode(&rec))
		assert.Equal(s.t, parts[2], rec.ID, "the record ID must match the document path")
		s.mu.Lock()
		s.records[parts[2]] = rec
		s.mu.Unlock()
		writeApprovalJSON(s.t, w, http.StatusCreated, map[string]any{
			"_index": approvalProtocolIndex,
			"_id":    parts[2],
			"result": "created",
		})
	case r.Method == http.MethodGet && len(parts) == 3 && parts[0] == approvalProtocolIndex && parts[1] == "_doc":
		s.mu.Lock()
		rec, ok := s.records[parts[2]]
		s.mu.Unlock()
		if !ok {
			writeApprovalJSON(s.t, w, http.StatusNotFound, map[string]any{"found": false})
			return
		}
		writeApprovalJSON(s.t, w, http.StatusOK, map[string]any{
			"_index":  approvalProtocolIndex,
			"_id":     parts[2],
			"found":   true,
			"_source": rec,
		})
	default:
		s.t.Errorf("unexpected OpenSearch request: %s %s", r.Method, r.URL.String())
		writeApprovalJSON(s.t, w, http.StatusBadRequest, map[string]any{"error": "unexpected request"})
	}
}

// newApprovalOpenSearchStub serves the minimal approval-store protocol surface
// so the osclient v4 request encoding and response decoding run without a live
// OpenSearch.
func newApprovalOpenSearchStub(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(&approvalAPIStub{t: t, records: make(map[string]storedRecord)})
	t.Cleanup(server.Close)
	return server
}

func TestOpenSearchStoreDocumentProtocol(t *testing.T) {
	ctx := context.Background()
	server := newApprovalOpenSearchStub(t)

	s, err := New(ctx, &Config{
		Config: osclient.Config{URLs: []string{server.URL}},
		Index:  approvalProtocolIndex,
	})
	require.NoError(t, err)

	// Timestamps must stay in the future: Get() expires a still-pending record
	// whose ExpiresAt has passed.
	now := time.Now().UTC()
	rec := &store.Record{
		ID:         "rec-1",
		ServerName: "github",
		ToolName:   "github_file_write",
		Instance:   "corp",
		Args:       json.RawMessage(`{"path":"README.md"}`),
		ArgsHash:   "hash",
		Requester:  store.Requester{Sub: "sub-alice", User: "alice"},
		State:      store.StatePending,
		CreatedAt:  now,
		ExpiresAt:  now.Add(time.Hour),
	}
	require.NoError(t, s.Create(ctx, rec))

	got, err := s.Get(ctx, "rec-1")
	require.NoError(t, err)
	assert.Equal(t, "rec-1", got.ID)
	assert.JSONEq(t, string(rec.Args), string(got.Args))
	assert.Equal(t, "sub-alice", got.Requester.Sub)
	assert.Equal(t, store.StatePending, got.State)

	_, err = s.Get(ctx, "missing")
	require.Error(t, err)
	assert.True(t, errors.Is(err, store.ErrNotFound), "a missing document must map to ErrNotFound, got %v", err)
}
