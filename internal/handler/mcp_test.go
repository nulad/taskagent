package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/nulad/taskagent/internal/model"
)

type keyTransport struct{ h *e2eHarness }

func (k keyTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set("X-API-Key", k.h.apiKey)
	return k.h.client.Transport.RoundTrip(req)
}

func (h *e2eHarness) connectMCP(t *testing.T) *mcp.ClientSession {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: h.server.URL + "/mcp", HTTPClient: &http.Client{Transport: keyTransport{h}}, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	return session
}

func TestMCPDeploymentHost(t *testing.T) {
	for _, tc := range []struct {
		deployment, host string
		want             int
	}{
		{"pilot.example", "pilot.example", 200},
		{"pilot.example", "other.example", 403},
		{"", "pilot.example", 403},
	} {
		s := httptest.NewServer(NewMCPHandler(nil, nil, tc.deployment))
		t.Cleanup(s.Close)
		req, err := http.NewRequest("POST", s.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","method":"tools/list","id":1}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Host = tc.host
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		resp, err := s.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != tc.want {
			t.Fatalf("deployment %q host %q: got %d, want %d", tc.deployment, tc.host, resp.StatusCode, tc.want)
		}
	}
}

func TestMCPHandoff(t *testing.T) {
	admin := newE2EServer(t)
	runner, _ := admin.account(t, "runner")
	orb, keyID := admin.account(t, "orb")
	var project, hidden model.Project
	admin.doJSONRequest(t, "POST", "/projects", model.Project{Name: "pilot"}, 201, &project)
	admin.doJSONRequest(t, "POST", "/projects", model.Project{Name: "other"}, 201, &hidden)
	admin.doJSONRequest(t, "POST", "/tasks", model.Task{ProjectID: hidden.ID, Title: "100%"}, 201, nil)
	type args = map[string]any
	grant := func(name, role string) {
		admin.doJSONRequest(t, "PUT", "/projects/"+project.ID+"/permissions", args{"user_name": name, "role": role}, 204, nil)
	}
	grant("runner", "write")
	grant("orb", "read")
	a, b := runner.connectMCP(t), orb.connectMCP(t)
	tools, err := b.ListTools(t.Context(), nil)
	if err != nil || len(tools.Tools) != 11 {
		t.Fatalf("tool discovery: %v %v", tools, err)
	}
	call := func(c *mcp.ClientSession, name string, input args, wantError string, out any) {
		t.Helper()
		r, err := c.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: input})
		if err != nil {
			t.Fatal(name, err)
		}
		text := r.Content[0].(*mcp.TextContent).Text
		if r.IsError != (wantError != "") || !strings.Contains(text, wantError) {
			t.Fatalf("%s: got %s, expected error %q", name, text, wantError)
		}
		if out != nil {
			if err := json.Unmarshal([]byte(text), out); err != nil || r.StructuredContent == nil {
				t.Fatalf("%s: invalid result %s", name, text)
			}
		}
	}
	var projects projectList
	call(b, "list_projects", args{}, "", &projects)
	if len(projects.Projects) != 1 || projects.Projects[0].ID != project.ID {
		t.Fatal(projects)
	}
	var task model.Task
	create := args{"project_id": project.ID, "title": "Sample", "description": "100% ready", "create_key": "demo:42"}
	call(a, "create_task", create, "", &task)
	runner.doJSONRequest(t, "POST", "/tasks", model.Task{ProjectID: project.ID, Title: "1000"}, 201, nil)
	var page taskList
	call(b, "search_tasks", args{"query": "100%"}, "", &page)
	if len(page.Tasks) != 1 || page.Tasks[0].ID != task.ID {
		t.Fatal(page)
	}
	ref := args{"id": task.ID, "version": 1}
	call(b, "update_handoff", args{"id": task.ID, "version": 1, "plan": args{"acceptance": "check"}}, "permission denied", nil)
	call(b, "claim_task", ref, "permission denied", nil)
	grant("orb", "write")
	call(a, "claim_task", ref, "", &task)
	call(b, "claim_task", ref, "version conflict", nil)
	call(b, "claim_task", args{"id": task.ID, "version": 2}, "already claimed", nil)
	call(b, "update_task", args{"id": task.ID, "version": 1, "title": "Stale"}, "version conflict", nil)
	call(b, "update_task", args{"id": task.ID, "version": 2, "status": "done"}, "invalid status transition", nil)
	call(b, "update_task", args{"id": task.ID, "version": 2, "status": "todo"}, "", nil)
	call(b, "record_note", args{"id": task.ID, "version": 3, "kind": "decision", "source": " ", "text": "Unsourced"}, "invalid input", nil)
	note := args{"id": task.ID, "version": 3, "kind": "decision", "source": "message:123", "text": "Use option B"}
	call(b, "record_note", note, "", nil)
	call(a, "record_note", note, "version conflict", nil)
	note["kind"], note["source"], note["text"], note["version"] = "evidence", "run:45", "passed", 4
	call(a, "record_note", note, "", nil)
	var saved model.Task
	orb.doJSONRequest(t, "GET", "/tasks/"+task.ID, nil, 200, &saved)
	if saved.Owner != "runner" || saved.Status != "todo" || saved.Version != 5 || saved.Description != "100% ready" {
		t.Fatal(saved)
	}
	orb.doJSONRequest(t, "PUT", "/tasks/"+task.ID, args{"owner": "orb", "title": "Edited", "version": 5}, 200, nil)
	var read model.Task
	call(a, "get_task", args{"id": task.ID}, "", &read)
	if read.Owner != "runner" || read.Version != 6 || read.Title != "Edited" {
		t.Fatal(read)
	}
	var history eventList
	call(b, "task_history", args{"id": task.ID}, "", &history)
	events := history.Events
	if len(events) != 6 || events[1].Action != "claimed" || events[3].ActorName != "orb" || events[3].Action != "decision" || events[3].Changes["source"].To != "message:123" || events[4].Action != "evidence" || events[4].Changes["text"].To != "passed" {
		t.Fatal(events)
	}
	source := args{"key": "recording:01:22", "kind": "source", "date": "2026-12-08", "locator": "01:22", "format": "original", "source": "recording:1", "text": "Check output"}
	input := args{"id": task.ID, "version": 6, "record": source}
	call(a, "update_handoff", input, "", nil)
	call(b, "update_handoff", input, "", nil)
	source["text"] = "Changed"
	call(b, "update_handoff", input, "already used", nil)
	var handoff model.Handoff
	call(b, "get_handoff", args{"id": task.ID}, "", &handoff)
	if handoff.Task.Version != 7 || len(handoff.Records) != 1 || handoff.Records[0].Text != "Check output" {
		t.Fatal(handoff)
	}
	call(a, "update_handoff", args{"id": task.ID, "version": 7, "record": args{"key": "PAJ-99", "kind": "linear", "source": "https://linear.app/demo/issue/PAJ-99", "text": "Original issue"}}, "", nil)
	for _, query := range []string{"PAJ-99", "edited output", "message:123", "run:45"} {
		var found taskList
		call(b, "search_tasks", args{"query": query}, "", &found)
		if len(found.Tasks) != 1 || found.Tasks[0].ID != task.ID {
			t.Fatal(query, found)
		}
	}
	var replay model.Task
	call(b, "create_task", create, "", &replay)
	if replay.ID != task.ID || replay.Version != 8 || replay.Title != "Edited" {
		t.Fatal(replay)
	}
	transfer := args{"id": task.ID, "version": 8, "owner": "orb"}
	call(b, "transfer_task", transfer, "only the current owner", nil)
	call(a, "transfer_task", transfer, "", &replay)
	if replay.Owner != "orb" || replay.Version != 9 {
		t.Fatal(replay)
	}
	admin.doJSONRequest(t, "PUT", "/tasks/"+task.ID, args{"project_id": hidden.ID, "version": 9}, 200, nil)
	call(b, "create_task", create, "create key already used", nil)
	var found []model.Task
	admin.doJSONRequest(t, "GET", "/tasks?query=output", nil, 200, &found)
	if len(found) != 0 {
		t.Fatal("previous project source still searchable")
	}
	call(b, "get_handoff", args{"id": task.ID}, "not found", nil)
	var transferred model.Handoff
	admin.doJSONRequest(t, "GET", "/tasks/"+task.ID+"/handoff", nil, 200, &transferred)
	if len(transferred.Records) != 0 {
		t.Fatal("records crossed project boundary")
	}
	var moved model.Task
	admin.doJSONRequest(t, "GET", "/tasks/"+task.ID, nil, 200, &moved)
	if moved.Owner != "" {
		t.Fatal("owner crossed project boundary")
	}
	call(b, "task_history", args{"id": task.ID}, "not found", nil)
	admin.doJSONRequest(t, "DELETE", "/auth/keys/"+strconv.FormatInt(keyID, 10), nil, 204, nil)
	if _, err := b.ListTools(t.Context(), nil); err == nil || !strings.Contains(err.Error(), "Unauthorized") {
		t.Fatalf("revoked key: %v", err)
	}
}
