package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/nulad/taskagent/internal/model"
	"github.com/nulad/taskagent/internal/service"
	"github.com/nulad/taskagent/internal/store"
)

func TestLinearRehearsal(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pilot.db")
	t.Setenv("TASKAGENT_DB_PATH", path)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	s, err := store.NewStore(path, logger)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := model.WithActor(t.Context(), model.Actor{ID: 1, Name: "operator", IsAdmin: true})
	if _, err := s.CreateUser(ctx, "operator", true); err != nil {
		t.Fatal(err)
	}
	project, err := s.CreateProject(ctx, &model.Project{Name: "synthetic"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateUser(ctx, "reviewer", false); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("testdata/linear-demo.json")
	if err != nil {
		t.Fatal(err)
	}
	raw = bytes.ReplaceAll(raw, []byte("REPLACE_WITH_TEST_PROJECT_ID"), []byte(project))
	input := filepath.Join(dir, "batch.json")
	write := func(data []byte) {
		t.Helper()
		if err := os.WriteFile(input, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(raw)
	apply := []string{"linear-import", "--apply", input}
	if err := run(apply); err == nil {
		t.Fatal("assigned a reader without write access")
	}
	if err := s.SetRole(ctx, project, "reviewer", store.Write); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]byte{
		bytes.ReplaceAll(raw, []byte(`["PAJ-274"]`), []byte(`["PAJ-999"]`)),
		bytes.ReplaceAll(raw, []byte(`["PAJ-274"]`), []byte(`["PAJ-275"]`)),
		bytes.ReplaceAll(raw, []byte(`demo-274`), []byte(`demo-273`)),
		bytes.ReplaceAll(raw, []byte(`2026-01-04`), []byte(`2026-02-31`)),
		bytes.ReplaceAll(raw, []byte(`2026-01-05`), []byte(`2026-02-31`)),
		bytes.ReplaceAll(raw, []byte(`"original"`), []byte(`"unknown"`)),
		bytes.ReplaceAll(raw, []byte(`page 2`), nil),
		bytes.ReplaceAll(raw, []byte(`https://example.invalid/restricted/comparison`), []byte(`file:///tmp/local`)),
		bytes.ReplaceAll(raw, []byte(`restricted/comparison`), []byte(`restricted/comparison?expires=1`)),
		append(bytes.Clone(raw), []byte(`{}`)...),
	} {
		write(bad)
		if err := run(apply); err == nil {
			t.Fatalf("accepted invalid batch: %s", bad)
		}
	}
	write(raw)
	load := func(args []string, dry bool) store.LinearReport {
		t.Helper()
		var buf bytes.Buffer
		if err := runLinear(path, args, &buf); err != nil {
			t.Fatal(err)
		}
		var result struct {
			Dry bool `json:"dry_run"`
			store.LinearReport
		}
		if err := json.Unmarshal(buf.Bytes(), &result); err != nil || result.Dry != dry || len(result.Mapping) != 3 {
			t.Fatalf("unexpected mapping: %v %+v", err, result)
		}
		return result.LinearReport
	}
	preview := load([]string{"linear-import", input}, true)
	if tasks, err := s.ListTasks(ctx, model.TaskFilter{}); err != nil || len(tasks) != 0 {
		t.Fatal("failed import or preview persisted tasks", err)
	}
	first := load(apply, false)
	if !reflect.DeepEqual(preview, first) || !reflect.DeepEqual(first, load(apply, false)) {
		t.Fatal("unstable mapping")
	}
	write(bytes.ReplaceAll(raw, []byte("Example output"), []byte("Changed")))
	if err := run(apply); err == nil {
		t.Fatal("accepted changed batch")
	}
	write(raw)
	tasks := service.NewTaskService(s, logger)
	for _, m := range first.Mapping {
		for _, q := range []string{m.Identifier, "https://linear.app/demo/issue/" + m.Identifier + "/renamed"} {
			got, err := tasks.ListTasks(ctx, model.TaskFilter{Query: q})
			if err != nil || len(got) != 1 || got[0].ID != m.TaskID || got[0].Version != m.Baseline {
				t.Fatal(q, got, err)
			}
		}
	}
	id := first.Mapping[2].TaskID
	prereq := first.Mapping[1].TaskID
	handoff, err := tasks.GetHandoff(ctx, id)
	if err != nil || handoff.Task.Owner != "reviewer" || !slices.Equal(handoff.Plan.DependsOn, []string{prereq}) || len(handoff.Records) != 3 {
		t.Fatal(handoff, err)
	}
	source, decision := handoff.Records[0], handoff.Records[1]
	if source.SourceID != "demo-275" || source.SourceStatus != "Ready for development" || source.SourceOwner != "Demo reviewer" || decision.By != "Demo coordinator" || decision.SourceTime != "2026-01-04T09:20:00+07:00" || decision.SourceID != "comment-1" {
		t.Fatal(handoff.Records)
	}
	evidence := model.Record{Kind: "source", Key: "linear-evidence:sample-1", SourceID: "sample-1", Source: "https://example.invalid/restricted/comparison", Text: "Synthetic comparison sheet", Date: "2026-01-05", Locator: "page 2", Format: "original"}
	if handoff.Records[2] != evidence {
		t.Fatal("evidence not preserved", handoff.Records)
	}
	if hits, err := tasks.ListTasks(ctx, model.TaskFilter{Query: "comparison sheet"}); err != nil || len(hits) != 1 || hits[0].ID != id {
		t.Fatal("cannot find imported evidence", hits, err)
	}
	reverse, err := tasks.GetHandoff(ctx, prereq)
	if err != nil || !slices.Equal(reverse.Blocks, []string{id}) {
		t.Fatal(reverse, err)
	}
	if err := tasks.DeleteTask(ctx, id, handoff.Task.Version); !errors.Is(err, store.ErrImportProtected) {
		t.Fatal(err)
	}
	target, err := s.CreateProject(ctx, &model.Project{Name: "another"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tasks.UpdateTask(ctx, prereq, model.TaskPatch{ProjectID: &target, Version: reverse.Task.Version}); !errors.Is(err, store.ErrImportProtected) {
		t.Fatal("import transferred", err)
	}
	title := "Edited after cutover"
	edited, err := tasks.UpdateTask(ctx, id, model.TaskPatch{Title: &title, Version: handoff.Task.Version})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tasks.AddNote(ctx, id, edited.Version, "evidence", "Sample passed", "run:1"); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(first, load(apply, false)) {
		t.Fatal("reimport replaced edits")
	}
	other := model.Task{Title: "Unrelated", ProjectID: project}
	if err := tasks.CreateTask(ctx, &other); err != nil {
		t.Fatal(err)
	}
	fallback := model.Task{Title: "New work without an issue", ProjectID: project, Description: "Keep in the test archive"}
	if err := tasks.CreateTask(ctx, &fallback); err != nil {
		t.Fatal(err)
	}
	fallback, err = tasks.AddNote(ctx, fallback.ID, fallback.Version, "decision", "Do not publish", "thread:demo#1")
	if err != nil {
		t.Fatal(err)
	}
	foreign := model.Task{Title: "Different project", ProjectID: target}
	if err := tasks.CreateTask(ctx, &foreign); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(dir, "changes.json")
	rollback := []string{"linear-rollback", first.Batch, output, "--artifact-task", fallback.ID}
	for _, bad := range []string{foreign.ID, id, fallback.ID, "missing"} {
		if err := run(append(rollback, "--artifact-task", bad)); err == nil {
			t.Fatal("accepted invalid fallback selection", bad)
		}
	}
	if _, err := tasks.UpdateTask(ctx, foreign.ID, model.TaskPatch{Version: foreign.Version, ProjectID: &project}); err != nil {
		t.Fatal(err)
	}
	if err := run(append(rollback, "--artifact-task", foreign.ID)); err == nil {
		t.Fatal("exported history from another project")
	}
	other, err = tasks.UpdateHandoff(ctx, other.ID, model.HandoffChange{Version: other.Version, Plan: &model.Plan{DependsOn: []string{fallback.ID}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := run(rollback); err == nil {
		t.Fatal("froze only one end of a dependency")
	}
	other, err = tasks.UpdateHandoff(ctx, other.ID, model.HandoffChange{Version: other.Version, Plan: &model.Plan{}})
	if err != nil {
		t.Fatal(err)
	}
	if load(apply, false).FrozenAt != "" {
		t.Fatal("invalid selection froze the batch")
	}
	if err := run(rollback); err != nil {
		t.Fatal(err)
	}
	if err := run(rollback); !errors.Is(err, os.ErrExist) {
		t.Fatal("overwrote export", err)
	}
	if info, err := os.Stat(output); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("export not private")
	}
	data, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	var report store.LinearReport
	if err := json.Unmarshal(data, &report); err != nil || report.FrozenAt == "" || !reflect.DeepEqual(report.Mapping, first.Mapping) || len(report.Changes) != 2 {
		t.Fatal(report, err)
	}
	if report.Changes[0].Changes["title"].To != title || report.Changes[1].ActorName != "operator" || report.Changes[1].Changes["source"].To != "run:1" {
		t.Fatal(report.Changes)
	}
	// Reconcile against a separate copy in source order, not mapping order.
	var copyBatch store.LinearBatch
	if err := json.Unmarshal(raw, &copyBatch); err != nil {
		t.Fatal(err)
	}
	byTask := map[string]store.LinearMapping{}
	for _, m := range report.Mapping {
		byTask[m.TaskID] = m
	}
	notes := map[string]string{}
	for _, event := range report.Changes {
		m := byTask[event.TaskID]
		i := slices.IndexFunc(copyBatch.Issues, func(issue store.LinearIssue) bool { return issue.ID == m.SourceID })
		if i < 0 || copyBatch.Issues[i].Identifier != m.Identifier || event.Version != m.Baseline+1 {
			t.Fatal("unmatched or out-of-order change", event)
		}
		issue := &copyBatch.Issues[i]
		switch event.Action {
		case model.EventUpdated:
			if issue.Title != event.Changes["title"].From {
				t.Fatal("source drift")
			}
			issue.Title = event.Changes["title"].To.(string)
		case model.EventEvidence:
			notes[issue.ID] = event.Changes["text"].To.(string) + " " + event.Changes["source"].To.(string)
		default:
			t.Fatal("unreconciled event", event)
		}
		m.Baseline = event.Version
		byTask[event.TaskID] = m
	}
	if copyBatch.Issues[0].Title != title || notes["demo-275"] != "Sample passed run:1" || copyBatch.Issues[0].Evidence[0].URL != evidence.Source {
		t.Fatal("incorrect reconciliation", copyBatch, notes)
	}
	if len(report.Restricted) != 1 || !reflect.DeepEqual(report.Restricted[0].Task, fallback) || len(report.Restricted[0].History) != 2 || report.Restricted[0].History[1].Changes["source"].To != "thread:demo#1" {
		t.Fatal("incomplete restricted archive", report.Restricted)
	}
	if err := tasks.DeleteTask(ctx, fallback.ID, fallback.Version); !errors.Is(err, store.ErrImportProtected) {
		t.Fatal("deleted frozen fallback", err)
	}
	if _, err := tasks.MoveTask(ctx, fallback.ID, model.StatusTodo, fallback.Version); !errors.Is(err, store.ErrImportProtected) {
		t.Fatal("edited frozen fallback", err)
	}
	if err := run([]string{"linear-rollback", first.Batch, output + ".changed", "--artifact-task", other.ID}); err == nil {
		t.Fatal("changed frozen selection")
	}
	if load(apply, false).FrozenAt != report.FrozenAt {
		t.Fatal("retry reopened batch")
	}
	if _, err := tasks.MoveTask(ctx, id, model.StatusInProgress, edited.Version+1); !errors.Is(err, store.ErrImportProtected) {
		t.Fatal("write after freeze", err)
	}
	if _, err := tasks.ClaimTask(ctx, prereq, reverse.Task.Version); !errors.Is(err, store.ErrImportProtected) {
		t.Fatal("claim after freeze", err)
	}
	for _, frozen := range []string{id, fallback.ID} {
		if _, err := tasks.UpdateHandoff(ctx, other.ID, model.HandoffChange{Version: other.Version, Plan: &model.Plan{DependsOn: []string{frozen}}}); !errors.Is(err, store.ErrInvalidInput) {
			t.Fatal("cross-batch edge", err)
		}
	}
	if _, err := tasks.MoveTask(ctx, other.ID, model.StatusTodo, other.Version); err != nil {
		t.Fatal(err)
	}
	rollback = []string{"linear-rollback", first.Batch, output + ".retry"}
	if err := run(rollback); err != nil {
		t.Fatal(err)
	}
	retry, err := os.ReadFile(rollback[2])
	if err != nil || !bytes.Equal(data, retry) {
		t.Fatal("inconsistent replay", err)
	}
}
