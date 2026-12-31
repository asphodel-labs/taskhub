// Package store keeps the state of one hub in its SQLite database.
package store

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite" // the "sqlite" driver
)

// schemaVersion is the version of schema.sql with all of laterTables.
const schemaVersion = 27

// Keys of the meta table. schema.sql adds "revision" and the hub-wide autopilot, "0" or "1".
const (
	metaAutopilot = "autopilot"
	metaChatDraft = "chat_draft" // missing before the first draft
	metaChatRead  = "chat_read"
	metaHub       = "hub"
	// both are missing before the first check
	metaInboxChecked = "inbox_checked_at"
	metaInboxError   = "inbox_error"
	metaVersion      = "schema_version"
	metaRoot         = "root"
	metaWindow       = "window_id"
)

const (
	dbFile   = "hub.db"
	dbParams = "_journal_mode=WAL&_busy_timeout=5000&_txlock=immediate&_pragma=foreign_keys(1)"
)

//go:embed schema.sql
var schema string

//go:embed pulls.sql
var pullsSchema string

//go:embed documents.sql
var documentsSchema string

//go:embed note_saves.sql
var noteSavesSchema string

//go:embed web_pages.sql
var webPagesSchema string

//go:embed dialogs.sql
var dialogsSchema string

//go:embed document_questions.sql
var documentQuestionsSchema string

//go:embed inbox.sql
var inboxSchema string

//go:embed branches.sql
var branchesSchema string

//go:embed label_colors.sql
var labelColorsSchema string

//go:embed open_pulls.sql
var openPullsSchema string

//go:embed forms.sql
var formsSchema string

//go:embed inbox_status.sql
var inboxStatusSchema string

//go:embed worktrees.sql
var worktreesSchema string

//go:embed peer_chat.sql
var peerChatSchema string

//go:embed own_pulls.sql
var ownPullsSchema string

//go:embed confirmations.sql
var confirmationsSchema string

//go:embed reviews.sql
var reviewsSchema string

//go:embed waits.sql
var waitsSchema string

//go:embed follows.sql
var followsSchema string

//go:embed pull_queue.sql
var pullQueueSchema string

//go:embed review_closed.sql
var reviewClosedSchema string

//go:embed done_by_agent.sql
var doneByAgentSchema string

//go:embed snoozes.sql
var snoozesSchema string

// laterTables has the table that each version after the first adds, changes or makes again, from version 2 on.
var laterTables = []struct{ name, schema string }{{"pulls", pullsSchema}, {"documents", documentsSchema}, {"note_saves", noteSavesSchema},
	{"dialogs", dialogsSchema}, {"document_questions", documentQuestionsSchema}, {"web_pages", webPagesSchema}, {"inbox", inboxSchema},
	{"branches", branchesSchema}, {"label_colors", labelColorsSchema}, {"inbox", openPullsSchema},
	{"forms", formsSchema}, {"inbox", inboxStatusSchema}, {"worktrees", worktreesSchema}, {"forms", peerChatSchema},
	{"inbox", ownPullsSchema}, {"confirmations", confirmationsSchema}, {"pull_notes", pullNotesSchema},
	{"tasks", reviewsSchema}, {"tasks", waitsSchema}, {"follows", followsSchema}, {"pulls", pullQueueSchema}, {"follows", reviewClosedSchema},
	{"tasks", snoozesSchema}, {"pull_reviews", pullReviewsSchema}, {"code_reviews", codeReviewsSchema}, {"confirmations", doneByAgentSchema}}

var (
	// ErrMismatch means that the database belongs to another hub, root or window than the config names.
	ErrMismatch = errors.New("database does not match the config")
	// ErrOpenTasks means that a rebind was refused because a task is open.
	ErrOpenTasks = errors.New("a task is still open")
	// ErrNotFound means that the database has no row with the given id.
	ErrNotFound = errors.New("not found")
)

// Store is the open database of one hub.
type Store struct {
	db *sql.DB
}

// Dir returns the data folder of a hub, ~/.local/share/taskhub/<hub>.
func Dir(hub string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find home directory: %w", err)
	}
	return filepath.Join(home, ".local", "share", "taskhub", hub), nil
}

// Open opens the database of the hub in the folder dir, and creates both if they are missing.
// It refuses the database of another hub, and one written by a newer taskhub.
//
// Any number of processes may open an existing database at once, but only one may create it:
// SQLite does not wait for a lock while it changes a new file to WAL, and the others can fail.
func Open(ctx context.Context, dir, hub string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create data folder: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil { // the folder may be older than taskhub
		return nil, fmt.Errorf("protect data folder: %w", err)
	}
	path := filepath.Join(dir, dbFile)
	dsn := url.URL{Scheme: "file", Path: path, RawQuery: dbParams}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	s := &Store{db: db}
	if err := s.prepare(ctx, hub); err != nil {
		return nil, errors.Join(fmt.Errorf("open %s: %w", path, err), db.Close())
	}
	return s, nil
}

