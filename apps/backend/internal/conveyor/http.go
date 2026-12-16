package conveyor

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"
	"github.com/jmoiron/sqlx"
	"go.uber.org/zap"
)

// Attach initializes the Conveyor module (schema, BlagoBridge, background watcher, HTTP routes)
// and binds its lifecycle into the host server's cleanup hooks (ADR-1: single-call integration).
func Attach(
	ctx context.Context,
	router *gin.Engine,
	writer, reader *sqlx.DB,
	logger *zap.Logger,
	addRestoreCleanup func(func() error),
	deps ...RuntimeDeps,
) (*BlagoBridge, error) {
	if writer == nil {
		return nil, nil
	}
	bridge, err := NewFromEnv(writer, reader, logger)
	if err != nil {
		return nil, err
	}
	if len(deps) > 0 {
		bridge.SetRuntimeDeps(deps[0])
	}
	RegisterRoutes(router, bridge)

	if strings.TrimSpace(os.Getenv("CONVEYOR_BLAGO_MCP_DISABLE")) != "1" && strings.TrimSpace(os.Getenv("CONVEYOR_BLAGO_MCP_URL")) == "" {
		_ = os.Setenv("CONVEYOR_BLAGO_MCP_URL", "http://127.0.0.1:38431/mcp/blago")
	}

	bridgeCtx := ctx
	var wg sync.WaitGroup
	unsubEvents := bridge.SubscribeTaskEvents(bridgeCtx)
	if addRestoreCleanup != nil {
		var bridgeCancel context.CancelFunc
		bridgeCtx, bridgeCancel = context.WithCancel(ctx)
		addRestoreCleanup(func() error {
			unsubEvents()
			bridgeCancel()
			wg.Wait()
			return nil
		})
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		bridge.Start(bridgeCtx)
	}()
	return bridge, nil
}

