package aivault

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"

	_ "modernc.org/sqlite"
)

// Read a consistent snapshot of the agent's own store. No migrations,
// checkpoints or CREATE statements. URL encoding keeps ? and # in paths.
func database(ctx context.Context, agent, path string, wal bool) ([]Session, []string, error) {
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
		return nil, nil, err
	}
	defer db.Close()
	if agent == "goose" {
		query := `SELECT s.id, s.name, s.working_dir, s.updated_at, m.role, m.content_json
 FROM sessions s LEFT JOIN messages m ON m.session_id=s.id ORDER BY s.id,m.id`
		rows, err := databaseRows(ctx, db, path, agent, query)
		return rows, nil, err
	}
	// Versions 1 and 2 may coexist in the same OpenCode database, and
	// columns come and go between releases.
	columns := map[string]map[string]bool{}
	fields, err := db.QueryContext(ctx, `SELECT t.name, c.name FROM sqlite_schema t, pragma_table_info(t.name) c WHERE t.type='table'`)
	if err != nil {
		return nil, nil, err
	}
	for fields.Next() {
		var table, column string
		if err := fields.Scan(&table, &column); err != nil {
			fields.Close()
			return nil, nil, err
		}
		if columns[table] == nil {
			columns[table] = map[string]bool{}
		}
		columns[table][column] = true
	}
	if err := errors.Join(fields.Close(), fields.Err()); err != nil {
		return nil, nil, err
	}
	v1, v2 := columns["session"] != nil && !betaDatabase.MatchString(filepath.Base(path)), columns["session_v2"] != nil
	// As OpenCode lists them: no subagents' sessions, no archived ones.
	listed := func(table string) string {
		where := " WHERE 1=1"
		for _, column := range []string{"parent_id", "time_archived"} {
			if columns[table][column] {
				where += " AND s." + column + " IS NULL"
			}
		}
		return where
	}
	var out []Session
	var stored []string
	for table, has := range map[string]bool{"session": v1, "session_v2": v2} {
		if !has {
			continue
		}
		ids, err := databaseIDs(ctx, db, table)
		if err != nil {
			return nil, nil, err
		}
		stored = append(stored, ids...)
	}
	if v1 {
		where := listed("session")
		var args []any
		if v2 {
			// Imported into version 2, whatever became of it there.
			where += " AND NOT EXISTS (SELECT 1 FROM session_v2 n WHERE n.id=s.id)"
			if at := importedAt(ctx, db, columns); at > 0 && columns["session"]["time_created"] {
				// Version 2 imported what there was then: an older row it
				// no longer has was deleted there.
				where += " AND (s.time_created > ? OR s.time_updated > ?)"
				args = append(args, at, at)
			}
		}
		out, err = databaseRows(ctx, db, path, agent, `SELECT s.id, s.title, s.directory, s.time_updated, m.data, p.data
 FROM session s LEFT JOIN message m ON m.session_id=s.id
 LEFT JOIN part p ON p.message_id=m.id`+where+`
 ORDER BY s.id,m.time_created,m.id,p.id`, args...)
		if err != nil {
			return nil, nil, err
		}
	}
	if v2 {
		data, join, order := "m.data", "", ""
		if columns["session_part"] != nil {
			data, order = "coalesce(p.data,m.data)", ",p.ordinal"
			join = " LEFT JOIN session_part p ON p.message_id=m.id AND p.session_id=s.id"
		}
		rows, err := databaseRows(ctx, db, path, "opencode2", `SELECT s.id,s.title,s.directory,s.time_updated,m.type,`+data+`
 FROM session_v2 s LEFT JOIN session_message m ON m.session_id=s.id AND m.type IN ('user','assistant')`+join+listed("session_v2")+`
 ORDER BY s.id,m.time_created,m.seq`+order)
		if err != nil {
			return nil, nil, err
		}
		out = append(out, rows...)
	}
	return out, stored, nil
}

// betaDatabase names the databases of OpenCode 2's betas: what they keep in
// version 1's tables is no session of its own.
var betaDatabase = regexp.MustCompile(`(?i)^opencode-(?:next|local)\.db$`)

func databaseIDs(ctx context.Context, db *sql.DB, table string) ([]string, error) {
	rows, err := db.QueryContext(ctx, "SELECT id FROM "+table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// importedAt is when OpenCode 2 finished importing version 1's sessions, 0
// when it has not or does not say.
func importedAt(ctx context.Context, db *sql.DB, columns map[string]map[string]bool) int64 {
	if kv := columns["kv"]; !kv["key"] || !kv["value"] || !kv["time_updated"] {
		return 0
	}
	var value []byte
	var at int64
	if db.QueryRowContext(ctx, "SELECT value, time_updated FROM kv WHERE key='migration.v1-v2'").Scan(&value, &at) != nil || str(decode(value), "phase") != "completed" {
		return 0
	}
	return at
}

// textParts is an OpenCode 2 message's text: a string, or a list of them.
func textParts(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	var parts []string
	for _, p := range list(v) {
		if s, ok := p.(string); ok {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, "\n")
}

func databaseRows(ctx context.Context, db *sql.DB, path, agent, query string, args ...any) ([]Session, error) {
	rows, err := db.QueryContext(ctx, query, args...)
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
				s.add(string(meta), first(textParts(d["text"]), content(d["content"])))
			}
		default:
			s.add(str(decode(meta), "role"), content(decode(part)))
		}
	}
	return out, rows.Err()
}
