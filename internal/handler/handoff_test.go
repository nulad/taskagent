package handler

import (
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/nulad/taskagent/internal/model"
)

func TestHandoffDependencies(t *testing.T) {
	h := newE2EServer(t)
	var project, other model.Project
	h.doJSONRequest(t, "POST", "/projects", model.Project{Name: "pilot"}, 201, &project)
	h.doJSONRequest(t, "POST", "/projects", model.Project{Name: "other"}, 201, &other)
	create := func(projectID, title string) string {
		var task model.Task
		h.doJSONRequest(t, "POST", "/tasks", model.Task{ProjectID: projectID, Title: title}, 201, &task)
		return task.ID
	}
	a, b, c := create(project.ID, "input"), create(project.ID, "convert"), create(project.ID, "export")
	hidden := create(other.ID, "private")
	link := func(id, dep string, status int) {
		h.doJSONRequest(t, "PUT", "/tasks/"+id+"/handoff", model.HandoffChange{Version: 1, Plan: &model.Plan{DependsOn: []string{dep, dep}, Acceptance: "Compare totals", Thread: "thread:1", Blocker: "Await data", FollowUpBy: "reviewer"}}, status, nil)
	}
	link(b, a, 200)
	link(c, b, 200)
	link(a, c, 400)
	link(a, hidden, 400)
	link(a, a, 400)
	h.doJSONRequest(t, "DELETE", "/tasks/"+a+"?version=1", nil, 409, nil)
	h.doJSONRequest(t, "PUT", "/tasks/"+a, map[string]any{"project_id": other.ID, "version": 1}, 409, nil)
	var first, middle model.Handoff
	h.doJSONRequest(t, "GET", "/tasks/"+a+"/handoff", nil, 200, &first)
	h.doJSONRequest(t, "GET", "/tasks/"+b+"/handoff", nil, 200, &middle)
	if first.Task.Version != 1 || !slices.Equal(first.Blocks, []string{b}) || !slices.Equal(middle.Plan.DependsOn, []string{a}) || !slices.Equal(middle.Blocks, []string{c}) || middle.Plan.FollowUpBy != "reviewer" || middle.Plan.Acceptance != "Compare totals" {
		t.Fatal(first, middle)
	}
	h.doJSONRequest(t, "PUT", "/tasks/"+b+"/handoff", model.HandoffChange{Version: 2, Plan: &model.Plan{}}, 200, nil)
	h.doJSONRequest(t, "DELETE", "/tasks/"+a+"?version=1", nil, 204, nil)
}

