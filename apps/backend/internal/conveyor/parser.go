package conveyor

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// parseFrontmatter splits a markdown file with optional YAML frontmatter (`--- ... ---`).
func parseFrontmatter(data []byte) (map[string]any, string) {
	meta := make(map[string]any)
	trimmed := bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")) // strip UTF-8 BOM if present
	if !bytes.HasPrefix(trimmed, []byte("---\n")) && !bytes.HasPrefix(trimmed, []byte("---\r\n")) {
		return meta, strings.TrimSpace(string(trimmed))
	}
	rest := trimmed[4:]
	if bytes.HasPrefix(trimmed, []byte("---\r\n")) {
		rest = trimmed[5:]
	}
	idx := bytes.Index(rest, []byte("\n---"))
	if idx < 0 {
		return meta, strings.TrimSpace(string(trimmed))
	}
	fmBytes := rest[:idx]
	bodyStart := idx + 4
	body := ""
	if bodyStart < len(rest) {
		body = strings.TrimSpace(string(rest[bodyStart:]))
	}
	_ = yaml.Unmarshal(fmBytes, &meta)
	if meta == nil {
		meta = make(map[string]any)
	}
	return meta, body
}

func metaString(meta map[string]any, key string) string {
	v, ok := meta[key]
	if !ok || v == nil {
		return ""
	}
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t)
	case int, int64, uint64, float64, bool:
		return fmt.Sprintf("%v", t)
	default:
		return strings.TrimSpace(fmt.Sprintf("%v", t))
	}
}

func metaStringSlice(meta map[string]any, key string) []string {
	v, ok := meta[key]
	if !ok || v == nil {
		return nil
	}
	list, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		s := strings.TrimSpace(fmt.Sprintf("%v", item))
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func classifyArtifactKind(filePath, title, contentFormat string) string {
	lowerName := strings.ToLower(filepath.Base(filePath))
	lowerTitle := strings.ToLower(title)
	lowerFmt := strings.ToLower(contentFormat)
	ext := strings.ToLower(filepath.Ext(filePath))

	switch {
	case ext == ".bpmn" || strings.Contains(lowerFmt, "bpmn") || strings.Contains(lowerName, "bpmn"):
		return "bpmn"
	case ext == ".mmd" || strings.Contains(lowerFmt, "mermaid") || strings.Contains(lowerName, "mermaid"):
		return "mermaid"
	case strings.Contains(lowerName, "prd") || strings.Contains(lowerTitle, "prd"):
		return "prd"
	case strings.Contains(lowerName, "arch") || strings.Contains(lowerTitle, "arch") || strings.Contains(lowerTitle, "архитектур"):
		return "arch"
	case strings.Contains(lowerName, "ux") || strings.Contains(lowerTitle, "дизайн") || strings.Contains(lowerTitle, "ux"):
		return "ux"
	case ext != ".md" && ext != ".markdown":
		return "file"
	default:
		return "other"
	}
}

// ScanBlagoDir parses ~/blago/production (projects, components, requirements/artifacts, issues)
// without touching messages/ or meetings/ (those belong to the ProjectContext track).
func ScanBlagoDir(rootDir string) (*BlagoSnapshot, error) {
	now := time.Now().UTC()
	nowStr := now.Format(time.RFC3339)
	snap := &BlagoSnapshot{
		RootDir:    rootDir,
		ScannedAt:  now,
		Projects:   []Project{},
		Components: []Component{},
		Artifacts:  []Artifact{},
		Issues:     []BlagoIssue{},
	}

	entries, err := os.ReadDir(rootDir)
	if err != nil {
		return nil, fmt.Errorf("conveyor: read blago dir %q: %w", rootDir, err)
	}

	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		if entry.Name() == "rooms" {
			continue
		}
		projDir := filepath.Join(rootDir, entry.Name())
		projFile := filepath.Join(projDir, "project.md")
		data, err := os.ReadFile(projFile)
		if err != nil {
			continue
		}
		meta, body := parseFrontmatter(data)
		projID := metaString(meta, "id")
		if projID == "" {
			continue
		}
		title := metaString(meta, "title")
		if title == "" {
			title = entry.Name()
		}
		proj := Project{
			BlagoID:     projID,
			Hash:        metaString(meta, "hash"),
			Slug:        entry.Name(),
			Title:       title,
			Status:      metaString(meta, "status"),
			Description: body,
			DirPath:     projDir,
			RepoIDs:     []string{},
			SyncedAt:    nowStr,
		}
		snap.Projects = append(snap.Projects, proj)

		// Project-level requirements (artifacts) and issues
		snap.Artifacts = append(snap.Artifacts, scanRequirementsDir(filepath.Join(projDir, "requirements"), ScopeProject, projID, nowStr)...)
		snap.Issues = append(snap.Issues, scanIssuesDir(filepath.Join(projDir, "issues"), projID, "")...)

		// Components under <project>/components/*
		compsRoot := filepath.Join(projDir, "components")
		compEntries, err := os.ReadDir(compsRoot)
		if err != nil {
			continue
		}
		for _, ce := range compEntries {
			if !ce.IsDir() || strings.HasPrefix(ce.Name(), ".") {
				continue
			}
			compDir := filepath.Join(compsRoot, ce.Name())
			compFile := filepath.Join(compDir, "component.md")
			cdata, err := os.ReadFile(compFile)
			if err != nil {
				continue
			}
			cmeta, cbody := parseFrontmatter(cdata)
			compID := metaString(cmeta, "id")
			if compID == "" {
				continue
			}
			ctitle := metaString(cmeta, "title")
			if ctitle == "" {
				ctitle = ce.Name()
			}
			comp := Component{
				BlagoID:        compID,
				ProjectBlagoID: projID,
				Hash:           metaString(cmeta, "hash"),
				Slug:           ce.Name(),
				Title:          ctitle,
				Status:         metaString(cmeta, "status"),
				Description:    cbody,
				DirPath:        compDir,
				RepoIDs:        []string{},
				SyncedAt:       nowStr,
			}
			snap.Components = append(snap.Components, comp)

			snap.Artifacts = append(snap.Artifacts, scanRequirementsDir(filepath.Join(compDir, "requirements"), ScopeComponent, compID, nowStr)...)
			snap.Issues = append(snap.Issues, scanIssuesDir(filepath.Join(compDir, "issues"), projID, compID)...)
		}
	}

	return snap, nil
}

