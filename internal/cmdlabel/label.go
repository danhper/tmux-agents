package cmdlabel

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/baum-ai/agentcmd"
	"github.com/baum-ai/agentcmd/model"
	nativestd "github.com/baum-ai/agentcmd/native/standard"
	rulesstd "github.com/baum-ai/agentcmd/rules/standard"
)

var (
	engineOnce sync.Once
	engineInst *agentcmd.Engine
)

func getEngine() *agentcmd.Engine {
	engineOnce.Do(func() {
		e, err := agentcmd.New(agentcmd.Config{
			Rules:  rulesstd.Rules(),
			Native: nativestd.Bindings(),
		})
		if err == nil {
			engineInst = e
		}
	})
	return engineInst
}

// Result captures the extracted display label, optional agentcmd enrichment, and task metadata.
type Result struct {
	Label       string
	Summary     string
	Tags        []string
	TaskID      string
	TaskSubject string
	TaskStatus  string
	BgCmd       string
}

// Extract derives a concise display label, optional shell tags via agentcmd, and task/bg metadata.
func Extract(toolName string, input map[string]any, response any, cwd string) Result {
	res := Result{}

	switch toolName {
	case "Read", "Edit", "Write":
		res.Label = basename(strField(input, "file_path"))
	case "NotebookEdit":
		res.Label = basename(strField(input, "notebook_path"))
	case "Bash", "PowerShell", "Monitor":
		cmd := strField(input, "command")
		res.Label = compactSingleLine(cmd)
		if boolField(input, "run_in_background") || boolField(input, "runInBackground") {
			res.BgCmd = res.Label
		}
		res.Tags, res.Summary = AnalyzeShell(cmd, cwd)
	case "PushNotification":
		res.Label = compactSingleLine(strField(input, "message"))
	case "Glob", "Grep":
		res.Label = strField(input, "pattern")
	case "WebFetch":
		u := strField(input, "url")
		u = strings.TrimPrefix(u, "https://")
		u = strings.TrimPrefix(u, "http://")
		res.Label = u
	case "WebSearch", "ToolSearch":
		res.Label = strField(input, "query")
	case "Skill":
		res.Label = strField(input, "skill")
	case "SendMessage":
		res.Label = strField(input, "to")
	case "TeamCreate":
		res.Label = strField(input, "team_name")
	case "Lsp":
		res.Label = strField(input, "operation")
	case "CronCreate":
		res.Label = strField(input, "cron")
	case "CronDelete":
		res.Label = strField(input, "id")
	case "EnterWorktree", "ExitWorktree":
		res.Label = strField(input, "name")
	case "Agent":
		res.Label = extractAgentLabel(input, response)
	case "TaskCreate":
		res.TaskID, res.TaskSubject, res.TaskStatus = extractTaskCreate(input, response)
		if res.TaskID != "" && res.TaskSubject != "" {
			res.Label = "#" + res.TaskID + " " + res.TaskSubject
		} else if res.TaskSubject != "" {
			res.Label = res.TaskSubject
		} else {
			res.Label = res.TaskID
		}
	case "TaskUpdate":
		res.TaskID, res.TaskSubject, res.TaskStatus = extractTaskUpdate(input)
		parts := []string{}
		if res.TaskID != "" {
			parts = append(parts, "#"+res.TaskID)
		}
		if res.TaskStatus != "" {
			parts = append(parts, res.TaskStatus)
		}
		if res.TaskSubject != "" {
			parts = append(parts, res.TaskSubject)
		}
		res.Label = strings.Join(parts, " ")
	case "TaskGet", "TaskStop", "TaskOutput":
		id := strField(input, "taskId")
		if id == "" {
			id = strField(input, "task_id")
		}
		if id != "" {
			res.Label = "#" + id
		}
	case "AskUserQuestion":
		res.Label = extractAskQuestion(input)
	default:
		if strings.HasPrefix(toolName, "mcp__") {
			for _, k := range []string{"query", "id", "path", "url", "title", "name"} {
				if v := strField(input, k); v != "" {
					res.Label = compactSingleLine(v)
					break
				}
			}
		}
	}
	return res
}

