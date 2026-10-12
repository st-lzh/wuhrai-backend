package memory

import (
	"context"
	"fmt"

	"github.com/st-lzh/kubelet-wuhrai/gollm"
	"k8s.io/klog/v2"
)

// MemoryReadTool 读取记忆的工具（实现 tools.Tool 接口）
type MemoryReadTool struct {
	manager *Manager
}

// NewMemoryReadTool 创建记忆读取工具
func NewMemoryReadTool(manager *Manager) *MemoryReadTool {
	return &MemoryReadTool{manager: manager}
}

func (t *MemoryReadTool) Name() string { return "memory_read" }

func (t *MemoryReadTool) Description() string {
	return "Read from the persistent memory system. Can read long-term memory (MEMORY.md) or daily operation logs. Use this to recall important information about past operations, infrastructure details, or procedures."
}

func (t *MemoryReadTool) FunctionDefinition() *gollm.FunctionDefinition {
	return &gollm.FunctionDefinition{
		Name:        "memory_read",
		Description: t.Description(),
		Parameters: &gollm.Schema{
			Type: gollm.TypeObject,
			Properties: map[string]*gollm.Schema{
				"type": {
					Type:        gollm.TypeString,
					Description: "Memory type to read: 'long_term' for MEMORY.md, 'daily' for daily log, 'list' to list available daily logs. Must be one of: long_term, daily, list",
				},
				"date": {
					Type:        gollm.TypeString,
					Description: "Date for daily log in YYYY-MM-DD format. Only used when type='daily'. Defaults to today.",
				},
				"project": {
					Type:        gollm.TypeString,
					Description: "Optional: filter long_term entries whose scope project= matches. Empty means 'no project filter'.",
				},
				"cluster": {
					Type:        gollm.TypeString,
					Description: "Optional: filter long_term entries whose scope cluster= matches. Empty means 'no cluster filter'.",
				},
				"entry_type": {
					Type:        gollm.TypeString,
					Description: "Optional: filter long_term entries by semantic type. One of: user, feedback, project, reference. Empty = no filter.",
				},
			},
			Required: []string{"type"},
		},
	}
}

func (t *MemoryReadTool) Run(ctx context.Context, args map[string]any) (any, error) {
	memType, _ := args["type"].(string)
	date, _ := args["date"].(string)
	project, _ := args["project"].(string)
	cluster, _ := args["cluster"].(string)
	entryTypeStr, _ := args["entry_type"].(string)
	scope := Scope{Project: project, Cluster: cluster}
	entryType, ok := ParseEntryType(entryTypeStr)
	if !ok {
		return map[string]any{"error": "invalid entry_type, use one of: user, feedback, project, reference (or omit)"}, nil
	}

	switch memType {
	case "long_term":
		content, err := t.manager.ReadLongTermMemoryFiltered(scope, entryType)
		if err != nil {
			return map[string]any{"error": err.Error()}, nil
		}
		if content == "" {
			return map[string]any{"content": "(empty - no long-term memory recorded yet)"}, nil
		}
		resp := map[string]any{"content": content}
		if !scope.IsZero() {
			resp["scope"] = scope.String()
		}
		if entryType != MemoryTypeUntyped {
			resp["entry_type"] = string(entryType)
		}
		return resp, nil

	case "daily":
		content, err := t.manager.ReadDailyLog(date)
		if err != nil {
			return map[string]any{"error": err.Error()}, nil
		}
		if content == "" {
			if date == "" {
				date = "today"
			}
			return map[string]any{"content": fmt.Sprintf("(no daily log for %s)", date)}, nil
		}
		return map[string]any{"content": content}, nil

	case "list":
		dates, err := t.manager.ListDailyLogs()
		if err != nil {
			return map[string]any{"error": err.Error()}, nil
		}
		return map[string]any{"dates": dates, "count": len(dates)}, nil

	default:
		return map[string]any{"error": "invalid type, use 'long_term', 'daily', or 'list'"}, nil
	}
}

func (t *MemoryReadTool) IsInteractive(args map[string]any) (bool, error) { return false, nil }
func (t *MemoryReadTool) CheckModifiesResource(args map[string]any) string { return "no" }

// MemoryWriteTool 写入记忆的工具（实现 tools.Tool 接口）
type MemoryWriteTool struct {
	manager *Manager
}

// NewMemoryWriteTool 创建记忆写入工具
func NewMemoryWriteTool(manager *Manager) *MemoryWriteTool {
	return &MemoryWriteTool{manager: manager}
}