// PPN-02: the successor starts with only a synthetic legacy number.
func TestExportHandoff(t *testing.T) {
	admin := newE2EServer(t)
	var project model.Project
	admin.doJSONRequest(t, "POST", "/projects", model.Project{Name: "Synthetic exports"}, 201, &project)
	writer := func(name string) *e2eHarness {
		t.Helper()
		user, _ := admin.account(t, name)
		admin.doJSONRequest(t, "PUT", "/projects/"+project.ID+"/permissions", map[string]string{"user_name": name, "role": "write"}, 204, nil)
		return user
	}
	runner, orb := writer("runner"), writer("orb")
	create := func(key, title string) string {
		t.Helper()
		var task model.Task
		runner.doJSONRequest(t, "POST", "/tasks", model.Task{ProjectID: project.ID, Title: title}, 201, &task)
		link := model.Record{Kind: "linear", Key: key, Source: "https://linear.app/demo/issue/" + key, Text: "Synthetic issue"}
		runner.doJSONRequest(t, "PUT", "/tasks/"+task.ID+"/handoff", model.HandoffChange{Version: 1, Record: &link}, 200, nil)
		return task.ID
	}
	prerequisite := create("PAJ-274", "Prepare fiscal fixture")
	export := create("PAJ-275", "Export December totals")
	path := "/tasks/" + export
	t.Run("independent claims", func(t *testing.T) {
		t.Run("export", func(t *testing.T) {
			t.Parallel()
			runner.doJSONRequest(t, "POST", path+"/claim", map[string]int{"version": 2}, 200, nil)
		})
		t.Run("prerequisite", func(t *testing.T) {
			t.Parallel()
			orb.doJSONRequest(t, "POST", "/tasks/"+prerequisite+"/claim", map[string]int{"version": 2}, 200, nil)
		})
	})
	plan := model.Plan{
		Acceptance: "Attach a comparison of exported rows and totals against the signed-off fixture",
		Thread:     "thread:demo-export",
		DependsOn:  []string{prerequisite},
		Blocker:    "Waiting for synthetic December fiscal rows from BIPI/DTD",
		FollowUpBy: "demo-liaison",
	}
	runner.doJSONRequest(t, "PUT", path+"/handoff", model.HandoffChange{Version: 3, Plan: &plan}, 200, nil)
	source := model.Record{Kind: "source", Key: "demo:page:3", Format: "original", Date: "2026-12-08", Locator: "page 3", Source: "document:demo", Text: "Expected export columns"}
	orb.doJSONRequest(t, "PUT", path+"/handoff", model.HandoffChange{Version: 4, Record: &source}, 200, nil)
	successor := writer("successor")
	runner.doJSONRequest(t, "POST", path+"/transfer", map[string]any{"version": 5, "owner": "successor"}, 200, nil)

	var hits []model.Task
	successor.doJSONRequest(t, "GET", "/tasks?query=PAJ-275", nil, 200, &hits)
	if len(hits) != 1 || hits[0].Title != "Export December totals" {
		t.Fatal(hits)
	}
	var got, dependency model.Handoff
	successor.doJSONRequest(t, "GET", "/tasks/"+hits[0].ID+"/handoff", nil, 200, &got)
	if got.Task.Owner != "successor" || !reflect.DeepEqual(got.Plan, plan) || len(got.Records) != 2 || got.Records[1] != source {
		t.Fatal(got)
	}
	successor.doJSONRequest(t, "GET", "/tasks/"+got.Plan.DependsOn[0]+"/handoff", nil, 200, &dependency)
	if dependency.Task.Owner != "orb" || len(dependency.Records) != 1 || dependency.Records[0].Key != "PAJ-274" || !slices.Equal(dependency.Blocks, []string{hits[0].ID}) {
		t.Fatal(dependency)
	}
}

// PPN-04: done must not broaden an approval or turn missing proof into a pass.
func TestHandoffScopeAndProof(t *testing.T) {
	h := newE2EServer(t)
	var p model.Project
	var task model.Task
	h.doJSONRequest(t, "POST", "/projects", model.Project{Name: "pilot"}, 201, &p)
	h.doJSONRequest(t, "POST", "/tasks", model.Task{ProjectID: p.ID, Title: "Export", Status: model.StatusReview, Description: strings.Repeat("x", 65536)}, 201, &task)
	path := "/tasks/" + task.ID
	records := []model.Record{
		{Key: "msg:1", Kind: "decision", Source: "thread:1#1", By: "reviewer", Text: "Enable export"},
		{Key: "msg:2", Kind: "decision", Source: "thread:1#2", By: "reviewer", Text: "Local only"},
		{Key: "msg:3", Kind: "approval", Source: "thread:1#3", By: "reviewer", Text: "No Oracle activation", Stage: "implementation", Target: "local rules", Result: "granted"},
		{Key: "release:old", Kind: "approval", Source: "thread:1#4", By: "reviewer", Text: "Previous build only", Stage: "release", Target: "DEV", Candidate: "v1", Result: "granted"},
		{Key: "run:1", Kind: "proof", Source: "run:1", Text: "Smoke", Stage: "dev", Candidate: "v1", Scenario: "export", Result: "passed"},
		{Key: "run:2", Kind: "proof", Source: "run:2", Text: "December totals", Stage: "local", Candidate: "v2", Scenario: "export", Result: "passed"},
		{Key: "merge:2", Kind: "proof", Source: "commit:demo", Text: "Merged", Stage: "main", Candidate: "v2", Scenario: "export", Result: "passed"},
		{Key: "uat:1", Kind: "proof", Source: "report:demo", Text: "Mismatch", Stage: "partner-uat", Candidate: "v1", Scenario: "export", Result: "failed"},
	}
	for i, r := range records {
		h.doJSONRequest(t, "PUT", path+"/handoff", model.HandoffChange{Version: int64(i + 1), Record: &r}, 200, nil)
	}
	version := int64(len(records) + 1)
	invalid := records[3]
	invalid.Key = "release:missing-candidate"
	invalid.Candidate = ""
	h.doJSONRequest(t, "PUT", path+"/handoff", model.HandoffChange{Version: version, Record: &invalid}, 400, nil)
	invalid = records[3]
	invalid.Key = "release:missing-target"
	invalid.Target = ""
	h.doJSONRequest(t, "PUT", path+"/handoff", model.HandoffChange{Version: version, Record: &invalid}, 400, nil)
	h.doJSONRequest(t, "PUT", path+"/handoff", model.HandoffChange{Version: 2, Plan: &model.Plan{Acceptance: "old scope"}}, 409, nil)
	h.doJSONRequest(t, "PATCH", path+"/move", map[string]any{"status": "done", "version": version}, 200, nil)
	var got model.Handoff
	h.doJSONRequest(t, "GET", path+"/handoff", nil, 200, &got)
	// The complete inventory excludes v2 release/DEV/UAT and any PajakExpress import result.
	if got.Task.Version != version+1 || got.Task.Status != "done" || got.Plan.Acceptance != "" || !reflect.DeepEqual(got.Records, records) {
		t.Fatal(got.Records)
	}
}

