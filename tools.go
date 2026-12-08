package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type CreateInput struct {
	Project string `json:"project" jsonschema:"Required stable project identifier"`
	Agent   string `json:"agent,omitempty" jsonschema:"Agent identifier"`
	Session string `json:"session,omitempty" jsonschema:"Session identifier"`
	Title   string `json:"title" jsonschema:"Short title"`
	Body    string `json:"body,omitempty" jsonschema:"Brief manually supplied content; never include secrets"`
}

type TaskInput struct {
	CreateInput
	Status string `json:"status,omitempty" jsonschema:"pending, in_progress, or completed; defaults to pending"`
}

type PlanInput struct {
	CreateInput
	Steps []string `json:"steps" jsonschema:"Ordered step titles"`
}

type Key struct {
	Project string `json:"project" jsonschema:"Project identifier"`
	ID      string `json:"id" jsonschema:"Record ID"`
}

type UpdateTaskInput struct {
	Key
	Title   *string `json:"title,omitempty" jsonschema:"Replacement title"`
	Body    *string `json:"body,omitempty" jsonschema:"Replacement body"`
	Status  *string `json:"status,omitempty" jsonschema:"pending, in_progress, or completed"`
	Agent   *string `json:"agent,omitempty" jsonschema:"Replacement agent"`
	Session *string `json:"session,omitempty" jsonschema:"Replacement session"`
}

type StepInput struct {
	Key
	StepID string `json:"step_id" jsonschema:"Step ID"`
	Status string `json:"status" jsonschema:"pending, in_progress, or completed"`
}

type ArchiveInput struct {
	Key
	Archived bool `json:"archived" jsonschema:"True archives; false restores"`
}

type DeleteInput struct {
	Key
	Confirm bool `json:"confirm" jsonschema:"Must be true after the user explicitly requests permanent deletion"`
}

func record(kind string, in CreateInput) Record {
	return Record{Kind: kind, Project: in.Project, Agent: in.Agent, Session: in.Session, Title: in.Title, Body: in.Body}
}

func register[I any](server *mcp.Server, name, description string, fn func(context.Context, I) (any, error)) {
	mcp.AddTool(server, &mcp.Tool{Name: name, Description: description},
		func(ctx context.Context, _ *mcp.CallToolRequest, input I) (*mcp.CallToolResult, any, error) {
			out, err := fn(ctx, input)
			return nil, out, err
		})
}

func newServer(s *Store) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "notes-mcp-server", Version: "0.1.0"}, nil)
	register(server, "create_task", "Create a task in a project.", func(ctx context.Context, in TaskInput) (any, error) {
		r := record("task", in.CreateInput)
		r.Status = in.Status
		if r.Status == "" {
			r.Status = "pending"
		}
		return s.create(ctx, r, nil)
	})
	register(server, "record_note", "Record a concise note in a project.", func(ctx context.Context, in CreateInput) (any, error) {
		if err := validateText("body", in.Body, true, 20000); err != nil {
			return nil, err
		}
		return s.create(ctx, record("note", in), nil)
	})
	register(server, "create_plan", "Create a plan with ordered steps.", func(ctx context.Context, in PlanInput) (any, error) {
		return s.create(ctx, record("plan", in.CreateInput), in.Steps)
	})
	register(server, "get_record", "Retrieve a task, note, or plan by project and ID, including plan steps.", func(ctx context.Context, in Key) (any, error) {
		return s.get(ctx, in.Project, in.ID)
	})
	register(server, "list_records", "List or search project tasks, notes, and plans with filters and pagination.", func(ctx context.Context, in Filter) (any, error) {
		records, err := s.list(ctx, in)
		return map[string]any{"records": records}, err
	})
	register(server, "update_task", "Update selected task fields.", func(ctx context.Context, in UpdateTaskInput) (any, error) {
		return s.updateTask(ctx, in)
	})
	register(server, "update_plan_step", "Update one plan step status.", func(ctx context.Context, in StepInput) (any, error) {
		return s.updateStep(ctx, in)
	})
	register(server, "archive_record", "Archive or restore a record.", func(ctx context.Context, in ArchiveInput) (any, error) {
		if err := validateKey(in.Project, in.ID); err != nil {
			return nil, err
		}
		res, err := s.db.ExecContext(ctx, `UPDATE records SET archived=?,updated_at=? WHERE project=? AND id=?`, in.Archived, now(), in.Project, in.ID)
		if err = affected(res, err); err != nil {
			return nil, err
		}
		return s.get(ctx, in.Project, in.ID)
	})
	register(server, "delete_record", "Permanently delete a record and its steps only on explicit user request.", func(ctx context.Context, in DeleteInput) (any, error) {
		if !in.Confirm {
			return nil, errors.New("confirm must be true after explicit user request")
		}
		if err := validateKey(in.Project, in.ID); err != nil {
			return nil, err
		}
		res, err := s.db.ExecContext(ctx, `DELETE FROM records WHERE project=? AND id=?`, in.Project, in.ID)
		if err = affected(res, err); err != nil {
			return nil, err
		}
		return map[string]any{"deleted": true, "id": in.ID}, nil
	})
	return server
}

