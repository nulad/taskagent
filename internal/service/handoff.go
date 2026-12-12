package service

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/nulad/taskagent/internal/model"
	"github.com/nulad/taskagent/internal/store"
)

var ErrRecordKey = errors.New("record key already used for different content; use a new key for a correction")

func (s *TaskService) GetHandoff(ctx context.Context, id string) (model.Handoff, error) {
	task, err := s.GetTask(ctx, id)
	if err != nil {
		return model.Handoff{}, err
	}
	return s.store.Handoff(ctx, task)
}

func (s *TaskService) UpdateHandoff(ctx context.Context, id string, in model.HandoffChange) (model.Task, error) {
	task, err := s.taskFor(ctx, id, store.Write)
	if err != nil {
		return model.Task{}, err
	}
	if in.Version < 1 || (in.Plan == nil) == (in.Record == nil) {
		return model.Task{}, store.ErrInvalidInput
	}
	current, err := s.store.Handoff(ctx, task)
	if err != nil {
		return model.Task{}, err
	}
	var action string
	changes := map[string]model.FieldChange{}
	if r := in.Record; r != nil {
		if !validRecord(*r) {
			return model.Task{}, store.ErrInvalidInput
		}
		for _, existing := range current.Records {
			// An exact retry after a lost response must not append or advance the version.
			if existing == *r {
				return task, nil
			}
			if existing.Key == r.Key {
				return model.Task{}, ErrRecordKey
			}
		}
		action = "record"
		changes["record"] = model.FieldChange{To: *r}
	} else {
		plan := *in.Plan
		if (strings.TrimSpace(plan.Blocker) == "") != (strings.TrimSpace(plan.FollowUpBy) == "") {
			return model.Task{}, store.ErrInvalidInput
		}
		slices.Sort(plan.DependsOn)
		plan.DependsOn = slices.Compact(plan.DependsOn)
		action = "plan"
		changes["plan"] = model.FieldChange{From: current.Plan, To: plan}
	}
	if task.Version != in.Version {
		return model.Task{}, store.ErrConflict
	}
	err = s.store.UpdateTask(ctx, &task, in.Version, action, changes)
	return task, err
}

func validRecord(r model.Record) bool {
	// Only the offline importer supplies provenance from the original system.
	if r.SourceID != "" || r.SourceStatus != "" || r.SourceOwner != "" || r.SourceTime != "" {
		return false
	}
	if strings.TrimSpace(r.Key) == "" || strings.TrimSpace(r.Key) != r.Key || strings.TrimSpace(r.Source) == "" || strings.TrimSpace(r.Text) == "" {
		return false
	}
	if r.Date != "" {
		if _, err := time.Parse(time.DateOnly, r.Date); err != nil {
			return false
		}
	}
	if r.Format != "" && r.Format != "original" && r.Format != "transcript" {
		return false
	}
	switch r.Kind {
	case "linear":
		workspace, number := store.LinearReference(r.Source)
		return workspace != "" && number == r.Key && r.Stage == "" && r.Result == ""
	case "source":
		return r.Date != "" && strings.TrimSpace(r.Locator) != "" && r.Format != "" && r.Stage == "" && r.Result == ""
	case "decision":
		return strings.TrimSpace(r.By) != "" && r.Stage == "" && r.Result == ""
	case "approval":
		return strings.TrimSpace(r.By) != "" && strings.TrimSpace(r.Target) != "" && (r.Stage == "implementation" || r.Stage == "release" && strings.TrimSpace(r.Candidate) != "") && (r.Result == "granted" || r.Result == "revoked")
	case "proof":
		return strings.TrimSpace(r.Candidate) != "" && strings.TrimSpace(r.Scenario) != "" && slices.Contains([]string{"local", "main", "dev", "partner-uat"}, r.Stage) && (r.Result == "passed" || r.Result == "failed")
	}
	return false
}
