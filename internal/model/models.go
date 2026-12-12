package model

import "context"

type Project struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
}

type ApiKey struct {
	IsAdmin   bool   `json:"-"`
	ID        int64  `json:"id"`
	Label     string `json:"label"`
	UserID    int64  `json:"user_id"`
	UserName  string `json:"user_name"`
	CreatedAt string `json:"created_at"`
}

type Task struct {
	CreateKey   *string    `json:"create_key,omitempty"` // Input only, scoped to the original project.
	ID          string     `json:"id"`
	ProjectID   string     `json:"project_id"`
	Title       string     `json:"title"`
	Description string     `json:"description,omitempty"`
	Status      TaskStatus `json:"status"`
	Tags        []string   `json:"tags,omitempty"`
	Owner       string     `json:"owner,omitempty"`
	Version     int64      `json:"version"`
	CreatedAt   string     `json:"created_at"`
	UpdatedAt   string     `json:"updated_at"`
}

// TaskPatch requires the version read by the caller. Nil fields stay unchanged.
// ID, Owner, CreatedAt, and UpdatedAt are accepted so clients can send back a task
// they read, but they are ignored.
type TaskPatch struct {
	ID          *string     `json:"id,omitempty"`
	Owner       *string     `json:"owner,omitempty"`
	ProjectID   *string     `json:"project_id,omitempty"`
	Title       *string     `json:"title,omitempty"`
	Description *string     `json:"description,omitempty"`
	Status      *TaskStatus `json:"status,omitempty"`
	Tags        *[]string   `json:"tags,omitempty"`
	Version     int64       `json:"version"`
	CreatedAt   *string     `json:"created_at,omitempty"`
	UpdatedAt   *string     `json:"updated_at,omitempty"`
}

// TaskEvent records one write to a task: who made it, when, and which fields
// changed from what to what.
type TaskEvent struct {
	ID        int64                  `json:"id"`
	TaskID    string                 `json:"task_id"`
	Version   int64                  `json:"version"`
	Action    string                 `json:"action"`
	ActorID   *int64                 `json:"actor_id,omitempty"`
	ActorName string                 `json:"actor_name,omitempty"`
	Changes   map[string]FieldChange `json:"changes,omitempty"`
	CreatedAt string                 `json:"created_at"`
}

type FieldChange struct {
	From any `json:"from"`
	To   any `json:"to"`
}

const (
	EventCreated     = "created"
	EventUpdated     = "updated"
	EventMoved       = "moved"
	EventDeleted     = "deleted"
	EventClaimed     = "claimed"
	EventTransferred = "transferred"
	EventEvidence    = "evidence"
	EventDecision    = "decision"
)

type TaskStatus string

const (
	StatusBacklog    TaskStatus = "backlog"
	StatusTodo       TaskStatus = "todo"
	StatusInProgress TaskStatus = "in-progress"
	StatusReview     TaskStatus = "review"
	StatusDone       TaskStatus = "done"
	StatusClosed     TaskStatus = "closed"
)

type TaskFilter struct {
	Query     string
	ProjectID *string
	Status    *TaskStatus
	Limit     int
	Offset    int
}

type User struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Active    bool   `json:"active"`
	IsAdmin   bool   `json:"is_admin"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

func (s TaskStatus) String() string {
	return string(s)
}

func ValidStatus(s string) bool {
	switch TaskStatus(s) {
	case StatusBacklog, StatusTodo, StatusInProgress, StatusReview, StatusDone, StatusClosed:
		return true
	default:
		return false
	}
}

// Actor is the user making a request. The auth middleware puts it in the
// request context so writes can record who made them.
type Actor struct {
	ID      int64
	Name    string
	IsAdmin bool
}

type actorCtxKey struct{}

func WithActor(ctx context.Context, a Actor) context.Context {
	return context.WithValue(ctx, actorCtxKey{}, a)
}

func ActorFrom(ctx context.Context) (Actor, bool) {
	a, ok := ctx.Value(actorCtxKey{}).(Actor)
	return a, ok
}