func affected(result interface{ RowsAffected() (int64, error) }, err error) error {
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return errors.New("record or step not found in project")
	}
	return nil
}

func (s *Store) updateTask(ctx context.Context, in UpdateTaskInput) (Record, error) {
	if err := validateKey(in.Project, in.ID); err != nil {
		return Record{}, err
	}
	query := `UPDATE records SET updated_at=?`
	args := []any{now()}
	fields := []struct {
		name     string
		value    *string
		required bool
		max      int
	}{
		{"title", in.Title, true, 500}, {"body", in.Body, false, 20000},
		{"agent", in.Agent, false, 300}, {"session", in.Session, false, 300},
		{"status", in.Status, true, 30},
	}
	changed := false
	for _, f := range fields {
		if f.value == nil {
			continue
		}
		if err := validateText(f.name, *f.value, f.required, f.max); err != nil {
			return Record{}, err
		}
		if f.name == "status" && !validStatus(*f.value) {
			return Record{}, errors.New("status must be pending, in_progress, or completed")
		}
		query += fmt.Sprintf(",%s=?", f.name)
		args = append(args, *f.value)
		changed = true
	}
	if !changed {
		return Record{}, errors.New("provide at least one field to update")
	}
	query += ` WHERE project=? AND id=? AND kind='task'`
	args = append(args, in.Project, in.ID)
	res, err := s.db.ExecContext(ctx, query, args...)
	if err = affected(res, err); err != nil {
		return Record{}, err
	}
	return s.get(ctx, in.Project, in.ID)
}

func (s *Store) updateStep(ctx context.Context, in StepInput) (Record, error) {
	if err := validateKey(in.Project, in.ID); err != nil {
		return Record{}, err
	}
	if err := validateText("step_id", in.StepID, true, 100); err != nil {
		return Record{}, err
	}
	if !validStatus(in.Status) {
		return Record{}, errors.New("status must be pending, in_progress, or completed")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Record{}, err
	}
	defer tx.Rollback()
	timestamp := now()
	res, err := tx.ExecContext(ctx, `UPDATE steps SET status=?,updated_at=? WHERE id=? AND plan_id IN (SELECT id FROM records WHERE id=? AND project=? AND kind='plan')`,
		in.Status, timestamp, in.StepID, in.ID, in.Project)
	if err = affected(res, err); err != nil {
		return Record{}, err
	}
	_, err = tx.ExecContext(ctx, `UPDATE records SET updated_at=? WHERE id=? AND project=?`, timestamp, in.ID, in.Project)
	if err != nil {
		return Record{}, err
	}
	if err := tx.Commit(); err != nil {
		return Record{}, err
	}
	return s.get(ctx, in.Project, in.ID)
}
