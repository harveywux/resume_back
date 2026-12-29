package services

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"resumeai/models"
)

type keywordModelFixture struct {
	legacy, committed          bool
	saveError, experienceError error
}
type keywordModelConnector struct{ state *keywordModelFixture }
type keywordModelDriver struct{}
type keywordModelConn struct{ state *keywordModelFixture }
type keywordModelTx struct{ state *keywordModelFixture }
type keywordModelRows struct {
	rows    [][]driver.Value
	columns []string
}

func (c keywordModelConnector) Connect(context.Context) (driver.Conn, error) {
	return keywordModelConn{c.state}, nil
}
func (keywordModelConnector) Driver() driver.Driver { return keywordModelDriver{} }
func (keywordModelDriver) Open(string) (driver.Conn, error) {
	return nil, errors.New("connector required")
}
func (keywordModelConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("unexpected prepared statement")
}
func (keywordModelConn) Close() error                { return nil }
func (c keywordModelConn) Begin() (driver.Tx, error) { return keywordModelTx{c.state}, nil }
func (tx keywordModelTx) Commit() error              { tx.state.committed = true; return nil }
func (keywordModelTx) Rollback() error               { return nil }
func (r *keywordModelRows) Columns() []string        { return r.columns }
func (*keywordModelRows) Close() error               { return nil }
func (r *keywordModelRows) Next(dest []driver.Value) error {
	if len(r.rows) == 0 {
		return io.EOF
	}
	copy(dest, r.rows[0])
	r.rows = r.rows[1:]
	return nil
}
func keywordRows(values ...driver.Value) *keywordModelRows {
	cols := make([]string, len(values))
	for i := range cols {
		cols[i] = fmt.Sprint(i)
	}
	return &keywordModelRows{columns: cols, rows: [][]driver.Value{values}}
}
func (c keywordModelConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if strings.Contains(query, "SELECT id FROM users") {
		return keywordRows(int64(42)), nil
	}
	if strings.Contains(query, "FROM users u LEFT JOIN resumes") {
		if len(args) != 1 || args[0].Value != int64(42) {
			return nil, errors.New("profile must be user scoped")
		}
		if strings.Contains(query, "email") || strings.Contains(query, "marketing") {
			return nil, errors.New("keyword query must not require mail fields")
		}
		return keywordRows(int64(0), int64(42), "", "[]", "", "", "", "", "", `{"target_role":"Engineer"}`), nil
	}
	if !strings.Contains(query, "INSERT INTO resumes") {
		return nil, errors.New("unexpected query")
	}
	if c.state.saveError != nil {
		return nil, c.state.saveError
	}
	if c.state.legacy && strings.Contains(query, "resume_name") {
		return nil, errors.New("column resume_name does not exist")
	}
	now := time.Now()
	if c.state.legacy {
		return keywordRows(int64(1), int64(42), "Name", "", "", "summary", "[]", "classic-professional", now, now), nil
	}
	return keywordRows(int64(1), int64(42), "Name", "", "", "summary", "[]", "classic-professional", "", "", "", "", "", now, now), nil
}
func (c keywordModelConn) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	if !strings.Contains(query, "DELETE FROM experiences") {
		return nil, errors.New("unexpected write, including email preference changes")
	}
	if c.state.experienceError != nil {
		return nil, c.state.experienceError
	}
	return driver.RowsAffected(1), nil
}

func TestKeywordSchedulerSaveHookOnlyAfterSuccessfulProfileSave(t *testing.T) {
	for _, tc := range []struct {
		name     string
		state    keywordModelFixture
		wantHook bool
	}{
		{"current schema", keywordModelFixture{}, true},
		{"legacy schema", keywordModelFixture{legacy: true}, true},
		{"resume error", keywordModelFixture{saveError: errors.New("save failed")}, false},
		{"experience error", keywordModelFixture{experienceError: errors.New("experience failed")}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := sql.OpenDB(keywordModelConnector{&tc.state})
			defer db.Close()
			model := models.NewResumeModel(db)
			calls := 0
			model.SetProfileSavedHook(func(userID int) {
				calls++
				if userID != 42 || !tc.state.committed {
					t.Fatalf("hook ran before complete save: user=%d committed=%v", userID, tc.state.committed)
				}
			})
			_, err := model.SaveProfile(t.Context(), 42, models.ResumeProfileSaveInput{Summary: "Go", Experiences: []models.ExperienceInput{}})
			if (err == nil) != tc.wantHook || (calls == 1) != tc.wantHook {
				t.Fatalf("error=%v calls=%d", err, calls)
			}
			model.SetProfileSavedHook(nil)
			model.NotifyProfileSaved(42)
			if calls > 1 {
				t.Fatal("removed hook was invoked")
			}
		})
	}
}

func TestKeywordSchedulerProfileQueryIncludesUsersWithoutResume(t *testing.T) {
	db := sql.OpenDB(keywordModelConnector{&keywordModelFixture{}})
	defer db.Close()
	model := models.NewResumeModel(db)
	ids, err := model.ListKeywordMatchingUserIDs(t.Context())
	if err != nil || len(ids) != 1 || ids[0] != 42 {
		t.Fatalf("ids=%v err=%v", ids, err)
	}
	profile, err := model.GetKeywordMatchingProfile(t.Context(), 42)
	if err != nil {
		t.Fatal(err)
	}
	if profile.Resume.ID != 0 || profile.Resume.UserID != 42 || keywordMatchInput(profile, nil).Position != "Engineer" {
		t.Fatalf("profile without resume was lost: %+v", profile)
	}
}