// OpenExisting is Open for a hook: it creates nothing if the hub has no database.
func OpenExisting(ctx context.Context, dir, hub string) (*Store, error) {
	if _, err := os.Stat(filepath.Join(dir, dbFile)); err != nil {
		return nil, fmt.Errorf("find the hub's database: %w", err)
	}
	return Open(ctx, dir, hub)
}

// Close closes the database.
func (s *Store) Close() error {
	return s.db.Close()
}

// Bind connects the database to the hub's root and agterm window. The first call saves
// them, each later one returns ErrMismatch if they differ from the saved values.
func (s *Store) Bind(ctx context.Context, root, windowID string) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		for _, m := range []struct{ key, value string }{{metaRoot, root}, {metaWindow, windowID}} {
			saved, err := getMeta(ctx, tx, m.key)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				if err := setMeta(ctx, tx, m.key, m.value); err != nil {
					return err
				}
			case err != nil:
				return err
			case saved != m.value:
				return fmt.Errorf("%w: %s is %q, the database has %q", ErrMismatch, m.key, m.value, saved)
			}
		}
		return nil
	})
}

// Root returns the hub's root that the database is bound to.
func (s *Store) Root(ctx context.Context) (string, error) {
	return getMeta(ctx, s.db, metaRoot)
}

// Binding returns the root and the agterm window that the database is bound to, or "" before the first Bind.
func (s *Store) Binding(ctx context.Context) (root, windowID string, err error) {
	_, err = s.Read(ctx, func(tx *sql.Tx) error {
		for key, value := range map[string]*string{metaRoot: &root, metaWindow: &windowID} {
			if *value, err = getMeta(ctx, tx, key); err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		return nil
	})
	return root, windowID, err
}

// ReplaceWindow saves a new window in place of one that agterm no longer has. Tasks and runs stay: the next
// server finds that their sessions are gone. The caller must hold the server's lock.
func (s *Store) ReplaceWindow(ctx context.Context, windowID string) error {
	return s.write(ctx, func(tx *sql.Tx) error { return setMeta(ctx, tx, metaWindow, windowID) })
}

// Rebind replaces the saved root and window, and ends every run that is still alive: it works in
// the old ones. It returns ErrOpenTasks and changes nothing if a task is open, or if the end of its
// run would reopen it for a text of the user that waits. The caller must hold the server's
// lock, so that no server works with the old values.
func (s *Store) Rebind(ctx context.Context, root, windowID string) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if err := refuseOpenTasks(ctx, tx); err != nil {
			return err
		}
		if err := endAllRuns(ctx, tx); err != nil {
			return err
		}
		if err := refuseOpenTasks(ctx, tx); err != nil {
			return err
		}
		if err := setMeta(ctx, tx, metaRoot, root); err != nil {
			return err
		}
		return setMeta(ctx, tx, metaWindow, windowID)
	})
}

func refuseOpenTasks(ctx context.Context, tx *sql.Tx) error {
	var open int
	err := tx.QueryRowContext(ctx,
		`SELECT count(*) FROM tasks WHERE state IN ('new', 'opening', 'running')`).Scan(&open)
	if err != nil {
		return fmt.Errorf("count open tasks: %w", err)
	}
	if open > 0 {
		return fmt.Errorf("%w (%d)", ErrOpenTasks, open)
	}
	return nil
}