func TestFeedbackRetryAndClaimRecovery(t *testing.T) {
	admin := newE2EServer(t)
	runner, _ := admin.account(t, "runner")
	orb, _ := admin.account(t, "orb")
	coordinator, _ := admin.account(t, "coordinator")
	var project, other model.Project
	admin.doJSONRequest(t, "POST", "/projects", model.Project{Name: "pilot"}, 201, &project)
	admin.doJSONRequest(t, "POST", "/projects", model.Project{Name: "other"}, 201, &other)
	grant := func(name, role string) {
		admin.doJSONRequest(t, "PUT", "/projects/"+project.ID+"/permissions", map[string]string{"user_name": name, "role": role}, 204, nil)
	}
	grant("runner", "write")
	grant("orb", "write")
	grant("coordinator", "admin")
	input := map[string]string{"project_id": project.ID, "title": "Edit PDF", "create_key": "meeting:01:22"}
	var results [2]model.Task
	t.Run("concurrent feedback", func(t *testing.T) {
		for i, user := range []*e2eHarness{runner, orb} {
			t.Run(strconv.Itoa(i), func(t *testing.T) {
				t.Parallel()
				user.doJSONRequest(t, "POST", "/tasks", input, 201, &results[i])
			})
		}
	})
	if results[0].ID == "" || results[0].ID != results[1].ID {
		t.Fatal(results)
	}
	path := "/tasks/" + results[0].ID
	input["title"] = "Different scope"
	orb.doJSONRequest(t, "POST", "/tasks", input, 409, nil)
	input["title"] = "Edit PDF"
	input["project_id"] = other.ID
	admin.doJSONRequest(t, "POST", "/tasks", input, 201, nil)
	input["project_id"] = project.ID
	input["create_key"] += ":split"
	var split model.Task
	orb.doJSONRequest(t, "POST", "/tasks", input, 201, &split)
	if split.ID == results[0].ID {
		t.Fatal("split reused original task")
	}
	orb.doJSONRequest(t, "DELETE", "/tasks/"+split.ID+"?version=1", nil, 204, nil)
	orb.doJSONRequest(t, "POST", "/tasks", input, 409, nil)
	runner.doJSONRequest(t, "POST", path+"/claim", map[string]int{"version": 1}, 200, nil)
	grant("runner", "none")
	transfer := map[string]any{"version": 2, "owner": "orb"}
	runner.doJSONRequest(t, "POST", path+"/transfer", transfer, 404, nil)
	orb.doJSONRequest(t, "POST", path+"/transfer", transfer, 403, nil)
	grant("orb", "read")
	coordinator.doJSONRequest(t, "POST", path+"/transfer", transfer, 400, nil)
	grant("orb", "write")
	var got model.Task
	coordinator.doJSONRequest(t, "POST", path+"/transfer", transfer, 200, &got)
	if got.Owner != "orb" || got.Version != 3 || got.Status != model.StatusBacklog {
		t.Fatal(got)
	}
	coordinator.doJSONRequest(t, "POST", path+"/transfer", transfer, 409, nil)
	var events []model.TaskEvent
	orb.doJSONRequest(t, "GET", path+"/history", nil, 200, &events)
	if len(events) != 3 || events[2].ActorName != "coordinator" || events[2].Action != "transferred" || events[2].Changes["owner"].From != "runner" || events[2].Changes["owner"].To != "orb" {
		t.Fatal(events)
	}
}

