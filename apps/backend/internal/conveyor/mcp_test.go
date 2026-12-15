package conveyor

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func callMCP(t *testing.T, router *gin.Engine, payload map[string]any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(payload)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/mcp/blago", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())

	var out map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out), "raw=%s", w.Body.String())
	return out
}

func TestBlagoMCPServerAndContextACL(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx := context.Background()
	db := newTestDB(t)
	store, err := NewStore(db, db)
	require.NoError(t, err)

	root := writeTestBlagoTree(t)

	// Add .blago/config.json with active user "ant" for ACL testing
	require.NoError(t, os.MkdirAll(filepath.Join(root, ".blago"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, ".blago", "config.json"), []byte(`{"username":"ant"}`), 0o644))

	// Add today's chat message and a meeting transcription
	today := time.Now().UTC().Format("2006-01-02")
	require.NoError(t, os.WriteFile(
		filepath.Join(root, "7-blagorost", "messages", today+".md"),
		[]byte("# "+today+"\nОбсуждали архитектуру BlagoBridge и MCP индекс."),
		0o644,
	))
	require.NoError(t, os.WriteFile(
		filepath.Join(root, "7-blagorost", "meetings", today+"_120000.memo.md"),
		[]byte("# Звонок по Конвейеру\nРешили делать /mcp/blago."),
		0o644,
	))

	tr := &fakeTransport{}
	bridge := NewBridge(Config{BlagoDir: root, DisableWatcher: true}, store, tr, nil)
	require.NoError(t, bridge.ScanAndSync(ctx))

	router := gin.New()
	RegisterRoutes(router, bridge)

	// 1. tools/list must expose all 14 Blago tools
	listResp := callMCP(t, router, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/list",
	})
	resMap := listResp["result"].(map[string]any)
	tools := resMap["tools"].([]any)
	require.Len(t, tools, 14)

	// 2. blago_search_artifacts finds PRD Content by full text
	searchResp := callMCP(t, router, map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "blago_search_artifacts",
			"arguments": map[string]any{
				"query":        "PRD Content",
				"component_id": "79",
			},
		},
	})
	searchText := searchResp["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	require.Contains(t, searchText, "5eba9c7a-b25b-4e3c-8134-c08859ee5686")

	// 3. blago_query_project_chat succeeds for active user "ant"
	chatResp := callMCP(t, router, map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "blago_query_project_chat",
			"arguments": map[string]any{
				"project_id": "7",
				"days":       7,
				"query":      "BlagoBridge",
				"user":       "ant",
			},
		},
	})
	chatRes := chatResp["result"].(map[string]any)
	require.NotEqual(t, true, chatRes["isError"])
	chatText := chatRes["content"].([]any)[0].(map[string]any)["text"].(string)
	require.Contains(t, chatText, "BlagoBridge")

	// 4. blago_query_project_chat denies unauthorized user "stranger" (ACL)
	denyResp := callMCP(t, router, map[string]any{
		"jsonrpc": "2.0",
		"id":      4,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "blago_query_project_chat",
			"arguments": map[string]any{
				"project_id": "7",
				"user":       "stranger",
			},
		},
	})
	denyRes := denyResp["result"].(map[string]any)
	require.Equal(t, true, denyRes["isError"])

	// 5. blago_list_project_meetings lists and reads memo
	meetResp := callMCP(t, router, map[string]any{
		"jsonrpc": "2.0",
		"id":      5,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "blago_list_project_meetings",
			"arguments": map[string]any{
				"project_id":   "7",
				"meeting_name": today + "_120000.memo.md",
				"user":         "ant",
			},
		},
	})
	meetText := meetResp["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	require.Contains(t, meetText, "/mcp/blago")
}