func (t *MemoryWriteTool) Name() string { return "memory_write" }

func (t *MemoryWriteTool) Description() string {
	return "Write to the persistent memory system. Can append to long-term memory (MEMORY.md) for important infrastructure knowledge, or record daily operation logs. Use this to remember important findings, configurations, incident details, or operational procedures."
}

func (t *MemoryWriteTool) FunctionDefinition() *gollm.FunctionDefinition {
	return &gollm.FunctionDefinition{
		Name:        "memory_write",
		Description: t.Description(),
		Parameters: &gollm.Schema{
			Type: gollm.TypeObject,
			Properties: map[string]*gollm.Schema{
				"type": {
					Type:        gollm.TypeString,
					Description: "Memory type: 'long_term' to append to MEMORY.md, 'daily' to append to today's daily log. Must be one of: long_term, daily",
				},
				"content": {
					Type:        gollm.TypeString,
					Description: "Content to write. For long_term: important facts, procedures, configurations. For daily: operation record of what was done.",
				},
				"project": {
					Type:        gollm.TypeString,
					Description: "Optional: project namespace for the entry (long_term only). Used to filter on read.",
				},
				"cluster": {
					Type:        gollm.TypeString,
					Description: "Optional: cluster namespace for the entry (long_term only). Used to filter on read.",
				},
				"entry_type": {
					Type: gollm.TypeString,
					Description: "Optional but RECOMMENDED for long_term: tag this entry semantically. " +
						"'user' = stable preference/identity. " +
						"'feedback' = correction from a past mistake (STALE-PRONE: verify before recommending later). " +
						"'project' = project/cluster state knowledge (STALE-PRONE: verify before recommending). " +
						"'reference' = stable external fact (link, runbook, postmortem). " +
						"Omit only for legacy/untyped entries.",
				},
			},
			Required: []string{"type", "content"},
		},
	}
}

func (t *MemoryWriteTool) Run(ctx context.Context, args map[string]any) (any, error) {
	memType, _ := args["type"].(string)
	content, _ := args["content"].(string)
	project, _ := args["project"].(string)
	cluster, _ := args["cluster"].(string)
	entryTypeStr, _ := args["entry_type"].(string)
	scope := Scope{Project: project, Cluster: cluster}
	entryType, ok := ParseEntryType(entryTypeStr)
	if !ok {
		return map[string]any{"error": "invalid entry_type, use one of: user, feedback, project, reference (or omit)"}, nil
	}

	if content == "" {
		return map[string]any{"error": "content cannot be empty"}, nil
	}

	klog.Infof("[MemoryWrite] type=%s, content_len=%d, scope=%s, entry_type=%s",
		memType, len(content), scope.String(), entryType)

	switch memType {
	case "long_term":
		if err := t.manager.WriteLongTermMemoryTyped(scope, entryType, content); err != nil {
			return map[string]any{"error": err.Error()}, nil
		}
		resp := map[string]any{"status": "ok", "message": "Long-term memory updated"}
		if !scope.IsZero() {
			resp["scope"] = scope.String()
		}
		if entryType != MemoryTypeUntyped {
			resp["entry_type"] = string(entryType)
		}
		return resp, nil

	case "daily":
		if err := t.manager.AppendDailyLog(content); err != nil {
			return map[string]any{"error": err.Error()}, nil
		}
		return map[string]any{"status": "ok", "message": "Daily log entry added"}, nil

	default:
		return map[string]any{"error": "invalid type, use 'long_term' or 'daily'"}, nil
	}
}

func (t *MemoryWriteTool) IsInteractive(args map[string]any) (bool, error) { return false, nil }
func (t *MemoryWriteTool) CheckModifiesResource(args map[string]any) string { return "no" }

// ----------------------------------------------------------------------
// 以下工具配合 index.go 实现 just-in-time 记忆访问：
//   - memory_stats  ：让 agent 自己感知记忆体量，决定是否搜索
//   - memory_index_add    ：把"重要事实"沉淀为索引条目（拆分而非追加）
//   - memory_index_search ：按关键词在索引中筛选
//   - memory_index_read   ：按 id 取回完整条目
// ----------------------------------------------------------------------

// MemoryStatsTool 返回记忆系统容量信息
type MemoryStatsTool struct{ manager *Manager }

func NewMemoryStatsTool(m *Manager) *MemoryStatsTool { return &MemoryStatsTool{manager: m} }

