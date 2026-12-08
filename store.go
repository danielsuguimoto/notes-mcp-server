package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

type Store struct{ db *sql.DB }

type Step struct {
	ID        string `json:"id"`
	Position  int    `json:"position"`
	Title     string `json:"title"`
	Status    string `json:"status"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

type Record struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Project   string `json:"project"`
	Agent     string `json:"agent"`
	Session   string `json:"session"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	Status    string `json:"status"`
	Archived  bool   `json:"archived"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
	Steps     []Step `json:"steps,omitempty"`
}

func openStore(path string) (*Store, error) {
	if path == "" || path == ":memory:" {
		return nil, errors.New("database path must be a file path")
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	u := &url.URL{Scheme: "file", Path: filepath.ToSlash(path)}
	q := u.Query()
	q.Add("_pragma", "busy_timeout(10000)")
	q.Add("_pragma", "foreign_keys(1)")
	u.RawQuery = q.Encode()
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{db}
	_, err = db.Exec(`PRAGMA journal_mode=WAL;
CREATE TABLE IF NOT EXISTS records (
 id TEXT PRIMARY KEY, kind TEXT NOT NULL CHECK(kind IN ('task','note','plan')),
 project TEXT NOT NULL, agent TEXT NOT NULL, session TEXT NOT NULL,
 title TEXT NOT NULL, body TEXT NOT NULL, status TEXT NOT NULL,
 archived INTEGER NOT NULL DEFAULT 0, created_at TEXT NOT NULL, updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS records_project_kind ON records(project, kind, archived, updated_at);
CREATE TABLE IF NOT EXISTS steps (
 id TEXT PRIMARY KEY, plan_id TEXT NOT NULL REFERENCES records(id) ON DELETE CASCADE,
 position INTEGER NOT NULL, title TEXT NOT NULL, status TEXT NOT NULL,
 created_at TEXT NOT NULL, updated_at TEXT NOT NULL, UNIQUE(plan_id, position)
);`)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("initialize database: %w", err)
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

func newID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func now() string { return time.Now().UTC().Format("2006-01-02T15:04:05.000000000Z") }

func validateText(name, value string, required bool, max int) error {
	if required && strings.TrimSpace(value) == "" {
		return fmt.Errorf("%s is required", name)
	}
	if len(value) > max {
		return fmt.Errorf("%s exceeds %d bytes", name, max)
	}
	return nil
}

func validStatus(status string) bool {
	return status == "pending" || status == "in_progress" || status == "completed"
}

func validateRecord(r Record) error {
	for _, f := range []struct {
		name     string
		value    string
		required bool
		max      int
	}{
		{"project", r.Project, true, 300}, {"agent", r.Agent, false, 300},
		{"session", r.Session, false, 300}, {"title", r.Title, true, 500},
		{"body", r.Body, false, 20000},
	} {
		if err := validateText(f.name, f.value, f.required, f.max); err != nil {
			return err
		}
	}
	if r.Kind == "task" && !validStatus(r.Status) {
		return errors.New("status must be pending, in_progress, or completed")
	}
	return nil
}

func (s *Store) create(ctx context.Context, r Record, titles []string) (Record, error) {
	if err := validateRecord(r); err != nil {
		return Record{}, err
	}
	if r.Kind == "plan" && (len(titles) == 0 || len(titles) > 100) {
		return Record{}, errors.New("plan requires 1 to 100 steps")
	}
	for _, title := range titles {
		if err := validateText("step title", title, true, 500); err != nil {
			return Record{}, err
		}
	}
	var err error
	r.ID, err = newID()
	if err != nil {
		return Record{}, err
	}
	r.CreatedAt = now()
	r.UpdatedAt = r.CreatedAt
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Record{}, err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `INSERT INTO records (id,kind,project,agent,session,title,body,status,created_at,updated_at) VALUES (?,?,?,?,?,?,?,?,?,?)`,
		r.ID, r.Kind, r.Project, r.Agent, r.Session, r.Title, r.Body, r.Status, r.CreatedAt, r.UpdatedAt)
	if err != nil {
		return Record{}, err
	}
	for i, title := range titles {
		id, err := newID()
		if err != nil {
			return Record{}, err
		}
		step := Step{id, i + 1, title, "pending", r.CreatedAt, r.CreatedAt}
		_, err = tx.ExecContext(ctx, `INSERT INTO steps (id,plan_id,position,title,status,created_at,updated_at) VALUES (?,?,?,?,?,?,?)`,
			step.ID, r.ID, step.Position, step.Title, step.Status, step.CreatedAt, step.UpdatedAt)
		if err != nil {
			return Record{}, err
		}
		r.Steps = append(r.Steps, step)
	}
	if err := tx.Commit(); err != nil {
		return Record{}, err
	}
	return r, nil
}

const recordColumns = `id,kind,project,agent,session,title,body,status,archived,created_at,updated_at`

type scanner interface{ Scan(...any) error }

func scanRecord(row scanner) (Record, error) {
	var r Record
	err := row.Scan(&r.ID, &r.Kind, &r.Project, &r.Agent, &r.Session, &r.Title, &r.Body, &r.Status, &r.Archived, &r.CreatedAt, &r.UpdatedAt)
	return r, err
}

func (s *Store) get(ctx context.Context, project, id string) (Record, error) {
	if err := validateKey(project, id); err != nil {
		return Record{}, err
	}
	r, err := scanRecord(s.db.QueryRowContext(ctx, `SELECT `+recordColumns+` FROM records WHERE project=? AND id=?`, project, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Record{}, errors.New("record not found in project")
	}
	if err != nil {
		return Record{}, err
	}
	if r.Kind == "plan" {
		rows, err := s.db.QueryContext(ctx, `SELECT id,position,title,status,created_at,updated_at FROM steps WHERE plan_id=? ORDER BY position`, id)
		if err != nil {
			return Record{}, err
		}
		defer rows.Close()
		for rows.Next() {
			var step Step
			if err := rows.Scan(&step.ID, &step.Position, &step.Title, &step.Status, &step.CreatedAt, &step.UpdatedAt); err != nil {
				return Record{}, err
			}
			r.Steps = append(r.Steps, step)
		}
		if err := rows.Err(); err != nil {
			return Record{}, err
		}
	}
	return r, nil
}

func validateKey(project, id string) error {
	if err := validateText("project", project, true, 300); err != nil {
		return err
	}
	return validateText("id", id, true, 100)
}

type Filter struct {
	Project         string `json:"project" jsonschema:"Required project identifier"`
	Kind            string `json:"kind,omitempty" jsonschema:"task, note, or plan; omit for all"`
	Agent           string `json:"agent,omitempty" jsonschema:"Exact agent identifier"`
	Session         string `json:"session,omitempty" jsonschema:"Exact session identifier"`
	Status          string `json:"status,omitempty" jsonschema:"Exact task status"`
	Query           string `json:"query,omitempty" jsonschema:"Case-insensitive literal search in title and body"`
	IncludeArchived bool   `json:"include_archived,omitempty" jsonschema:"Include archived records"`
	Limit           int    `json:"limit,omitempty" jsonschema:"Maximum results, 1 to 100, default 20"`
	Offset          int    `json:"offset,omitempty" jsonschema:"Number of results to skip"`
}

func (s *Store) list(ctx context.Context, f Filter) ([]Record, error) {
	if err := validateText("project", f.Project, true, 300); err != nil {
		return nil, err
	}
	if f.Kind != "" && f.Kind != "task" && f.Kind != "note" && f.Kind != "plan" {
		return nil, errors.New("kind must be task, note, or plan")
	}
	if f.Status != "" && !validStatus(f.Status) {
		return nil, errors.New("invalid status")
	}
	if f.Limit == 0 {
		f.Limit = 20
	}
	if f.Limit < 1 || f.Limit > 100 || f.Offset < 0 {
		return nil, errors.New("limit must be 1 to 100 and offset must be non-negative")
	}
	for _, v := range []string{f.Agent, f.Session, f.Query} {
		if len(v) > 1000 {
			return nil, errors.New("filter exceeds 1000 bytes")
		}
	}
	query := `SELECT ` + recordColumns + ` FROM records WHERE project=?`
	args := []any{f.Project}
	for _, part := range []struct{ column, value string }{{"kind", f.Kind}, {"agent", f.Agent}, {"session", f.Session}, {"status", f.Status}} {
		if part.value != "" {
			query += ` AND ` + part.column + `=?`
			args = append(args, part.value)
		}
	}
	if !f.IncludeArchived {
		query += ` AND archived=0`
	}
	if f.Query != "" {
		query += ` AND (instr(lower(title),lower(?))>0 OR instr(lower(body),lower(?))>0)`
		args = append(args, f.Query, f.Query)
	}
	query += ` ORDER BY updated_at DESC, id DESC LIMIT ? OFFSET ?`
	args = append(args, f.Limit, f.Offset)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	records := []Record{}
	for rows.Next() {
		r, err := scanRecord(rows)
		if err != nil {
			return nil, err
		}
		records = append(records, r)
	}
	return records, rows.Err()
}
