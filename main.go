package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func defaultDBPath() (string, error) {
	if runtime.GOOS == "windows" {
		dir := os.Getenv("LOCALAPPDATA")
		if dir == "" {
			return "", fmt.Errorf("LOCALAPPDATA is not set; specify --db")
		}
		return filepath.Join(dir, "notes-mcp-server", "notes.sqlite3"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if runtime.GOOS == "darwin" {
		return filepath.Join(home, "Library", "Application Support", "notes-mcp-server", "notes.sqlite3"), nil
	}
	dir := os.Getenv("XDG_DATA_HOME")
	if dir == "" {
		dir = filepath.Join(home, ".local", "share")
	}
	if !filepath.IsAbs(dir) {
		return "", fmt.Errorf("XDG_DATA_HOME must be absolute; specify --db")
	}
	return filepath.Join(dir, "notes-mcp-server", "notes.sqlite3"), nil
}

func main() {
	path := flag.String("db", os.Getenv("NOTES_MCP_DB"), "SQLite database path (overrides NOTES_MCP_DB)")
	flag.Parse()
	if flag.NArg() != 0 {
		log.Fatal("unexpected positional arguments")
	}
	if *path == "" {
		var err error
		*path, err = defaultDBPath()
		if err != nil {
			log.Fatal(err)
		}
	}
	store, err := openStore(*path)
	if err != nil {
		log.Fatal(err)
	}
	defer store.Close()
	if err := newServer(store).Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		log.Fatal(err)
	}
}