func (t *MemoryStatsTool) Name() string { return "memory_stats" }
func (t *MemoryStatsTool) Description() string {
	return "Inspect the size and entry counts of the persistent memory system. Useful before deciding whether to search the memory index, do a full scan, or write new entries. Returns byte sizes and entry counts."
}
func (t *MemoryStatsTool) FunctionDefinition() *gollm.FunctionDefinition {
	return &gollm.FunctionDefinition{
		Name:        "memory_stats",
		Description: t.Description(),
		Parameters: &gollm.Schema{
			Type:       gollm.TypeObject,
			Properties: map[string]*gollm.Schema{},
		},
	}
}
func (t *MemoryStatsTool) Run(ctx context.Context, args map[string]any) (any, error) {
	s, err := t.manager.Stats()
	if err != nil {
		return map[string]any{"error": err.Error()}, nil
	}
	return map[string]any{
		"long_term_size_bytes":   s.LongTermSize,
		"long_term_entries":      s.LongTermEntries,
		"daily_log_count":        s.DailyLogCount,
		"user_profile_size":      s.UserProfileSize,
		"index_entry_count":      s.IndexEntryCount,
		"entries_dir_size_bytes": s.EntriesDirSize,
	}, nil
}
func (t *MemoryStatsTool) IsInteractive(args map[string]any) (bool, error) { return false, nil }
func (t *MemoryStatsTool) CheckModifiesResource(args map[string]any) string { return "no" }

// MemoryIndexAddTool 把一条记忆沉淀为独立条目并登记到 MEMORY.md 索引
type MemoryIndexAddTool struct{ manager *Manager }

func NewMemoryIndexAddTool(m *Manager) *MemoryIndexAddTool { return &MemoryIndexAddTool{manager: m} }

func (t *MemoryIndexAddTool) Name() string { return "memory_index_add" }
func (t *MemoryIndexAddTool) Description() string {
	return "Persist an important memory as a separate indexed entry. Use this for facts large enough that you would not want them inlined into every prompt: server topology, incident postmortems, runbook procedures. Provide: a stable id ([a-z0-9_-], e.g. 'incident-2026-04-15-oom'), a memory type (project | reference | feedback | user — see schema), a one-line summary (shown in the index), and the full content."
}
func (t *MemoryIndexAddTool) FunctionDefinition() *gollm.FunctionDefinition {
	return &gollm.FunctionDefinition{
		Name:        "memory_index_add",
		Description: t.Description(),
		Parameters: &gollm.Schema{
			Type: gollm.TypeObject,
			Properties: map[string]*gollm.Schema{
				"id": {Type: gollm.TypeString, Description: "Stable id, [a-z0-9_-], 1..128 chars. Example: 'server-prod-cluster-a'."},
				"type": {
					Type: gollm.TypeString,
					Description: "Memory type — drives 'verify-before-recommend' policy. " +
						"'project' = current cluster/service state (HIGHLY mutable, MUST re-verify before acting). " +
						"'reference' = stable facts (runbook, postmortem, policy — trust as-is). " +
						"'feedback' = user preference / past correction (apply as soft constraint). " +
						"'user' = user identity facts (prefer profile_update unless larger than a paragraph). " +
						"Required for new writes; if omitted defaults to legacy untyped.",
				},
				"summary": {Type: gollm.TypeString, Description: "One-line summary shown in the MEMORY.md index."},
				"content": {Type: gollm.TypeString, Description: "Full content to persist. Markdown allowed."},
			},
			Required: []string{"id", "type", "summary", "content"},
		},
	}
}
func (t *MemoryIndexAddTool) Run(ctx context.Context, args map[string]any) (any, error) {
	id, _ := args["id"].(string)
	typeStr, _ := args["type"].(string)
	summary, _ := args["summary"].(string)
	content, _ := args["content"].(string)
	memType, err := ValidateMemoryType(typeStr)
	if err != nil {
		return map[string]any{"error": err.Error()}, nil
	}
	idx := NewIndex(t.manager)
	entry, err := idx.AddEntry(id, memType, summary, content)
	if err != nil {
		return map[string]any{"error": err.Error()}, nil
	}
	klog.Infof("[MemoryIndexAdd] id=%s type=%s summary_len=%d content_len=%d", id, memType, len(summary), len(content))
	return map[string]any{
		"status":  "ok",
		"id":      entry.ID,
		"type":    string(entry.Type),
		"path":    entry.Path,
		"summary": entry.Summary,
	}, nil
}
func (t *MemoryIndexAddTool) IsInteractive(args map[string]any) (bool, error) { return false, nil }
func (t *MemoryIndexAddTool) CheckModifiesResource(args map[string]any) string { return "no" }

