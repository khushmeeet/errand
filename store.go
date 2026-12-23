package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	_ "modernc.org/sqlite"
)

// keepDeleted is how long a deleted task stays in the file, at the least.
const keepDeleted = 24 * time.Hour

// steps bring a database up to date. SQLite's user_version counts the ones that have
// run, so a change to the schema is a new step at the end, never an edit to an old one.
//
// AUTOINCREMENT keeps an id from being used twice: a bookmark to a deleted list must not
// open a newer one. list_id has no foreign key, because a deleted task may outlive its
// list; Undo then puts it in the first list.
var steps = []string{
	`CREATE TABLE lists (
		id   INTEGER PRIMARY KEY AUTOINCREMENT,
		name TEXT NOT NULL
	) STRICT;
	CREATE TABLE tasks (
		id         INTEGER PRIMARY KEY AUTOINCREMENT,
		list_id    INTEGER NOT NULL,
		title      TEXT NOT NULL,
		due        TEXT NOT NULL DEFAULT '',   -- 2026-12-23, or empty
		created_at INTEGER NOT NULL,           -- Unix seconds
		done_at    INTEGER NOT NULL DEFAULT 0, -- Unix seconds, 0 while open
		deleted_at INTEGER NOT NULL DEFAULT 0  -- Unix nanoseconds, 0 unless deleted
	) STRICT;
	INSERT INTO lists (name) VALUES ('Personal'), ('Work'), ('Home');`,
}

type List struct {
	ID         int64
	Name       string
	Open, Done int
}

type Task struct {
	ID, ListID int64
	Title      string
	Due        string
	DoneAt     int64
}

type Store struct {
	db  *sql.DB
	now func() time.Time
}

// OpenStore opens the database file, making it if need be, brings its schema up to date
// and removes the tasks that were deleted long enough ago.
func OpenStore(path string, now func() time.Time) (*Store, error) {
	if path == "" {
		// SQLite would use a temporary file, and lose every task at the end.
		return nil, errors.New("the database needs a file name")
	}
	dsn := url.URL{
		Scheme:   "file",
		Opaque:   (&url.URL{Path: path}).EscapedPath(),
		RawQuery: "_busy_timeout=5000&_journal_mode=WAL&_txlock=immediate",
	}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, err
	}
	// One person, one connection: writes queue up here and never find the file locked.
	db.SetMaxOpenConns(1)
	s := &Store{db: db, now: now}
	if err := s.prepare(); err != nil {
		db.Close()
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) prepare() error {
	return s.tx(context.Background(), func(tx *sql.Tx) error {
		var version int
		if err := tx.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
			return err
		}
		if version > len(steps) {
			return fmt.Errorf("the database has schema version %d, but this errand only knows %d; use a newer one", version, len(steps))
		}
		for _, step := range steps[version:] {
			if _, err := tx.Exec(step); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, len(steps))); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM tasks WHERE deleted_at > 0 AND deleted_at <= ?`,
			s.now().Add(-keepDeleted).UnixNano())
		return err
	})
}

func (s *Store) tx(ctx context.Context, do func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := do(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// Ping reads from the file, so it fails when the database can't answer.
func (s *Store) Ping(ctx context.Context) error {
	var n int
	return s.db.QueryRowContext(ctx, `SELECT count(*) FROM lists`).Scan(&n)
}

// Lists gives every list in the order they were made, with its number of tasks.
func (s *Store) Lists(ctx context.Context) ([]List, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT l.id, l.name, count(t.id) FILTER (WHERE t.done_at = 0), count(t.id) FILTER (WHERE t.done_at > 0)
		FROM lists l LEFT JOIN tasks t ON t.list_id = l.id AND t.deleted_at = 0
		GROUP BY l.id ORDER BY l.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var lists []List
	for rows.Next() {
		var l List
		if err := rows.Scan(&l.ID, &l.Name, &l.Open, &l.Done); err != nil {
			return nil, err
		}
		lists = append(lists, l)
	}
	return lists, rows.Err()
}

// Tasks gives the tasks of one list, or of all with list 0. Open ones come first, soonest
// due at the top and then the undated, newest first. Done ones follow, latest first.
func (s *Store) Tasks(ctx context.Context, list int64, show string) ([]Task, error) {
	return s.tasks(ctx, `
		deleted_at = 0 AND (?1 = 0 OR list_id = ?1)
		AND (?2 = 'all' OR (done_at > 0) = (?2 = 'done'))
		ORDER BY done_at > 0, done_at DESC,
			CASE WHEN done_at = 0 THEN due = '' END, CASE WHEN done_at = 0 THEN due END,
			created_at DESC, id DESC`, list, show)
}

// Deleted gives the tasks that were deleted at one moment.
func (s *Store) Deleted(ctx context.Context, at int64) ([]Task, error) {
	return s.tasks(ctx, `deleted_at = ? AND deleted_at > 0 ORDER BY id`, at)
}

func (s *Store) tasks(ctx context.Context, where string, args ...any) ([]Task, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, list_id, title, due, done_at FROM tasks WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tasks []Task
	for rows.Next() {
		var t Task
		if err := rows.Scan(&t.ID, &t.ListID, &t.Title, &t.Due, &t.DoneAt); err != nil {
			return nil, err
		}
		tasks = append(tasks, t)
	}
	return tasks, rows.Err()
}

// AddTask adds an open task to a list, or to the first list with list 0.
func (s *Store) AddTask(ctx context.Context, list int64, title, due string) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		if list == 0 {
			if err := tx.QueryRow(`SELECT min(id) FROM lists`).Scan(&list); err != nil {
				return err
			}
		}
		if err := listExists(tx, list); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO tasks (list_id, title, due, created_at) VALUES (?, ?, ?, ?)`,
			list, title, due, s.now().Unix())
		return err
	})
}

