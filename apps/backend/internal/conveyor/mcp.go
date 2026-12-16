package conveyor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// NewBlagoMCPHandler builds the embedded Streamable HTTP MCP server mounted at /mcp/blago (ADR-3).
// It exposes read/search/write tools over the BlagoBridge in-memory + SQLite index and
// ACL-checked access to project chats and meeting transcriptions.
func NewBlagoMCPHandler(bridge *BlagoBridge) http.Handler {
	mcpSrv := server.NewMCPServer(
		"conveyor-blago",
		"1.0.0",
		server.WithToolCapabilities(false),
	)

	registerBlagoMCPTools(mcpSrv, bridge)

	return server.NewStreamableHTTPServer(
		mcpSrv,
		server.WithEndpointPath("/mcp/blago"),
		server.WithStateLess(true),
	)
}

func extractSearchSnippet(text, lowerQ string) (string, bool) {
	lower := strings.ToLower(text)
	idx := strings.Index(lower, lowerQ)
	if idx < 0 {
		return "", false
	}
	start := idx - 120
	if start < 0 {
		start = 0
	}
	end := idx + len(lowerQ) + 180
	if end > len(lower) {
		end = len(lower)
	}
	for start > 0 && !utf8.RuneStart(lower[start]) {
		start--
	}
	for end < len(lower) && !utf8.RuneStart(lower[end]) {
		end++
	}
	if len(lower) == len(text) {
		return strings.TrimSpace(text[start:end]), true
	}
	return strings.TrimSpace(lower[start:end]), true
}

func jsonResult(v any) (*mcp.CallToolResult, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("marshal response: %v", err)), nil
	}
	return mcp.NewToolResultText(string(b)), nil
}

