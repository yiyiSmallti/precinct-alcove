package aivault

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/url"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"
)

// Read a consistent snapshot of the agent's own store. No migrations,
// checkpoints or CREATE statements. URL encoding keeps ? and # in paths.
func database(ctx context.Context, agent, path string, wal bool) ([]Session, error) {
	name := filepath.ToSlash(path)
	if !strings.HasPrefix(name, "/") {
		name = "/" + name
	}
	uri := url.URL{Scheme: "file", Path: name, RawQuery: "mode=ro&_pragma=query_only(1)&_pragma=trusted_schema(0)"}
	if !wal {
		uri.RawQuery += "&immutable=1"
	}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, err
	}
	defer db.Close()
	// Versions 1 and 2 may coexist in the same OpenCode database.
	var out []Session
	if agent == "goose" {
		query := `SELECT s.id, s.name, s.working_dir, s.updated_at, m.role, m.content_json
 FROM sessions s LEFT JOIN messages m ON m.session_id=s.id ORDER BY s.id,m.id`
		return databaseRows(ctx, db, path, agent, query)
	}
	tables := map[string]bool{}
	names, err := db.QueryContext(ctx, "SELECT name FROM sqlite_schema WHERE type='table'")
	if err != nil {
		return nil, err
	}
	for names.Next() {
		var name string
		if err := names.Scan(&name); err != nil {
			names.Close()
			return nil, err
		}
		tables[name] = true
	}
	if err := names.Close(); err != nil {
		return nil, err
	}
	if err := names.Err(); err != nil {
		return nil, err
	}
	if tables["session"] {
		out, err = databaseRows(ctx, db, path, agent, `SELECT s.id, s.title, s.directory, s.time_updated, m.data, p.data
 FROM session s LEFT JOIN message m ON m.session_id=s.id
 LEFT JOIN part p ON p.message_id=m.id
 ORDER BY s.id,m.time_created,m.id,p.id`)
		if err != nil {
			return nil, err
		}
	}
	if tables["session_v2"] {
		query := `SELECT s.id,s.title,s.directory,s.time_updated,m.type,m.data
 FROM session_v2 s LEFT JOIN session_message m ON m.session_id=s.id AND m.type IN ('user','assistant')
 ORDER BY s.id,m.time_created,m.seq`
		if tables["session_part"] {
			query = `SELECT s.id,s.title,s.directory,s.time_updated,m.type,coalesce(p.data,m.data)
 FROM session_v2 s LEFT JOIN session_message m ON m.session_id=s.id AND m.type IN ('user','assistant')
 LEFT JOIN session_part p ON p.message_id=m.id AND p.session_id=s.id
 ORDER BY s.id,m.time_created,m.seq,p.ordinal`
		}
		rows, err := databaseRows(ctx, db, path, "opencode2", query)
		if err != nil {
			return nil, err
		}
		out = append(out, rows...)
	}
	return out, nil
}

func databaseRows(ctx context.Context, db *sql.DB, path, agent, query string) ([]Session, error) {
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		var id string
		var title, dir sql.NullString
		var updated any
		var meta, part []byte
		if err := rows.Scan(&id, &title, &dir, &updated, &meta, &part); err != nil {
			return nil, err
		}
		if len(out) == 0 || out[len(out)-1].ID != id {
			out = append(out, Session{Agent: agent, ID: id, Path: path, Title: title.String, Dir: dir.String, Updated: timestamp(updated)})
		}
		s := &out[len(out)-1]
		switch agent {
		case "goose":
			var v any
			if json.Unmarshal(part, &v) == nil {
				s.add(string(meta), content(v))
			}
		case "opencode2":
			d := decode(part)
			switch str(d, "type") {
			case "", "user", "assistant", "text":
				s.add(string(meta), first(str(d, "text"), content(d["content"])))
			}
		default:
			s.add(str(decode(meta), "role"), content(decode(part)))
		}
	}
	return out, rows.Err()
}
