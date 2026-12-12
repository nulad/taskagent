package handler

import (
	"context"
	"errors"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/nulad/taskagent/internal/model"
	"github.com/nulad/taskagent/internal/service"
	"github.com/nulad/taskagent/internal/store"
)

type taskRef struct {
	ID string `json:"id"`
}
type handoffInput struct {
	taskRef
	model.HandoffChange
}
type taskRevision struct {
	ID      string `json:"id"`
	Version int64  `json:"version" jsonschema:"Current version from get_task"`
}
type searchInput struct {
	Query     string            `json:"query,omitempty"`
	ProjectID *string           `json:"project_id,omitempty"`
	Status    *model.TaskStatus `json:"status,omitempty"`
	Limit     int               `json:"limit,omitempty" jsonschema:"Page size from 1 to 100 (default 50)"`
	Offset    int               `json:"offset,omitempty"`
}
type createInput struct {
	CreateKey   *string  `json:"create_key,omitempty"`
	ProjectID   string   `json:"project_id"`
	Title       string   `json:"title"`
	Description string   `json:"description,omitempty"`
	Tags        []string `json:"tags,omitempty"`
}
type transferInput struct {
	taskRevision
	Owner string `json:"owner"`
}
type editInput struct {
	taskRevision
	Title       *string           `json:"title,omitempty"`
	Description *string           `json:"description,omitempty"`
	Status      *model.TaskStatus `json:"status,omitempty" jsonschema:"backlog, todo, in-progress, review, done or closed"`
	Tags        *[]string         `json:"tags,omitempty"`
}
type noteInput struct {
	taskRevision
	Kind   string `json:"kind" jsonschema:"evidence or decision"`
	Text   string `json:"text"`
	Source string `json:"source" jsonschema:"Reference to the evidence or original decision message"`
}
type projectList struct {
	Projects []model.Project `json:"projects"`
}
type taskList struct {
	Tasks []model.Task `json:"tasks"`
}
type eventList struct {
	Events []model.TaskEvent `json:"events"`
}