func scanRequirementsDir(dir string, scope ArtifactScope, scopeID, nowStr string) []Artifact {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []Artifact
	for _, entry := range entries {
		if entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		fullPath := filepath.Join(dir, entry.Name())
		info, err := entry.Info()
		if err != nil {
			continue
		}
		updatedAt := info.ModTime().UTC().Format(time.RFC3339)
		if updatedAt == "" {
			updatedAt = nowStr
		}

		ext := strings.ToLower(filepath.Ext(entry.Name()))
		var reqID, title, contentFormat string
		if ext == ".md" || ext == ".markdown" {
			data, err := os.ReadFile(fullPath)
			if err == nil {
				meta, _ := parseFrontmatter(data)
				reqID = metaString(meta, "id")
				title = metaString(meta, "title")
				contentFormat = metaString(meta, "content_format")
				if u := metaString(meta, "updated_at"); u != "" {
					updatedAt = u
				}
			}
		}
		if title == "" {
			title = strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name()))
		}
		pubStatus := PublishStatusDraftLocal
		if reqID != "" {
			pubStatus = PublishStatusPublished
		}
		out = append(out, Artifact{
			Scope:         scope,
			ScopeID:       scopeID,
			BlagoReqID:    reqID,
			Kind:          classifyArtifactKind(fullPath, title, contentFormat),
			Title:         title,
			FilePath:      fullPath,
			PublishMode:   PublishModeManual,
			PublishStatus: pubStatus,
			UpdatedAt:     updatedAt,
		})
	}
	return out
}

func scanIssuesDir(dir, projectID, componentID string) []BlagoIssue {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []BlagoIssue
	for _, entry := range entries {
		if entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		if !strings.HasSuffix(strings.ToLower(entry.Name()), ".md") {
			continue
		}
		fullPath := filepath.Join(dir, entry.Name())
		data, err := os.ReadFile(fullPath)
		if err != nil {
			continue
		}
		meta, body := parseFrontmatter(data)
		id := metaString(meta, "id")
		if id == "" {
			continue
		}
		out = append(out, BlagoIssue{
			ID:             id,
			Title:          metaString(meta, "title"),
			ProjectID:      projectID,
			ComponentID:    componentID,
			ProjectTitle:   metaString(meta, "project_title"),
			ComponentTitle: metaString(meta, "component_title"),
			Status:         metaString(meta, "status"),
			Priority:       metaString(meta, "priority"),
			Submaster:      metaString(meta, "submaster"),
			Creators:       metaStringSlice(meta, "creators"),
			Hash:           metaString(meta, "hash"),
			ProjectHash:    metaString(meta, "project_hash"),
			FilePath:       fullPath,
			Description:    body,
			UpdatedAt:      metaString(meta, "updated_at"),
		})
	}
	return out
}