func (s *Store) EditTask(ctx context.Context, id, list int64, title, due string) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		if err := listExists(tx, list); err != nil {
			return err
		}
		res, err := tx.Exec(`UPDATE tasks SET list_id = ?, title = ?, due = ? WHERE id = ? AND deleted_at = 0`,
			list, title, due, id)
		return changed(res, err, noTask)
	})
}

// SetDone checks or unchecks a task. Checking one that is already done, from a page that
// is out of date, keeps the time it was first done.
func (s *Store) SetDone(ctx context.Context, id int64, done bool) error {
	var at int64
	if done {
		at = s.now().Unix()
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE tasks SET done_at = CASE WHEN ?1 > 0 AND done_at > 0 THEN done_at ELSE ?1 END
		WHERE id = ?2 AND deleted_at = 0`, at, id)
	return changed(res, err, noTask)
}

func (s *Store) DeleteTask(ctx context.Context, id int64) (at int64, err error) {
	at, n, err := s.delete(ctx, `id = ?1`, id)
	if err == nil && n == 0 {
		err = noTask
	}
	return at, err
}

// ClearDone deletes the done tasks of one list, or of all with list 0. With none to
// delete, at is 0.
func (s *Store) ClearDone(ctx context.Context, list int64) (at int64, err error) {
	at, n, err := s.delete(ctx, `done_at > 0 AND (?1 = 0 OR list_id = ?1)`, list)
	if n == 0 {
		at = 0
	}
	return at, err
}

// delete marks tasks as deleted, all with the same moment. Undo finds them by it, so no
// two deletions may share one, even when the clock stands still or goes back.
func (s *Store) delete(ctx context.Context, where string, arg int64) (at, n int64, err error) {
	err = s.tx(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRow(`SELECT coalesce(max(deleted_at), 0) FROM tasks`).Scan(&at); err != nil {
			return err
		}
		at = max(at+1, s.now().UnixNano())
		res, err := tx.Exec(`UPDATE tasks SET deleted_at = ?2 WHERE deleted_at = 0 AND `+where, arg, at)
		if err != nil {
			return err
		}
		n, err = res.RowsAffected()
		return err
	})
	return at, n, err
}

// Undo brings back the tasks deleted at one moment. If their list has gone since, they
// come back in the first list.
func (s *Store) Undo(ctx context.Context, at int64) error {
	if at <= 0 {
		return noUndo
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE tasks SET deleted_at = 0,
			list_id = CASE WHEN list_id IN (SELECT id FROM lists) THEN list_id ELSE (SELECT min(id) FROM lists) END
		WHERE deleted_at = ?`, at)
	return changed(res, err, noUndo)
}

func (s *Store) AddList(ctx context.Context, name string) (int64, error) {
	res, err := s.db.ExecContext(ctx, `INSERT INTO lists (name) VALUES (?)`, name)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) RenameList(ctx context.Context, id int64, name string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE lists SET name = ? WHERE id = ?`, name, id)
	return changed(res, err, noList)
}

// DeleteList deletes a list with no tasks, open or done, unless it is the last one.
func (s *Store) DeleteList(ctx context.Context, id int64) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		if err := listExists(tx, id); err != nil {
			return err
		}
		var tasks, lists int
		err := tx.QueryRow(`SELECT (SELECT count(*) FROM tasks WHERE list_id = ? AND deleted_at = 0),
			(SELECT count(*) FROM lists)`, id).Scan(&tasks, &lists)
		if err != nil {
			return err
		}
		if tasks > 0 {
			return problem{http.StatusBadRequest, "A list with tasks in it, open or done, can’t be deleted."}
		}
		if lists == 1 {
			return problem{http.StatusBadRequest, "The last list can’t be deleted."}
		}
		_, err = tx.Exec(`DELETE FROM lists WHERE id = ?`, id)
		return err
	})
}

func listExists(tx *sql.Tx, id int64) error {
	var one int
	err := tx.QueryRow(`SELECT 1 FROM lists WHERE id = ?`, id).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return noList
	}
	return err
}

// changed checks the result of an update, and gives missing if it touched no row.
func changed(res sql.Result, err error, missing problem) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return missing
	}
	return err
}
