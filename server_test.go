package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestServerProcess(t *testing.T) {
	if os.Getenv("NOTES_TEST_SERVER") != "1" {
		return
	}
	s, err := openStore(os.Getenv("NOTES_TEST_DB"))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := newServer(s).Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	s.Close()
	os.Exit(0)
}

func connectTest(t *testing.T, path string) *mcp.ClientSession {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestServerProcess$")
	cmd.Env = append(os.Environ(), "NOTES_TEST_SERVER=1", "NOTES_TEST_DB="+path)
	if binary := os.Getenv("NOTES_TEST_BINARY"); binary != "" {
		cmd = exec.Command(binary, "--db", path)
	}
	cmd.Stderr = os.Stderr
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1"}, nil)
	session, err := client.Connect(context.Background(), &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return session
}

func call(t *testing.T, s *mcp.ClientSession, name string, args map[string]any, wantError bool) map[string]any {
	t.Helper()
	result, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if result.IsError != wantError {
		t.Fatalf("%s: IsError=%v, content=%v", name, result.IsError, result.Content)
	}
	if wantError {
		return nil
	}
	var output map[string]any
	data, err := json.Marshal(result.StructuredContent)
	if err != nil || json.Unmarshal(data, &output) != nil || output == nil {
		if len(result.Content) == 0 {
			t.Fatalf("%s: no output", name)
		}
		text, ok := result.Content[0].(*mcp.TextContent)
		if !ok || json.Unmarshal([]byte(text.Text), &output) != nil {
			t.Fatalf("%s: invalid output: %#v", name, result.Content)
		}
	}
	return output
}

func TestMCPFlows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes.sqlite3")
	s := connectTest(t, path)
	tools, err := s.ListTools(context.Background(), nil)
	if err != nil || len(tools.Tools) != 9 {
		t.Fatalf("list tools: %v, %v", tools, err)
	}
	task := call(t, s, "create_task", map[string]any{"project": "alpha", "title": "Fix tests", "agent": "devin", "session": "s1"}, false)
	id := task["id"].(string)
	if task["status"] != "pending" || task["created_at"] == "" || task["updated_at"] == "" {
		t.Fatalf("unexpected task: %v", task)
	}
	call(t, s, "create_task", map[string]any{"project": "beta", "title": "Other project"}, false)
	note := call(t, s, "record_note", map[string]any{"project": "alpha", "title": "Finding", "body": "SQLite locks", "agent": "devin"}, false)
	call(t, s, "record_note", map[string]any{"project": "alpha", "title": "Empty"}, true)
	call(t, s, "create_task", map[string]any{"project": "", "title": "Invalid"}, true)
	call(t, s, "create_plan", map[string]any{"project": "alpha", "title": "Empty", "steps": []string{}}, true)
	call(t, s, "update_task", map[string]any{"project": "beta", "id": id, "status": "completed"}, true)
	call(t, s, "get_record", map[string]any{"project": "beta", "id": id}, true)
	call(t, s, "update_task", map[string]any{"project": "alpha", "id": id, "status": "bad"}, true)
	updated := call(t, s, "update_task", map[string]any{"project": "alpha", "id": id, "status": "in_progress"}, false)
	if updated["status"] != "in_progress" || updated["updated_at"] == task["updated_at"] {
		t.Fatalf("task not updated: %v", updated)
	}
	found := call(t, s, "list_records", map[string]any{"project": "alpha", "kind": "note", "query": "LOCKS", "agent": "devin"}, false)
	if len(found["records"].([]any)) != 1 {
		t.Fatalf("unexpected search: %v", found)
	}
	limited := call(t, s, "list_records", map[string]any{"project": "alpha", "limit": 1, "offset": 1}, false)
	if len(limited["records"].([]any)) != 1 {
		t.Fatalf("unexpected page: %v", limited)
	}
	call(t, s, "list_records", map[string]any{"project": "alpha", "limit": 101}, true)
	plan := call(t, s, "create_plan", map[string]any{"project": "alpha", "title": "Plan", "steps": []string{"Inspect", "Implement"}}, false)
	planID := plan["id"].(string)
	stepID := plan["steps"].([]any)[0].(map[string]any)["id"].(string)
	call(t, s, "update_plan_step", map[string]any{"project": "beta", "id": planID, "step_id": stepID, "status": "completed"}, true)
	plan = call(t, s, "update_plan_step", map[string]any{"project": "alpha", "id": planID, "step_id": stepID, "status": "completed"}, false)
	if plan["steps"].([]any)[0].(map[string]any)["status"] != "completed" {
		t.Fatalf("step not updated: %v", plan)
	}
	call(t, s, "archive_record", map[string]any{"project": "alpha", "id": note["id"], "archived": true}, false)
	hidden := call(t, s, "list_records", map[string]any{"project": "alpha", "kind": "note"}, false)
	if len(hidden["records"].([]any)) != 0 {
		t.Fatalf("archived note visible: %v", hidden)
	}
	archived := call(t, s, "list_records", map[string]any{"project": "alpha", "kind": "note", "include_archived": true}, false)
	if len(archived["records"].([]any)) != 1 {
		t.Fatalf("archived note missing: %v", archived)
	}
	call(t, s, "delete_record", map[string]any{"project": "alpha", "id": planID}, true)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = connectTest(t, path)
	defer s.Close()
	persisted := call(t, s, "get_record", map[string]any{"project": "alpha", "id": id}, false)
	if persisted["status"] != "in_progress" {
		t.Fatalf("task not persisted: %v", persisted)
	}
	call(t, s, "delete_record", map[string]any{"project": "alpha", "id": planID, "confirm": true}, false)
	call(t, s, "get_record", map[string]any{"project": "alpha", "id": planID}, true)
}

func TestConcurrentProcesses(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes.sqlite3")
	sessions := []*mcp.ClientSession{connectTest(t, path), connectTest(t, path)}
	defer sessions[0].Close()
	defer sessions[1].Close()
	var wg sync.WaitGroup
	errs := make(chan error, 40)
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			res, err := sessions[i%2].CallTool(context.Background(), &mcp.CallToolParams{
				Name: "create_task", Arguments: map[string]any{"project": "p", "title": fmt.Sprintf("task %d", i)},
			})
			if err != nil {
				errs <- err
			} else if res.IsError {
				errs <- fmt.Errorf("tool error: %v", res.Content)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	result := call(t, sessions[0], "list_records", map[string]any{"project": "p", "limit": 100}, false)
	if got := len(result["records"].([]any)); got != 40 {
		t.Fatalf("got %d records, want 40", got)
	}
}

func TestValidation(t *testing.T) {
	if _, err := openStore(":memory:"); err == nil {
		t.Fatal("expected file-path error")
	}
	if err := validateText("title", strings.Repeat("x", 501), true, 500); err == nil {
		t.Fatal("expected length error")
	}
}
