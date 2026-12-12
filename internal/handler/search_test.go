package handler

import (
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/nulad/taskagent/internal/model"
)

// PPN-01: two writers triage synthetic recording and chat excerpts.
func TestSearchTriage(t *testing.T) {
	admin := newE2EServer(t)
	reader, _ := admin.account(t, "reader")
	runner, _ := admin.account(t, "runner")
	orb, _ := admin.account(t, "orb")
	var pilot, other model.Project
	admin.doJSONRequest(t, "POST", "/projects", model.Project{Name: "pilot"}, 201, &pilot)
	admin.doJSONRequest(t, "POST", "/projects", model.Project{Name: "other"}, 201, &other)
	admin.doJSONRequest(t, "PUT", "/projects/"+pilot.ID+"/permissions", map[string]string{"user_name": "reader", "role": "read"}, 204, nil)
	for _, name := range []string{"runner", "orb"} {
		admin.doJSONRequest(t, "PUT", "/projects/"+pilot.ID+"/permissions", map[string]string{"user_name": name, "role": "write"}, 204, nil)
	}
	create := func(project, title, desc string, status model.TaskStatus) string {
		t.Helper()
		var task model.Task
		admin.doJSONRequest(t, "POST", "/tasks", model.Task{ProjectID: project, Title: title, Description: desc, Status: status}, 201, &task)
		return task.ID
	}
	detail := create(pilot.ID, "PDF preview", "Detail view; see PAJ-276 for editing", model.StatusClosed)
	edit := create(pilot.ID, "PDF editor", `Show "draft" in UI`, model.StatusTodo)
	hidden := create(other.ID, "PDF editor", "private", model.StatusTodo)
	link := func(id, key, source string, status int) {
		t.Helper()
		record := model.Record{Kind: "linear", Key: key, Source: source, Text: "Original issue"}
		admin.doJSONRequest(t, "PUT", "/tasks/"+id+"/handoff", model.HandoffChange{Version: 1, Record: &record}, status, nil)
	}
	const issue = "https://linear.app/demo/issue/PAJ-276/old-title"
	link(edit, "PAJ-276", issue, 200)
	link(hidden, "PAJ-276", issue, 200)
	link(detail, "PAJ-276", issue, 409)
	link(detail, "PAJ-27", issue, 400)
	link(detail, "PAJ-27", "https://linear.app/demo/issue/PAJ-27", 200)
	recording := model.Record{Key: "demo:40:55", Kind: "source", Text: "Render before saving", Source: "meeting:demo", Date: "2026-12-08", Locator: "40:55–41:45", Format: "transcript"}
	chat := model.Record{Key: "chat:42:58", Kind: "source", Text: "Show PDF while editing", Source: "chat:demo", Date: "2026-12-08", Locator: "42:58", Format: "original"}
	for _, user := range []*e2eHarness{runner, orb} {
		var candidates []model.Task
		user.doJSONRequest(t, "GET", "/tasks?query=PDF", nil, 200, &candidates)
		if len(candidates) != 2 || !slices.ContainsFunc(candidates, func(task model.Task) bool {
			return task.ID == detail && task.Status == model.StatusClosed
		}) {
			t.Fatal("expected closed preview alongside editor", candidates)
		}
		var matches []model.Task
		user.doJSONRequest(t, "GET", "/tasks?query="+url.QueryEscape(issue), nil, 200, &matches)
		if len(matches) != 1 || matches[0].ID != edit || matches[0].Status != model.StatusTodo {
			t.Fatal("expected only the open editor", matches)
		}
		path := "/tasks/" + matches[0].ID + "/handoff"
		user.doJSONRequest(t, "PUT", path, model.HandoffChange{Version: 2, Record: &recording}, 200, nil)
		user.doJSONRequest(t, "PUT", path, model.HandoffChange{Version: 3, Record: &chat}, 200, nil)
	}
	var handoff model.Handoff
	reader.doJSONRequest(t, "GET", "/tasks/"+edit+"/handoff", nil, 200, &handoff)
	if handoff.Task.Version != 4 || len(handoff.Records) != 3 || !slices.Equal(handoff.Records[1:], []model.Record{recording, chat}) {
		t.Fatal("retry changed the source inventory", handoff)
	}
	check := func(query, filters string, want ...string) {
		t.Helper()
		var matches []model.Task
		reader.doJSONRequest(t, "GET", "/tasks?query="+url.QueryEscape(query)+filters, nil, 200, &matches)
		var ids []string
		for _, task := range matches {
			ids = append(ids, task.ID)
		}
		slices.Sort(ids)
		slices.Sort(want)
		if !slices.Equal(ids, want) {
			t.Fatalf("%q%s: got %v, want %v", query, filters, ids, want)
		}
	}
	check("paj-276", "", edit)
	check("PAJ-27", "", detail)
	check("PAJ-2", "")
	check("https://linear.app/demo/issue/paj-276/new-title?x=y#comment", "", edit)
	check("https://linear.app/different/issue/PAJ-276", "")
	check("pdf", "", detail, edit)
	check("PDF", "&status=closed&limit=1", detail)
	check("pdf", "&project_id="+other.ID)
	check("preview detail", "&offset=1")
	check(`"draft" UI saving PDF`, "", edit)
	check("40:55 meeting:demo 42:58 chat:demo", "", edit)
	check("", "", detail, edit)
	check("before preview", "")
	check("editor OR preview", "")
	reader.doJSONRequest(t, "GET", "/tasks?query="+strings.Repeat("x", 2049), nil, 400, nil)
	admin.doJSONRequest(t, "PUT", "/tasks/"+edit, map[string]any{"title": "New name", "description": "Revised", "version": 4}, 200, nil)
	check("draft", "")
	check("revised saving", "", edit)
	admin.doJSONRequest(t, "PUT", "/tasks/"+hidden, map[string]any{"project_id": pilot.ID, "version": 2}, 200, nil)
	check("PAJ-276", "", edit)
	admin.doJSONRequest(t, "DELETE", "/tasks/"+edit+"?version=5", nil, 204, nil)
	check("PAJ-276", "")
	check("saving", "")
}
