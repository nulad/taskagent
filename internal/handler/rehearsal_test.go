package handler

import (
	"path/filepath"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/nulad/taskagent/internal/model"
	"github.com/nulad/taskagent/internal/store"
)

// TestSyntheticContinuity simulates the PPN-05–07 identities on one machine.
// It checks the evidence reference, not permissions at the external provider.
func TestSyntheticContinuity(t *testing.T) {
	snapshot := filepath.Join(t.TempDir(), "snapshot.db")
	var taken time.Time
	var before model.Handoff
	var history []model.TaskEvent
	var replacementKey, readerKey, revokedKey string
	var project model.Project
	const query = "/tasks?query=PAJ-900001"
	const scope = "Preview only, no release"
	input := map[string]string{"title": "Synthetic PDF preview", "create_key": "demo:preview:01"}

	if !t.Run("handoff", func(t *testing.T) {
		live := filepath.Join(t.TempDir(), "live.db")
		admin := openE2EServer(t, live, "")
		admin.doJSONRequest(t, "POST", "/projects", model.Project{Name: "Synthetic only"}, 201, &project)
		account := func(name, role string) (*e2eHarness, int64) {
			user, id := admin.account(t, name)
			admin.doJSONRequest(t, "PUT", "/projects/"+project.ID+"/permissions", map[string]string{"user_name": name, "role": role}, 204, nil)
			return user, id
		}
		runner, _ := account("runner", "write")
		orb, keyID := account("orb", "write")
		coordinator, _ := account("coordinator", "admin")
		reader, _ := account("reader", "read")
		replacement, _ := account("replacement", "write")
		replacementKey, readerKey, revokedKey = replacement.apiKey, reader.apiKey, orb.apiKey

		input["project_id"] = project.ID
		var task model.Task
		runner.doJSONRequest(t, "POST", "/tasks", input, 201, &task)
		path := "/tasks/" + task.ID
		runner.doJSONRequest(t, "POST", path+"/claim", map[string]int{"version": 1}, 200, nil)
		link := model.Record{Kind: "linear", Key: "PAJ-900001", Source: "https://linear.app/synthetic/issue/PAJ-900001", Text: "Synthetic reference only"}
		runner.doJSONRequest(t, "PUT", path+"/handoff", model.HandoffChange{Version: 2, Record: &link}, 200, nil)
		runner.doJSONRequest(t, "POST", path+"/transfer", map[string]any{"owner": "orb", "version": 3}, 200, nil)
		proof := model.Record{Kind: "proof", Key: "run:1", Source: "https://example.invalid/proof/1", Text: "Fixture rendered", Candidate: "demo-v1", Stage: "local", Scenario: "preview", Result: "passed"}
		orb.doJSONRequest(t, "PUT", path+"/handoff", model.HandoffChange{Version: 4, Record: &proof}, 200, nil)
		var hits []model.Task
		coordinator.doJSONRequest(t, "GET", query, nil, 200, &hits)
		if len(hits) != 1 || hits[0].ID != task.ID || hits[0].Version != 5 {
			t.Fatal("coordinator could not find the current ticket")
		}
		decision := model.Record{Kind: "decision", Key: "message:1", Source: "synthetic:space:1", Text: scope, By: "demo-reviewer"}
		coordinator.doJSONRequest(t, "PUT", path+"/handoff", model.HandoffChange{Version: 5, Record: &decision}, 200, nil)
		orb.doJSONRequest(t, "PUT", path, map[string]any{"version": 5, "description": "Old scope"}, 409, nil)
		var latest model.Handoff
		orb.doJSONRequest(t, "GET", path+"/handoff", nil, 200, &latest)
		if !reflect.DeepEqual(latest.Records, []model.Record{link, proof, decision}) {
			t.Fatal("missing source, proof or scope decision")
		}
		orb.doJSONRequest(t, "PUT", path, map[string]any{"version": latest.Task.Version, "description": latest.Records[2].Text}, 200, nil)
		admin.doJSONRequest(t, "DELETE", "/auth/keys/"+strconv.FormatInt(keyID, 10), nil, 204, nil)
		coordinator.doJSONRequest(t, "POST", path+"/transfer", map[string]any{"owner": "replacement", "version": 7}, 200, nil)
		coordinator.doJSONRequest(t, "GET", path+"/handoff", nil, 200, &before)
		coordinator.doJSONRequest(t, "GET", path+"/history", nil, 200, &history)
		if before.Task.Version != 8 || before.Task.Owner != "replacement" || before.Task.Description != scope || len(history) != 8 || history[5].ActorName != "coordinator" || history[6].ActorName != "orb" {
			t.Fatal("handoff inventory mismatch")
		}
		taken = time.Now()
		if err := store.Backup(live, snapshot); err != nil {
			t.Fatal(err)
		}
	}) {
		return
	}

	// Subtest cleanup has closed the original HTTP server and removed its DB.
	start := time.Now()
	recovered := filepath.Join(t.TempDir(), "restored.db")
	if err := store.Restore(snapshot, recovered); err != nil {
		t.Fatal(err)
	}
	fresh := openE2EServer(t, recovered, replacementKey)
	var hits []model.Task
	fresh.doJSONRequest(t, "GET", query, nil, 200, &hits)
	if !reflect.DeepEqual(hits, []model.Task{before.Task}) {
		t.Fatal("restored search mismatch")
	}
	path := "/tasks/" + hits[0].ID
	var retry model.Task
	fresh.doJSONRequest(t, "POST", "/tasks", input, 201, &retry)
	reader, revoked := *fresh, *fresh
	reader.apiKey, revoked.apiKey = readerKey, revokedKey
	var after model.Handoff
	var events []model.TaskEvent
	reader.doJSONRequest(t, "GET", path+"/handoff", nil, 200, &after)
	reader.doJSONRequest(t, "GET", path+"/history", nil, 200, &events)
	if !reflect.DeepEqual(retry, before.Task) || !reflect.DeepEqual(before, after) || !reflect.DeepEqual(history, events) {
		t.Fatal("restored task, creation key, records or history changed")
	}
	reader.doJSONRequest(t, "PUT", path, map[string]any{"version": 8, "title": "Forbidden"}, 403, nil)
	fresh.doJSONRequest(t, "GET", "/auth/keys", nil, 403, nil)
	revoked.doJSONRequest(t, "GET", path, nil, 401, nil)
	t.Logf("Local only: one ticket, %d events, snapshot age at restore %s, recovery through access checks %s", len(events), start.Sub(taken), time.Since(start))
}