func registerBlagoMCPTools(mcpSrv *server.MCPServer, bridge *BlagoBridge) {
	// 1. blago_list_projects
	mcpSrv.AddTool(
		mcp.NewTool("blago_list_projects",
			mcp.WithDescription("List all Blagorost projects and their components from the live Conveyor index."),
			mcp.WithBoolean("include_components", mcp.Description("Include nested components for each project (default true).")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			includeComp := req.GetBool("include_components", true)
			projects, err := bridge.Store().ListProjects(ctx, includeComp)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return jsonResult(map[string]any{
				"projects": projects,
				"count":    len(projects),
			})
		},
	)

	// 2. blago_get_component
	mcpSrv.AddTool(
		mcp.NewTool("blago_get_component",
			mcp.WithDescription("Get full details of a Blagorost component: description, attached repositories, artifacts, releases, and issues."),
			mcp.WithString("component_id", mcp.Required(), mcp.Description("Numeric Blagorost component ID (e.g. '79').")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			compID, err := req.RequireString("component_id")
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			comp, err := bridge.Store().GetComponent(ctx, strings.TrimSpace(compID))
			if errors.Is(err, ErrNotFound) {
				return mcp.NewToolResultError("component not found"), nil
			}
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			artifacts, _ := bridge.Store().ListArtifacts(ctx, string(ScopeComponent), comp.BlagoID, "")
			releases, _ := bridge.Store().ListReleases(ctx, comp.BlagoID)
			issues := bridge.ListIssues("", comp.BlagoID)
			return jsonResult(map[string]any{
				"component": comp,
				"artifacts": artifacts,
				"releases":  releases,
				"issues":    issues,
			})
		},
	)

	// 3. blago_search_artifacts
	mcpSrv.AddTool(
		mcp.NewTool("blago_search_artifacts",
			mcp.WithDescription("Search across all Blagorost requirements, PRDs, architectures, UX specs, BPMN/Mermaid diagrams, and attached files (both metadata and full text)."),
			mcp.WithString("query", mcp.Required(), mcp.Description("Search query substring (case-insensitive).")),
			mcp.WithString("project_id", mcp.Description("Optional project Blagorost ID filter.")),
			mcp.WithString("component_id", mcp.Description("Optional component Blagorost ID filter.")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			query, err := req.RequireString("query")
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			projectID := strings.TrimSpace(req.GetString("project_id", ""))
			componentID := strings.TrimSpace(req.GetString("component_id", ""))

			scope := ""
			scopeID := ""
			if componentID != "" {
				scope = string(ScopeComponent)
				scopeID = componentID
			} else if projectID != "" {
				scope = string(ScopeProject)
				scopeID = projectID
			}

			all, err := bridge.Store().ListArtifacts(ctx, scope, scopeID, "")
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}

			lowerQ := strings.ToLower(strings.TrimSpace(query))
			type hit struct {
				Artifact Artifact `json:"artifact"`
				Snippet  string   `json:"snippet,omitempty"`
			}
			var hits []hit
			for _, a := range all {
				metaMatch := strings.Contains(strings.ToLower(a.Title), lowerQ) ||
					strings.Contains(strings.ToLower(a.FilePath), lowerQ) ||
					strings.Contains(strings.ToLower(a.Kind), lowerQ)
				snippet := ""
				bodyMatch := false
				if a.FilePath != "" {
					if raw, rerr := os.ReadFile(a.FilePath); rerr == nil {
						snippet, bodyMatch = extractSearchSnippet(string(raw), lowerQ)
					}
				}
				if metaMatch || bodyMatch {
					hits = append(hits, hit{Artifact: a, Snippet: snippet})
					if len(hits) >= 30 {
						break
					}
				}
			}
			return jsonResult(map[string]any{
				"query": query,
				"count": len(hits),
				"hits":  hits,
			})
		},
	)

	// 4. blago_read_artifact
	mcpSrv.AddTool(
		mcp.NewTool("blago_read_artifact",
			mcp.WithDescription("Read the full content and metadata of a Blagorost artifact by conveyor artifact ID or Blagorost requirement UUID."),
			mcp.WithString("artifact_id", mcp.Required(), mcp.Description("Conveyor artifact ID or Blagorost requirement ID.")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			id, err := req.RequireString("artifact_id")
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			art, err := bridge.Store().GetArtifact(ctx, strings.TrimSpace(id))
			if errors.Is(err, ErrNotFound) {
				return mcp.NewToolResultError("artifact not found"), nil
			}
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			if art.FilePath != "" {
				if raw, rerr := os.ReadFile(art.FilePath); rerr == nil {
					art.Content = string(raw)
				}
			}
			return jsonResult(art)
		},
	)

	// 5. blago_save_artifact
	mcpSrv.AddTool(
		mcp.NewTool("blago_save_artifact",
			mcp.WithDescription("Save a new artifact (PRD, architecture, UX, diagram, or markdown doc) into the canonical Blagorost folder. In 'manual' mode it stays as pending_approval; in 'auto' mode it pushes to Blagorost."),
			mcp.WithString("scope", mcp.Required(), mcp.Description("Target scope: 'project' or 'component'.")),
			mcp.WithString("target_id", mcp.Required(), mcp.Description("Blagorost project_id or component_id.")),
			mcp.WithString("title", mcp.Required(), mcp.Description("Human-readable title of the artifact.")),
			mcp.WithString("content", mcp.Required(), mcp.Description("Full content of the artifact.")),
			mcp.WithString("kind", mcp.Description("Optional kind: prd, arch, ux, bpmn, mermaid, file, other.")),
			mcp.WithString("filename", mcp.Description("Optional filename (e.g. 'ux-spec.md').")),
			mcp.WithString("publish_mode", mcp.Description("Publication mode: 'manual' (default) or 'auto'.")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			scope, err := req.RequireString("scope")
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			targetID, err := req.RequireString("target_id")
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			title, err := req.RequireString("title")
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			content, err := req.RequireString("content")
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			art, err := bridge.SaveArtifact(ctx, SaveArtifactRequest{
				Scope:       ArtifactScope(strings.TrimSpace(scope)),
				ScopeID:     strings.TrimSpace(targetID),
				Title:       title,
				Content:     content,
				Kind:        strings.TrimSpace(req.GetString("kind", "")),
				Filename:    strings.TrimSpace(req.GetString("filename", "")),
				PublishMode: PublishMode(strings.TrimSpace(req.GetString("publish_mode", string(PublishModeManual)))),
			})
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return jsonResult(art)
		},
	)

	// 6. blago_query_project_chat
	mcpSrv.AddTool(
		mcp.NewTool("blago_query_project_chat",
			mcp.WithDescription("Read recent messages from a parent project's chat (messages/*.md) on explicit request, enforcing Blagorost user ACL."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Blagorost root project ID.")),
			mcp.WithNumber("days", mcp.Description("How many recent days to include (default 7, max 90).")),
			mcp.WithString("query", mcp.Description("Optional case-insensitive substring filter.")),
			mcp.WithString("user", mcp.Description("Optional Blagorost username for explicit ACL verification.")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			projectID, err := req.RequireString("project_id")
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			days := req.GetInt("days", 7)
			query := req.GetString("query", "")
			aclUser := req.GetString("user", "")
			files, err := bridge.QueryProjectChat(ctx, strings.TrimSpace(projectID), days, query, aclUser)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return jsonResult(map[string]any{
				"project_id": projectID,
				"days":       days,
				"count":      len(files),
				"messages":   files,
			})
		},
	)

	// 7. blago_list_project_meetings
	mcpSrv.AddTool(
		mcp.NewTool("blago_list_project_meetings",
			mcp.WithDescription("List call transcriptions and memos (meetings/*.md) for a project, or read a specific meeting by filename, enforcing Blagorost user ACL."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Blagorost root project ID.")),
			mcp.WithString("meeting_name", mcp.Description("Optional exact filename to read full transcription/memo content.")),
			mcp.WithString("user", mcp.Description("Optional Blagorost username for explicit ACL verification.")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			projectID, err := req.RequireString("project_id")
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			meetingName := req.GetString("meeting_name", "")
			aclUser := req.GetString("user", "")
			meetings, err := bridge.ListProjectMeetings(ctx, strings.TrimSpace(projectID), meetingName, aclUser)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return jsonResult(map[string]any{
				"project_id": projectID,
				"count":      len(meetings),
				"meetings":   meetings,
			})
		},
	)

	// 8. blago_create_release
	mcpSrv.AddTool(
		mcp.NewTool("blago_create_release",
			mcp.WithDescription("Create a new Release slice for a Blagorost component to group epic issues and drive them through pipeline stages (dev, audit, docs, testnet, prod, done)."),
			mcp.WithString("component_id", mcp.Required(), mcp.Description("Blagorost component ID.")),
			mcp.WithString("name", mcp.Required(), mcp.Description("Release name (e.g. 'v1.0.0').")),
			mcp.WithString("stage", mcp.Description("Initial stage: dev (default), audit, docs, testnet, prod, done.")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			compID, err := req.RequireString("component_id")
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			name, err := req.RequireString("name")
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			stage := ReleaseStage(strings.TrimSpace(req.GetString("stage", string(StageDev))))
			rel, err := bridge.Store().CreateRelease(ctx, Release{
				ComponentBlagoID: strings.TrimSpace(compID),
				Name:             strings.TrimSpace(name),
				Stage:            stage,
			})
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return jsonResult(rel)
		},
	)

	// 9. blago_create_issue_in_release
	mcpSrv.AddTool(
		mcp.NewTool("blago_create_issue_in_release",
			mcp.WithDescription("Create a new issue/epic in Blagorost under a component via FIFO blago CLI queue and optionally attach it to a component Release."),
			mcp.WithString("component_id", mcp.Required(), mcp.Description("Blagorost component ID.")),
			mcp.WithString("title", mcp.Required(), mcp.Description("Issue title.")),
			mcp.WithString("description", mcp.Description("Optional Markdown description of the issue.")),
			mcp.WithString("release_id", mcp.Description("Optional Release ID to attach the created issue to.")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			compID, err := req.RequireString("component_id")
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			title, err := req.RequireString("title")
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			desc := req.GetString("description", "")
			releaseID := strings.TrimSpace(req.GetString("release_id", ""))
			transport, _ := bridge.TransportForContext(ctx)
			if transport == nil {
				return mcp.NewToolResultError("blago transport unavailable"), nil
			}
			out, err := transport.CreateIssue(ctx, strings.TrimSpace(compID), strings.TrimSpace(title), desc)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			if acc := bridge.CurrentUserBlagoAccount(ctx); acc != nil && acc.IsIsolated() {
				if snap, serr := ScanBlagoDir(acc.BlagoDir); serr == nil {
					bridge.mergeSnapshot(snap)
				}
			} else {
				_ = bridge.ScanAndSync(ctx)
			}
			// Find newly created issue by matching title in component
			var createdIssue *BlagoIssue
			for _, iss := range bridge.ListIssues("", strings.TrimSpace(compID)) {
				if strings.EqualFold(strings.TrimSpace(iss.Title), strings.TrimSpace(title)) {
					cp := iss
					createdIssue = &cp
					break
				}
			}
			if releaseID != "" && createdIssue != nil {
				_ = bridge.Store().AttachReleaseTask(ctx, ReleaseTask{
					ReleaseID:    releaseID,
					KandevTaskID: "blago:" + createdIssue.ID,
					BlagoIssueID: createdIssue.ID,
				})
			}
			return jsonResult(map[string]any{
				"cli_output": out,
				"issue":      createdIssue,
				"release_id": releaseID,
			})
		},
	)

	// 10. blago_advance_release_stage
	mcpSrv.AddTool(
		mcp.NewTool("blago_advance_release_stage",
			mcp.WithDescription("Move a component Release to a new pipeline stage (dev, audit, docs, testnet, prod, done)."),
			mcp.WithString("release_id", mcp.Required(), mcp.Description("Release UUID.")),
			mcp.WithString("stage", mcp.Required(), mcp.Description("Target stage: dev, audit, docs, testnet, prod, or done.")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			releaseID, err := req.RequireString("release_id")
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			stage, err := req.RequireString("stage")
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			if err := bridge.Store().UpdateReleaseStage(ctx, strings.TrimSpace(releaseID), ReleaseStage(strings.TrimSpace(stage))); err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return jsonResult(map[string]any{"release_id": releaseID, "stage": stage})
		},
	)

	// 11. blago_launch_issue
	mcpSrv.AddTool(
		mcp.NewTool("blago_launch_issue",
			mcp.WithDescription("Move a Blagorost issue into active BLAGODEV execution (TASKS), starting an executor agent with repository and workflow context."),
			mcp.WithString("issue_id", mcp.Required(), mcp.Description("Blagorost issue ID (e.g. '5E3-5').")),
			mcp.WithString("repository_id", mcp.Description("Optional BLAGODEV repository ID (defaults to component repos).")),
			mcp.WithString("workflow_id", mcp.Description("Optional BLAGODEV workflow ID.")),
			mcp.WithString("agent_profile_id", mcp.Description("Optional BLAGODEV agent profile ID.")),
			mcp.WithString("release_id", mcp.Description("Optional Release ID to link this task to.")),
			mcp.WithBoolean("auto_review", mcp.Description("Use the BMAD Epic workflow with automated Auto-Review step on Review transition (recommended for PRD epics).")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			issueID, err := req.RequireString("issue_id")
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			var repoIDs []string
			if r := strings.TrimSpace(req.GetString("repository_id", "")); r != "" {
				repoIDs = []string{r}
			}
			autoReview := req.GetBool("auto_review", false)
			res, err := bridge.LaunchIssue(ctx, issueID, LaunchIssueRequest{
				RepositoryIDs:  repoIDs,
				WorkflowID:     strings.TrimSpace(req.GetString("workflow_id", "")),
				AgentProfileID: strings.TrimSpace(req.GetString("agent_profile_id", "")),
				ReleaseID:      strings.TrimSpace(req.GetString("release_id", "")),
				AutoReview:     &autoReview,
			})
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return jsonResult(res)
		},
	)

	// 12. blago_get_pipeline_state
	mcpSrv.AddTool(
		mcp.NewTool("blago_get_pipeline_state",
			mcp.WithDescription("Get the current delivery pipeline state machine for a component: current strict stage (prep, dev, ci, audit, docs, testnet, approval, prod, retro, done), enabled_stages (all stages are optional checkboxes; audit_required/retro_required mirror it), legacy toggles (blackbox_required, docs_required, testnet_required, approval_required), orchestrator_task_id (the single project agent session for the whole process — stage switches never create tasks), stage_context_dirty, audit_round, gate_status, and history."),
			mcp.WithString("component_id", mcp.Required(), mcp.Description("Blagorost component ID.")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			compID, err := req.RequireString("component_id")
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			comp, err := bridge.Store().GetComponent(ctx, strings.TrimSpace(compID))
			if errors.Is(err, ErrNotFound) {
				return mcp.NewToolResultError("component not found"), nil
			}
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			p, err := bridge.Store().GetOrCreateComponentPipeline(ctx, comp)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return jsonResult(p)
		},
	)

	// 13. blago_request_stage_transition
	mcpSrv.AddTool(
		mcp.NewTool("blago_request_stage_transition",
			mcp.WithDescription("Request Master approval to move a component pipeline to the next strict stage (e.g. audit, docs, testnet, approval, prod, done). Sets gate_status=waiting_approval so the Master sees it on the Dashboard."),
			mcp.WithString("component_id", mcp.Required(), mcp.Description("Blagorost component ID.")),
			mcp.WithString("target_stage", mcp.Required(), mcp.Description("Next stage: dev, audit, docs, testnet, approval, prod, or done.")),
			mcp.WithString("summary", mcp.Required(), mcp.Description("Short report for the Master explaining why the stage is ready to advance.")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			compID, err := req.RequireString("component_id")
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			target, err := req.RequireString("target_stage")
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			summary, err := req.RequireString("summary")
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			p, err := bridge.RequestPipelineTransition(ctx, strings.TrimSpace(compID), PipelineStage(strings.TrimSpace(target)), summary)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return jsonResult(p)
		},
	)

	// 14. blago_attach_pr
	mcpSrv.AddTool(
		mcp.NewTool("blago_attach_pr",
			mcp.WithDescription("Attach a release or fix Pull Request URL to the component's delivery pipeline so Audit, Testnet, and Production stages track all PRs of the release."),
			mcp.WithString("component_id", mcp.Required(), mcp.Description("Blagorost component ID.")),
			mcp.WithString("url", mcp.Required(), mcp.Description("Pull Request URL (GitHub or Gitea).")),
			mcp.WithString("repo", mcp.Description("Optional repository name.")),
			mcp.WithString("title", mcp.Description("Optional PR title.")),
			mcp.WithString("kind", mcp.Description("PR kind: 'release' (default) or 'fix'.")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			compID, err := req.RequireString("component_id")
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			url, err := req.RequireString("url")
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			p, err := bridge.AttachPipelinePR(ctx, strings.TrimSpace(compID), PipelinePR{
				URL:   url,
				Repo:  req.GetString("repo", ""),
				Title: req.GetString("title", ""),
				Kind:  req.GetString("kind", "release"),
			})
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return jsonResult(p)
		},
	)
}