// PPN-03: a claim has one winner, but another writer can record a scope change.
func TestConcurrentClaims(t *testing.T) {
	h := newE2EServer(t)
	var project model.Project
	var task model.Task
	h.doJSONRequest(t, "POST", "/projects", model.Project{Name: "pilot"}, 201, &project)
	h.doJSONRequest(t, "POST", "/tasks", model.Task{ProjectID: project.ID, Title: "Shared"}, 201, &task)
	start := make(chan struct{})
	codes := make(chan int, 2)
	writers := map[string]*e2eHarness{}
	for _, name := range []string{"runner", "orb"} {
		user, _ := h.account(t, name)
		writers[name] = user
		h.doJSONRequest(t, "PUT", "/projects/"+project.ID+"/permissions", map[string]string{"user_name": name, "role": "write"}, 204, nil)
		req := user.newJSONRequest(t, http.MethodPost, "/tasks/"+task.ID+"/claim", map[string]int{"version": 1})
		go func() {
			<-start
			resp, err := user.client.Do(req)
			if err != nil {
				t.Error(err)
				codes <- 0
				return
			}
			resp.Body.Close()
			codes <- resp.StatusCode
		}()
	}
	close(start)
	results := []int{<-codes, <-codes}
	slices.Sort(results)
	if !slices.Equal(results, []int{200, 409}) {
		t.Fatal(results)
	}
	var got model.Handoff
	h.doJSONRequest(t, "GET", "/tasks/"+task.ID+"/handoff", nil, 200, &got)
	if got.Task.Version != 2 || (got.Task.Owner != "runner" && got.Task.Owner != "orb") {
		t.Fatal(got)
	}
	owner, recorder := writers["runner"], writers["orb"]
	if got.Task.Owner == "orb" {
		owner, recorder = recorder, owner
	}
	path := "/tasks/" + task.ID
	initial := model.Record{Key: "scope:1", Kind: "decision", Text: "Include export", Source: "thread:demo#1", By: "demo-reviewer"}
	revised := model.Record{Key: "scope:2", Kind: "decision", Text: "Replaces scope:1: preview only", Source: "thread:demo#2", By: "demo-reviewer"}
	owner.doJSONRequest(t, "PUT", path+"/handoff", model.HandoffChange{Version: 2, Record: &initial}, 200, nil)
	recorder.doJSONRequest(t, "PUT", path+"/handoff", model.HandoffChange{Version: 3, Record: &revised}, 200, nil)
	var conflict struct {
		Current model.Task `json:"current"`
	}
	owner.doJSONRequest(t, "PUT", path, map[string]any{"version": 3, "description": initial.Text}, 409, &conflict)
	if conflict.Current.Version != 4 || conflict.Current.Description != "" {
		t.Fatal(conflict)
	}
	var latest model.Handoff
	owner.doJSONRequest(t, "GET", path+"/handoff", nil, 200, &latest)
	if !slices.Equal(latest.Records, []model.Record{initial, revised}) || latest.Task.Owner != got.Task.Owner {
		t.Fatal(latest)
	}
	var events []model.TaskEvent
	owner.doJSONRequest(t, "GET", path+"/history", nil, 200, &events)
	if len(events) != 4 || events[2].ActorName != got.Task.Owner || writers[events[3].ActorName] != recorder {
		t.Fatal(events)
	}
	for i, decision := range latest.Records {
		event := events[i+2]
		record, ok := event.Changes["record"].To.(map[string]any)
		if !ok || event.CreatedAt == "" || record["by"] != decision.By || record["source"] != decision.Source || record["text"] != decision.Text {
			t.Fatal(event)
		}
	}
}