// AnalyzeShell runs agentcmd's pure-Go shell analyzer to extract compact semantic tags
// (rm, write, git, net, pkg) and an optional short summary for complex shell invocations.
func AnalyzeShell(command, cwd string) (tags []string, summary string) {
	command = strings.TrimSpace(command)
	if command == "" {
		return nil, ""
	}
	eng := getEngine()
	if eng == nil {
		return nil, ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()

	execCtx := model.ExecutionContext{
		Shell:     model.KnownFact("bash", "reported"),
		Namespace: model.Namespace{Kind: model.NamespaceHost},
	}
	if cwd != "" {
		execCtx.WorkingDir = model.KnownFact(cwd, "reported")
	}

	analysis, err := eng.AnalyzeShell(ctx, []byte(command), execCtx)
	if err != nil {
		return nil, ""
	}

	tagSet := map[string]bool{}
	var gitOps []string
	for _, act := range analysis.Actions {
		switch act.Kind.Family() {
		case "filesystem":
			switch string(act.Kind) {
			case "filesystem.delete":
				tagSet["rm"] = true
			case "filesystem.write", "filesystem.create", "filesystem.modify", "filesystem.move", "filesystem.copy":
				tagSet["write"] = true
			}
		case "git":
			tagSet["git"] = true
			if act.Git != nil && act.Git.Subcommand != "" {
				gitOps = append(gitOps, "git "+act.Git.Subcommand)
			}
		case "network":
			tagSet["net"] = true
		case "package":
			tagSet["pkg"] = true
		}
	}

	order := []string{"rm", "net", "pkg", "git", "write"}
	for _, k := range order {
		if tagSet[k] {
			tags = append(tags, k)
		}
	}
	slices.Sort(gitOps)
	gitOps = slices.Compact(gitOps)
	if len(gitOps) > 0 && len(command) > 48 {
		summary = strings.Join(gitOps, ", ")
	}
	return tags, summary
}

func strField(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	s, _ := m[key].(string)
	return strings.TrimSpace(s)
}

func boolField(m map[string]any, key string) bool {
	if m == nil {
		return false
	}
	b, _ := m[key].(bool)
	return b
}

func basename(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	return filepath.Base(p)
}

func compactSingleLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func extractAgentLabel(input map[string]any, response any) string {
	if m, ok := response.(map[string]any); ok {
		if arr, ok := m["content"].([]any); ok {
			for _, item := range arr {
				if blk, ok := item.(map[string]any); ok && blk["type"] == "text" {
					if text := compactSingleLine(strField(blk, "text")); text != "" {
						return text
					}
				}
			}
		}
	}
	return compactSingleLine(strField(input, "description"))
}

func extractTaskCreate(input map[string]any, response any) (id, subject, status string) {
	subject = strField(input, "subject")
	status = strField(input, "status")
	if status == "" {
		status = "pending"
	}
	if m, ok := response.(map[string]any); ok {
		if taskObj, ok := m["task"].(map[string]any); ok {
			id = strField(taskObj, "id")
		}
		if id == "" {
			id = strField(m, "id")
		}
	}
	if id == "" {
		id = strField(input, "id")
	}
	return id, subject, status
}

func extractTaskUpdate(input map[string]any) (id, subject, status string) {
	id = strField(input, "taskId")
	if id == "" {
		id = strField(input, "task_id")
	}
	subject = strField(input, "subject")
	status = strField(input, "status")
	return id, subject, status
}

func extractAskQuestion(input map[string]any) string {
	if qs, ok := input["questions"].([]any); ok && len(qs) > 0 {
		if first, ok := qs[0].(map[string]any); ok {
			if q := strField(first, "question"); q != "" {
				return compactSingleLine(q)
			}
		}
	}
	return compactSingleLine(strField(input, "question"))
}