// Read calls fn in one read transaction and returns the revision that belongs to what fn has
// read. Every change of the database raises the revision, and it never goes back.
func (s *Store) Read(ctx context.Context, fn func(tx *sql.Tx) error) (revision int64, err error) {
	err = s.inTx(ctx, &sql.TxOptions{ReadOnly: true}, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = 'revision'`).Scan(&revision); err != nil {
			return fmt.Errorf("read revision: %w", err)
		}
		return fn(tx)
	})
	return revision, err
}

// write calls fn in one transaction that holds the write lock from its start.
func (s *Store) write(ctx context.Context, fn func(tx *sql.Tx) error) error {
	return s.inTx(ctx, nil, fn)
}

func (s *Store) inTx(ctx context.Context, opts *sql.TxOptions, fn func(tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, opts)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }() // does nothing after Commit
	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit transaction: %w", err)
	}
	return nil
}

// prepare creates the tables in a new database, and checks and upgrades an existing one.
func (s *Store) prepare(ctx context.Context, hub string) error {
	exists, err := hasSchema(ctx, s.db)
	if err != nil {
		return err
	}
	if !exists {
		return s.write(ctx, func(tx *sql.Tx) error { return create(ctx, tx, hub) })
	}
	version, err := check(ctx, s.db, hub)
	if err != nil || version == schemaVersion {
		return err
	}
	return s.write(ctx, func(tx *sql.Tx) error { return upgrade(ctx, tx, hub) })
}

// upgrade adds the tables of the versions after the one of the database, unless another process has done it since.
func upgrade(ctx context.Context, tx *sql.Tx, hub string) error {
	version, err := check(ctx, tx, hub)
	if err != nil || version == schemaVersion {
		return err
	}
	for _, table := range laterTables[version-1:] {
		if _, err := tx.ExecContext(ctx, table.schema); err != nil {
			return fmt.Errorf("add table %s: %w", table.name, err)
		}
		if err := addRevisionTriggers(ctx, tx, []string{table.name}); err != nil {
			return err
		}
	}
	return setMeta(ctx, tx, metaVersion, fmt.Sprint(schemaVersion))
}

// querier is a database or a transaction.
type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// change runs one statement and returns the number of changed rows. what names it in an error.
func change(ctx context.Context, tx *sql.Tx, what, query string, args ...any) (int64, error) {
	res, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", what, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("%s: %w", what, err)
	}
	return n, nil
}

// nowMS is the current time as it is stored.
func nowMS() int64 { return time.Now().UnixMilli() }

func hasSchema(ctx context.Context, db *sql.DB) (bool, error) {
	var n int
	err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE type = 'table' AND name = 'meta'`).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("read schema: %w", err)
	}
	return n > 0, nil
}

// check returns the version of a database, and refuses one that this binary must not use for the hub.
func check(ctx context.Context, db querier, hub string) (version int, err error) {
	err = db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, metaVersion).Scan(&version)
	if err != nil {
		return 0, fmt.Errorf("read schema version: %w", err)
	}
	if version > schemaVersion {
		return 0, fmt.Errorf("schema version %d is newer than %d, update taskhub", version, schemaVersion)
	}
	saved, err := getMeta(ctx, db, metaHub)
	if err != nil {
		return 0, err
	}
	if saved != hub {
		return 0, fmt.Errorf("%w: hub is %q, the database has %q", ErrMismatch, hub, saved)
	}
	return version, nil
}

func create(ctx context.Context, tx *sql.Tx, hub string) error {
	if _, err := tx.ExecContext(ctx, schema); err != nil {
		return fmt.Errorf("create tables: %w", err)
	}
	for _, table := range laterTables {
		if _, err := tx.ExecContext(ctx, table.schema); err != nil {
			return fmt.Errorf("create table %s: %w", table.name, err)
		}
	}
	if err := setMeta(ctx, tx, metaHub, hub); err != nil {
		return err
	}
	if err := setMeta(ctx, tx, metaVersion, fmt.Sprint(schemaVersion)); err != nil {
		return err
	}
	tables, err := tableNames(ctx, tx)
	if err != nil {
		return err
	}
	return addRevisionTriggers(ctx, tx, tables)
}

// addRevisionTriggers makes every change of the tables raise the revision.
func addRevisionTriggers(ctx context.Context, tx *sql.Tx, tables []string) error {
	for _, table := range tables {
		for _, event := range []string{"INSERT", "UPDATE", "DELETE"} {
			when := ""
			if table == "meta" && event == "UPDATE" {
				when = "WHEN NEW.key <> 'revision'"
			}
			_, err := tx.ExecContext(ctx, fmt.Sprintf(
				`CREATE TRIGGER IF NOT EXISTS revision_%[1]s_%[2]s AFTER %[2]s ON %[1]s %[3]s
				BEGIN UPDATE meta SET value = value + 1 WHERE key = 'revision'; END`, table, event, when))
			if err != nil {
				return fmt.Errorf("create %s trigger on %s: %w", event, table, err)
			}
		}
	}
	return nil
}

// tableNames returns the tables of the schema, without SQLite's own.
func tableNames(ctx context.Context, tx *sql.Tx) (names []string, err error) {
	rows, err := tx.QueryContext(ctx,
		`SELECT name FROM sqlite_schema WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("list tables: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("list tables: %w", err)
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

// getMeta returns sql.ErrNoRows, wrapped, if the key is not set.
func getMeta(ctx context.Context, q querier, key string) (string, error) {
	var value string
	if err := q.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, key).Scan(&value); err != nil {
		return "", fmt.Errorf("read %s: %w", key, err)
	}
	return value, nil
}

func setMeta(ctx context.Context, tx *sql.Tx, key, value string) error {
	_, err := tx.ExecContext(ctx,
		`INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value`, key, value)
	if err != nil {
		return fmt.Errorf("save %s: %w", key, err)
	}
	return nil
}