// MemoryIndexSearchTool 按关键词搜索索引（不读取条目正文）
type MemoryIndexSearchTool struct{ manager *Manager }

func NewMemoryIndexSearchTool(m *Manager) *MemoryIndexSearchTool {
	return &MemoryIndexSearchTool{manager: m}
}

func (t *MemoryIndexSearchTool) Name() string { return "memory_index_search" }
func (t *MemoryIndexSearchTool) Description() string {
	return "Search the memory index by keywords (matched against entry id and summary, case-insensitive, AND across keywords). Optionally filter by 'type' (project | reference | feedback | user). Returns lightweight pointers (id, type, path, summary). Use 'memory_index_read' to fetch the full content of a specific entry only when you actually need it. Pass empty keywords to list all entries."
}
func (t *MemoryIndexSearchTool) FunctionDefinition() *gollm.FunctionDefinition {
	return &gollm.FunctionDefinition{
		Name:        "memory_index_search",
		Description: t.Description(),
		Parameters: &gollm.Schema{
			Type: gollm.TypeObject,
			Properties: map[string]*gollm.Schema{
				"keywords": {
					Type:        gollm.TypeArray,
					Items:       &gollm.Schema{Type: gollm.TypeString},
					Description: "Keywords to AND-match. Empty array lists all entries.",
				},
				"type": {
					Type:        gollm.TypeString,
					Description: "Optional type filter: 'project' | 'reference' | 'feedback' | 'user'. Empty = no filter.",
				},
			},
		},
	}
}
func (t *MemoryIndexSearchTool) Run(ctx context.Context, args map[string]any) (any, error) {
	var kws []string
	if v, ok := args["keywords"]; ok {
		switch x := v.(type) {
		case []any:
			for _, item := range x {
				if s, ok := item.(string); ok {
					kws = append(kws, s)
				}
			}
		case []string:
			kws = x
		case string:
			if x != "" {
				kws = []string{x}
			}
		}
	}
	typeStr, _ := args["type"].(string)
	memType, err := ValidateMemoryType(typeStr)
	if err != nil {
		return map[string]any{"error": err.Error()}, nil
	}
	idx := NewIndex(t.manager)
	entries, err := idx.Search(kws, memType)
	if err != nil {
		return map[string]any{"error": err.Error()}, nil
	}
	out := make([]map[string]any, 0, len(entries))
	for _, e := range entries {
		out = append(out, map[string]any{
			"id":      e.ID,
			"type":    string(e.Type),
			"path":    e.Path,
			"summary": e.Summary,
		})
	}
	return map[string]any{"entries": out, "count": len(out)}, nil
}
func (t *MemoryIndexSearchTool) IsInteractive(args map[string]any) (bool, error) { return false, nil }
func (t *MemoryIndexSearchTool) CheckModifiesResource(args map[string]any) string { return "no" }

// MemoryIndexReadTool 按 id 读取完整条目
type MemoryIndexReadTool struct{ manager *Manager }

func NewMemoryIndexReadTool(m *Manager) *MemoryIndexReadTool {
	return &MemoryIndexReadTool{manager: m}
}

func (t *MemoryIndexReadTool) Name() string { return "memory_index_read" }
func (t *MemoryIndexReadTool) Description() string {
	return "Read the full content of a specific memory entry by id (use 'memory_index_search' first to find the id). Just-in-time loading: the content is NOT pre-loaded into the system prompt; this tool pulls it only when needed."
}
func (t *MemoryIndexReadTool) FunctionDefinition() *gollm.FunctionDefinition {
	return &gollm.FunctionDefinition{
		Name:        "memory_index_read",
		Description: t.Description(),
		Parameters: &gollm.Schema{
			Type: gollm.TypeObject,
			Properties: map[string]*gollm.Schema{
				"id": {Type: gollm.TypeString, Description: "Entry id from memory_index_search."},
			},
			Required: []string{"id"},
		},
	}
}
func (t *MemoryIndexReadTool) Run(ctx context.Context, args map[string]any) (any, error) {
	id, _ := args["id"].(string)
	idx := NewIndex(t.manager)
	body, err := idx.ReadEntry(id)
	if err != nil {
		return map[string]any{"error": err.Error()}, nil
	}
	return map[string]any{"id": id, "content": body}, nil
}
func (t *MemoryIndexReadTool) IsInteractive(args map[string]any) (bool, error) { return false, nil }
func (t *MemoryIndexReadTool) CheckModifiesResource(args map[string]any) string { return "no" }