func NewMCPHandler(projects *service.ProjectService, tasks *service.TaskService, deploymentHost string) http.Handler {
	server := mcp.NewServer(&mcp.Implementation{Name: "taskagent", Version: "1"}, nil)
	addTool(server, "list_projects", "List accessible projects and their IDs.", func(ctx context.Context, _ struct{}) (projectList, error) {
		rows, err := projects.ListProjects(ctx)
		if rows == nil {
			rows = []model.Project{}
		}
		return projectList{rows}, err
	})
	addTool(server, "search_tasks", "Look up a linked PAJ number or Linear issue URL, or find all query terms across title, description, notes and handoff records. Exact references exclude mentions. Includes closed tasks unless filtered by status. Omit query to list newest first.", func(ctx context.Context, in searchInput) (taskList, error) {
		if in.Limit == 0 {
			in.Limit = 50
		}
		if in.Limit < 1 || in.Limit > 100 || in.Offset < 0 || (in.Status != nil && !model.ValidStatus(string(*in.Status))) {
			return taskList{}, store.ErrInvalidInput
		}
		rows, err := tasks.ListTasks(ctx, model.TaskFilter{Query: in.Query, ProjectID: in.ProjectID, Status: in.Status, Limit: in.Limit, Offset: in.Offset})
		return taskList{rows}, err
	})
	addTool(server, "get_task", "Read one task by ID, including its current version and owner if claimed.", func(ctx context.Context, in taskRef) (model.Task, error) { return tasks.GetTask(ctx, in.ID) })
	addTool(server, "task_history", "Read visible task changes, evidence and decisions in chronological order.", func(ctx context.Context, in taskRef) (eventList, error) {
		rows, err := tasks.ListTaskEvents(ctx, in.ID)
		return eventList{rows}, err
	})
	addTool(server, "create_task", "Create a backlog task. For feedback, use a stable project-wide create_key such as meeting:42:01:22. Identical retries return the current task. Give intentional splits distinct suffixes. Without a key each call creates another task.", func(ctx context.Context, in createInput) (model.Task, error) {
		task := model.Task{CreateKey: in.CreateKey, ProjectID: in.ProjectID, Title: in.Title, Description: in.Description, Tags: in.Tags}
		if v := validateTaskCreate(&task); v.hasErrors() {
			return model.Task{}, v
		}
		err := tasks.CreateTask(ctx, &task)
		return task, err
	})
	addTool(server, "claim_task", "Claim an unowned task as the authenticated user. This does not change status or prevent other writers from editing.", func(ctx context.Context, in taskRevision) (model.Task, error) {
		return tasks.ClaimTask(ctx, in.ID, in.Version)
	})
	addTool(server, "transfer_task", "Transfer a claim to another writer by username. Only the current owner or a project admin can transfer it. Use claim_task for unowned tasks.", func(ctx context.Context, in transferInput) (model.Task, error) {
		return tasks.TransferTask(ctx, in.ID, in.Version, in.Owner)
	})
	addTool(server, "update_task", "Edit only the supplied fields. Status changes follow the task workflow. Send an empty tags array to clear tags.", func(ctx context.Context, in editInput) (model.Task, error) {
		patch := model.TaskPatch{Version: in.Version, Title: in.Title, Description: in.Description, Tags: in.Tags, Status: in.Status}
		if v := validateTaskUpdate(&patch); v.hasErrors() {
			return model.Task{}, v
		}
		return tasks.UpdateTask(ctx, in.ID, patch)
	})
	addTool(server, "get_handoff", "Read the task, current plan, tasks it blocks and chronological records. Check approval target and proof candidate, stage and scenario separately. Missing proof is unknown, even on a done task.", func(ctx context.Context, in taskRef) (model.Handoff, error) { return tasks.GetHandoff(ctx, in.ID) })
	addTool(server, "update_handoff", "Use task.version from get_handoff. Supply either the full replacement plan (pair blocker with follow_up_by) or one record. Sources need date, locator and format. Decisions need by. Approvals need by, stage, target, result and a candidate for release. Proof needs stage, candidate, scenario and result. Use linear only for the task's own issue: uppercase PAJ number as key and matching Linear URL as source. Exact record retries are safe. Returns the task.", func(ctx context.Context, in handoffInput) (model.Task, error) {
		return tasks.UpdateHandoff(ctx, in.ID, in.HandoffChange)
	})
	addTool(server, "record_note", "Append a free-form note to task_history only. Use update_handoff for deduplicated sources, decisions, approvals and proof. Each successful note adds a new entry.", func(ctx context.Context, in noteInput) (model.Task, error) {
		return tasks.AddNote(ctx, in.ID, in.Version, in.Kind, in.Text, in.Source)
	})
	// The Box router connects over loopback but preserves the deployment Host.
	// On a Box require that exact host instead of the SDK's localhost-only rule.
	transport := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{
		Stateless: true, JSONResponse: true, MaxRequestBodyBytes: 1 << 20,
		DisableLocalhostProtection: deploymentHost != "",
	})
	if deploymentHost == "" {
		return transport
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != deploymentHost {
			writeError(w, http.StatusForbidden, "unexpected deployment host")
			return
		}
		transport.ServeHTTP(w, r)
	})
}

func addTool[In, Out any](server *mcp.Server, name, description string, call func(context.Context, In) (Out, error)) {
	mcp.AddTool(server, &mcp.Tool{Name: name, Description: description}, func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		out, err := call(ctx, in)
		var transition *service.InvalidTransitionError
		var validation *validationErrors
		switch {
		case err == nil, errors.As(err, &transition), errors.As(err, &validation):
		case errors.Is(err, store.ErrCreateKey), errors.Is(err, service.ErrOwnerRequired), errors.Is(err, service.ErrVersionRequired):
		case errors.Is(err, store.ErrConflict):
			err = errors.New("version conflict: use get_task and review the latest changes before retrying")
		case errors.Is(err, store.ErrNotFound):
			err = store.ErrNotFound
		case errors.Is(err, store.ErrPermissionDenied):
			err = store.ErrPermissionDenied
		case errors.Is(err, store.ErrInvalidInput):
			err = store.ErrInvalidInput
		case errors.Is(err, service.ErrClaimed):
			err = service.ErrClaimed
		case errors.Is(err, service.ErrRecordKey):
			err = service.ErrRecordKey
		case errors.Is(err, store.ErrLinearIdentity):
			err = store.ErrLinearIdentity
		case errors.Is(err, store.ErrImportProtected):
			err = store.ErrImportProtected
		default:
			err = errors.New("taskagent request failed")
		}
		return nil, out, err
	})
}
