package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"

	"github.com/nulad/taskagent/internal/store"
)

// These are local operator commands, never routes or agent tools.
func runLinear(path string, args []string, out io.Writer) error {
	var batch store.LinearBatch
	var restricted []string
	apply := false
	if args[0] == "linear-import" {
		apply = len(args) == 3 && args[1] == "--apply"
		if !apply && len(args) != 2 {
			return errors.New("usage: linear-import [--apply] <batch.json>")
		}
		f, err := os.Open(args[len(args)-1])
		if err != nil {
			return err
		}
		defer f.Close()
		decoder := json.NewDecoder(f)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&batch); err != nil {
			return fmt.Errorf("invalid batch: %w", err)
		}
		if decoder.Decode(new(any)) != io.EOF {
			return errors.New("expected a single batch")
		}
	} else {
		usage := errors.New("usage: linear-rollback <batch-id> <changes.json> [--artifact-task <task-id>]...")
		if len(args) < 3 || args[1] == "" || args[2] == "" || strings.HasPrefix(args[2], "--") {
			return usage
		}
		for i := 3; i < len(args); i += 2 {
			if args[i] != "--artifact-task" || i+1 >= len(args) || args[i+1] == "" {
				return usage
			}
			restricted = append(restricted, args[i+1])
		}
	}
	if _, err := os.Stat(path); err != nil {
		return err
	}
	s, err := store.NewStore(path, slog.Default())
	if err != nil {
		return err
	}
	defer s.Close()
	ctx := context.Background()
	if args[0] == "linear-import" {
		report, err := s.ImportLinear(ctx, batch, apply)
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(struct {
			DryRun bool `json:"dry_run"`
			store.LinearReport
		}{!apply, report})
	}
	return s.RollbackLinear(ctx, args[1], args[2], restricted)
}