// RegisterRoutes mounts all /api/v1/conveyor/* endpoints onto the host Gin router.
func RegisterRoutes(router *gin.Engine, bridge *BlagoBridge) {
	if router == nil || bridge == nil {
		return
	}

	// Mount embedded Blago MCP server (Streamable HTTP) at /mcp/blago
	mcpHandler := NewBlagoMCPHandler(bridge)
	router.Any("/mcp/blago", func(c *gin.Context) {
		mcpHandler.ServeHTTP(c.Writer, c.Request)
	})

	g := router.Group("/api/v1/conveyor")
	g.Use(conveyorACLMiddleware(bridge))

	g.GET("/status", func(c *gin.Context) {
		c.JSON(http.StatusOK, bridge.Status())
	})

	g.GET("/me/blago", func(c *gin.Context) {
		ctx := requestContextWithGinIdentity(c)
		uid := bridge.CurrentRequestUserID(ctx)
		if uid == "" {
			c.JSON(http.StatusOK, gin.H{
				"linked":         false,
				"session_status": "unlinked",
				"blago_username": "",
			})
			return
		}
		acc, err := bridge.Store().GetUserBlagoAccount(ctx, uid)
		if errors.Is(err, ErrNotFound) {
			c.JSON(http.StatusOK, gin.H{
				"user_id":        uid,
				"linked":         false,
				"session_status": "unlinked",
				"blago_username": "",
			})
			return
		}
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"user_id":          acc.UserID,
			"linked":           acc.SessionStatus == "active",
			"isolated":         acc.IsIsolated(),
			"syncing":          bridge.IsUserSyncing(acc.UserID),
			"session_status":   acc.SessionStatus,
			"blago_username":   acc.BlagoUsername,
			"blago_coopname":   acc.BlagoCoopname,
			"blago_env":        acc.BlagoEnv,
			"projects_count":   len(acc.AllowedProjectIDs()),
			"components_count": len(acc.AllowedComponentIDs()),
			"last_pull_at":     acc.LastPullAt,
			"last_error":       acc.LastError,
			"linked_at":        acc.LinkedAt,
		})
	})

	g.POST("/me/blago/login", func(c *gin.Context) {
		ctx := requestContextWithGinIdentity(c)
		var body struct {
			Email    string `json:"email"`
			Password string `json:"password"`
		}
		if err := c.ShouldBindJSON(&body); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		res, err := bridge.StartBlagoLogin(ctx, body.Email, body.Password)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, res)
	})

	g.POST("/me/blago/login/2fa", func(c *gin.Context) {
		ctx := requestContextWithGinIdentity(c)
		var body struct {
			ChallengeID string `json:"challenge_id"`
			Code        string `json:"code"`
		}
		if err := c.ShouldBindJSON(&body); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		res, err := bridge.SubmitBlagoLogin2FA(ctx, body.ChallengeID, body.Code)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, res)
	})

	g.POST("/me/blago/logout", func(c *gin.Context) {
		ctx := requestContextWithGinIdentity(c)
		_ = bridge.LogoutCurrentUserBlago(ctx)
		c.JSON(http.StatusOK, gin.H{"linked": false, "isolated": false, "session_status": "unlinked"})
	})

	g.GET("/catalog", func(c *gin.Context) {
		cat, err := bridge.ListCatalog(c.Request.Context())
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, cat)
	})

	g.GET("/pipelines", func(c *gin.Context) {
		ctx := requestContextWithGinIdentity(c)
		items, err := bridge.Store().ListDashboardPipelines(ctx)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		items = bridge.FilterPipelinesForContext(ctx, items)
		c.JSON(http.StatusOK, gin.H{"pipelines": items})
	})

	g.POST("/sync", func(c *gin.Context) {
		ctx := requestContextWithGinIdentity(c)
		acc := bridge.CurrentUserBlagoAccount(ctx)
		if acc == nil || acc.SessionStatus != "active" || acc.BlagoDir == "" {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "требуется вход в Благорост"})
			return
		}
		bridge.TriggerUserBlagoSyncAsync(acc.UserID)
		c.JSON(http.StatusOK, gin.H{"syncing": true, "status": bridge.Status()})
	})

	g.GET("/projects", func(c *gin.Context) {
		ctx := requestContextWithGinIdentity(c)
		includeComponents := c.DefaultQuery("include_components", "true") != "false"
		projects, err := bridge.Store().ListProjects(ctx, includeComponents)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		projects = bridge.FilterProjectsForContext(ctx, projects)
		c.JSON(http.StatusOK, gin.H{"projects": projects})
	})

	g.GET("/projects/:id", func(c *gin.Context) {
		ctx := requestContextWithGinIdentity(c)
		id := c.Param("id")
		if err := bridge.CheckProjectAccess(ctx, id); err != nil {
			c.JSON(http.StatusForbidden, gin.H{"error": err.Error()})
			return
		}
		proj, err := bridge.Store().GetProject(ctx, id)
		if errors.Is(err, ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "project not found"})
			return
		}
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		artifacts, _ := bridge.Store().ListArtifacts(ctx, string(ScopeProject), id, "")
		c.JSON(http.StatusOK, gin.H{
			"project":   proj,
			"artifacts": artifacts,
		})
	})

	g.GET("/projects/:id/chat", func(c *gin.Context) {
		ctx := requestContextWithGinIdentity(c)
		id := c.Param("id")
		days := 7
		if raw := strings.TrimSpace(c.Query("days")); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil {
				days = n
			}
		}
		query := c.Query("q")
		aclUser := c.Query("user")
		msgs, err := bridge.QueryProjectChat(ctx, id, days, query, aclUser)
		if errors.Is(err, ErrAccessDenied) {
			c.JSON(http.StatusForbidden, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "project not found"})
			return
		}
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"project_id": id, "days": days, "messages": msgs})
	})

	g.GET("/projects/:id/meetings", func(c *gin.Context) {
		ctx := requestContextWithGinIdentity(c)
		id := c.Param("id")
		meetingName := c.Query("name")
		aclUser := c.Query("user")
		meetings, err := bridge.ListProjectMeetings(ctx, id, meetingName, aclUser)
		if errors.Is(err, ErrAccessDenied) {
			c.JSON(http.StatusForbidden, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "project not found"})
			return
		}
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"project_id": id, "meetings": meetings})
	})

	g.GET("/components", func(c *gin.Context) {
		ctx := requestContextWithGinIdentity(c)
		projectID := strings.TrimSpace(c.Query("project_id"))
		if projectID != "" {
			if err := bridge.CheckProjectAccess(ctx, projectID); err != nil {
				c.JSON(http.StatusForbidden, gin.H{"error": err.Error()})
				return
			}
		}
		comps, err := bridge.Store().ListComponents(ctx, projectID)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"components": comps})
	})

	g.GET("/components/:id", func(c *gin.Context) {
		ctx := requestContextWithGinIdentity(c)
		id := c.Param("id")
		if err := bridge.CheckComponentAccess(ctx, id); err != nil {
			c.JSON(http.StatusForbidden, gin.H{"error": err.Error()})
			return
		}
		comp, err := bridge.Store().GetComponent(ctx, id)
		if errors.Is(err, ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "component not found"})
			return
		}
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		artifacts, _ := bridge.Store().ListArtifacts(ctx, string(ScopeComponent), id, "")
		releases, _ := bridge.Store().ListReleases(ctx, id)
		issues := bridge.ListIssues("", id)
		linkedTasks := bridge.LinkedTasksByBlagoIssue(ctx)
		pipeline, _ := bridge.Store().GetOrCreateComponentPipeline(ctx, comp)
		c.JSON(http.StatusOK, gin.H{
			"component":    comp,
			"artifacts":    artifacts,
			"releases":     releases,
			"issues":       issues,
			"linked_tasks": linkedTasks,
			"pipeline":     pipeline,
		})
	})

	g.PATCH("/issues/:id/status", func(c *gin.Context) {
		ctx := requestContextWithGinIdentity(c)
		id := c.Param("id")
		var body struct {
			Status string `json:"status"`
		}
		if err := c.ShouldBindJSON(&body); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		if err := bridge.UpdateIssueStatusInBlago(ctx, id, body.Status); err != nil {
			if errors.Is(err, ErrAccessDenied) {
				c.JSON(http.StatusForbidden, gin.H{"error": err.Error()})
				return
			}
			if errors.Is(err, ErrNotFound) {
				c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
				return
			}
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"id": id, "status": strings.ToUpper(strings.TrimSpace(body.Status))})
	})

	g.PATCH("/components/:id/pipeline/options", func(c *gin.Context) {
		id := c.Param("id")
		var patch PipelineOptionsPatch
		if err := c.ShouldBindJSON(&patch); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		p, err := bridge.UpdateComponentPipelineOptions(c.Request.Context(), id, patch)
		if errors.Is(err, ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "component not found"})
			return
		}
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"pipeline": p})
	})

	g.POST("/components/:id/pipeline/transition", func(c *gin.Context) {
		id := c.Param("id")
		var req TransitionPipelineRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		p, err := bridge.TransitionComponentPipeline(requestContextWithGinIdentity(c), id, req)
		if errors.Is(err, ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "component not found"})
			return
		}
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"pipeline": p})
	})

	g.POST("/components/:id/pipeline/approve", func(c *gin.Context) {
		id := c.Param("id")
		var body struct {
			Note string `json:"note"`
		}
		_ = c.ShouldBindJSON(&body)
		p, err := bridge.ApproveComponentPipeline(requestContextWithGinIdentity(c), id, body.Note)
		if errors.Is(err, ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "component not found"})
			return
		}
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"pipeline": p})
	})

	g.POST("/components/:id/pipeline/reject", func(c *gin.Context) {
		id := c.Param("id")
		var body struct {
			ReturnTo PipelineStage `json:"return_to"`
			Reason   string        `json:"reason"`
		}
		_ = c.ShouldBindJSON(&body)
		p, err := bridge.RejectComponentPipeline(c.Request.Context(), id, body.ReturnTo, body.Reason)
		if errors.Is(err, ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "component not found"})
			return
		}
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"pipeline": p})
	})

	g.POST("/components/:id/pipeline/prs", func(c *gin.Context) {
		id := c.Param("id")
		var pr PipelinePR
		if err := c.ShouldBindJSON(&pr); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		p, err := bridge.AttachPipelinePR(c.Request.Context(), id, pr)
		if errors.Is(err, ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "component not found"})
			return
		}
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"pipeline": p})
	})

	g.POST("/components/:id/pipeline/stage-prompt", func(c *gin.Context) {
		id := c.Param("id")
		var body struct {
			Stage PipelineStage `json:"stage"`
			Phase string        `json:"phase"`
		}
		_ = c.ShouldBindJSON(&body)
		p, err := bridge.SendStagePrompt(requestContextWithGinIdentity(c), id, body.Stage, body.Phase)
		if errors.Is(err, ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "component not found"})
			return
		}
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"pipeline": p})
	})

	g.POST("/issues/:id/launch", func(c *gin.Context) {
		id := c.Param("id")
		var req LaunchIssueRequest
		_ = c.ShouldBindJSON(&req)
		res, err := bridge.LaunchIssue(requestContextWithGinIdentity(c), id, req)
		if errors.Is(err, ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, res)
	})

	g.POST("/components/:id/orchestrator", func(c *gin.Context) {
		id := c.Param("id")
		var body struct {
			WorkspaceID    string `json:"workspace_id"`
			AgentProfileID string `json:"agent_profile_id"`
			WorkflowID     string `json:"workflow_id"`
		}
		_ = c.ShouldBindJSON(&body)
		res, err := bridge.LaunchComponentOrchestrator(requestContextWithGinIdentity(c), id, body.WorkspaceID, body.AgentProfileID, body.WorkflowID)
		if errors.Is(err, ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "component not found"})
			return
		}
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, res)
	})

	g.POST("/components/:id/bmad-phase", func(c *gin.Context) {
		id := c.Param("id")
		var body struct {
			Phase          string `json:"phase"`
			WorkspaceID    string `json:"workspace_id"`
			AgentProfileID string `json:"agent_profile_id"`
			WorkflowID     string `json:"workflow_id"`
		}
		if err := c.ShouldBindJSON(&body); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		res, err := bridge.LaunchBMADPhase(requestContextWithGinIdentity(c), id, body.Phase, body.WorkspaceID, body.AgentProfileID, body.WorkflowID)
		if errors.Is(err, ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "component not found"})
			return
		}
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, res)
	})

	g.GET("/time/active", func(c *gin.Context) {
		ctx := requestContextWithGinIdentity(c)
		res, err := bridge.GetGlobalActiveMasterTimer(ctx)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, res)
	})

	g.GET("/components/:id/time", func(c *gin.Context) {
		ctx := requestContextWithGinIdentity(c)
		id := c.Param("id")
		summary, err := bridge.GetMasterTimeSummary(ctx, id)
		if errors.Is(err, ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "component not found"})
			return
		}
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, summary)
	})

	g.POST("/components/:id/time/start", func(c *gin.Context) {
		ctx := requestContextWithGinIdentity(c)
		id := c.Param("id")
		var body struct {
			UserID string `json:"user_id"`
		}
		_ = c.ShouldBindJSON(&body)
		entry, err := bridge.StartMasterTimer(ctx, id, body.UserID)
		if errors.Is(err, ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "component not found"})
			return
		}
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		summary, _ := bridge.GetMasterTimeSummary(ctx, id)
		c.JSON(http.StatusOK, gin.H{"entry": entry, "summary": summary})
	})

	g.POST("/components/:id/time/stop", func(c *gin.Context) {
		ctx := requestContextWithGinIdentity(c)
		id := c.Param("id")
		var body struct {
			Note    string `json:"note"`
			Minutes int    `json:"minutes"`
		}
		_ = c.ShouldBindJSON(&body)
		summary, err := bridge.StopMasterTimer(ctx, id, body.Note, body.Minutes)
		if errors.Is(err, ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "component not found"})
			return
		}
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, summary)
	})

	g.POST("/components/:id/time/manual", func(c *gin.Context) {
		ctx := requestContextWithGinIdentity(c)
		id := c.Param("id")
		var body struct {
			Note    string `json:"note"`
			Minutes int    `json:"minutes"`
		}
		if err := c.ShouldBindJSON(&body); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		summary, err := bridge.LogManualMasterTime(ctx, id, body.Note, body.Minutes)
		if errors.Is(err, ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "component not found"})
			return
		}
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, summary)
	})

	g.PATCH("/components/:id/repos", func(c *gin.Context) {
		id := c.Param("id")
		var body struct {
			RepoIDs []string `json:"repo_ids"`
		}
		if err := c.ShouldBindJSON(&body); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		if err := bridge.Store().UpdateComponentRepos(c.Request.Context(), id, body.RepoIDs); err != nil {
			if errors.Is(err, ErrNotFound) {
				c.JSON(http.StatusNotFound, gin.H{"error": "component not found"})
				return
			}
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		comp, _ := bridge.Store().GetComponent(c.Request.Context(), id)
		c.JSON(http.StatusOK, gin.H{"component": comp})
	})

	g.GET("/artifacts", func(c *gin.Context) {
		scope := strings.TrimSpace(c.Query("scope"))
		scopeID := strings.TrimSpace(c.Query("scope_id"))
		query := strings.TrimSpace(c.Query("q"))
		artifacts, err := bridge.Store().ListArtifacts(c.Request.Context(), scope, scopeID, query)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"artifacts": artifacts})
	})

	g.GET("/artifacts/:id", func(c *gin.Context) {
		id := c.Param("id")
		art, err := bridge.Store().GetArtifact(c.Request.Context(), id)
		if errors.Is(err, ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "artifact not found"})
			return
		}
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		if art.FilePath != "" {
			if data, readErr := os.ReadFile(art.FilePath); readErr == nil {
				art.Content = string(data)
			}
		}
		c.JSON(http.StatusOK, gin.H{"artifact": art})
	})

	g.POST("/artifacts", func(c *gin.Context) {
		var req SaveArtifactRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		art, err := bridge.SaveArtifact(c.Request.Context(), req)
		if errors.Is(err, ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "target project or component not found"})
			return
		}
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusCreated, gin.H{"artifact": art})
	})

	g.POST("/artifacts/:id/publish", func(c *gin.Context) {
		id := c.Param("id")
		art, err := bridge.PublishArtifact(c.Request.Context(), id)
		if errors.Is(err, ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "artifact not found"})
			return
		}
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"artifact": art})
	})

	g.GET("/components/:id/releases", func(c *gin.Context) {
		id := c.Param("id")
		releases, err := bridge.Store().ListReleases(c.Request.Context(), id)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"releases": releases})
	})

	g.POST("/components/:id/releases", func(c *gin.Context) {
		id := c.Param("id")
		var body struct {
			Name       string       `json:"name"`
			Stage      ReleaseStage `json:"stage"`
			WorkflowID string       `json:"workflow_id"`
		}
		if err := c.ShouldBindJSON(&body); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		if strings.TrimSpace(body.Name) == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "release name is required"})
			return
		}
		rel, err := bridge.Store().CreateRelease(c.Request.Context(), Release{
			ComponentBlagoID: id,
			Name:             strings.TrimSpace(body.Name),
			Stage:            body.Stage,
			WorkflowID:       body.WorkflowID,
		})
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusCreated, gin.H{"release": rel})
	})

	g.PATCH("/releases/:id", func(c *gin.Context) {
		id := c.Param("id")
		var body struct {
			Stage ReleaseStage `json:"stage"`
		}
		if err := c.ShouldBindJSON(&body); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		if err := bridge.Store().UpdateReleaseStage(c.Request.Context(), id, body.Stage); err != nil {
			if errors.Is(err, ErrNotFound) {
				c.JSON(http.StatusNotFound, gin.H{"error": "release not found"})
				return
			}
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"id": id, "stage": body.Stage})
	})

	g.POST("/releases/:id/tasks", func(c *gin.Context) {
		id := c.Param("id")
		var body struct {
			KandevTaskID string `json:"kandev_task_id"`
			BlagoIssueID string `json:"blago_issue_id"`
		}
		if err := c.ShouldBindJSON(&body); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		if strings.TrimSpace(body.KandevTaskID) == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "kandev_task_id is required"})
			return
		}
		rt := ReleaseTask{
			ReleaseID:    id,
			KandevTaskID: strings.TrimSpace(body.KandevTaskID),
			BlagoIssueID: strings.TrimSpace(body.BlagoIssueID),
		}
		if err := bridge.Store().AttachReleaseTask(c.Request.Context(), rt); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusCreated, gin.H{"task": rt})
	})
}
