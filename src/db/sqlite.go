package db

import (
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

func Open(path string) (*sql.DB, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = f.Close(); err != nil {
		return nil, err
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	query := url.Values{}
	for _, pragma := range []string{"busy_timeout(5000)", "journal_mode(WAL)", "synchronous(FULL)", "foreign_keys(ON)"} {
		query.Add("_pragma", pragma)
	}
	dsn := url.URL{Scheme: "file", Path: absolute, RawQuery: query.Encode()}
	database, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, err
	}
	database.SetMaxOpenConns(1)
	database.SetMaxIdleConns(1)
	fail := func(err error) (*sql.DB, error) { database.Close(); return nil, err }
	var mode string
	var synchronous, foreignKeys int
	if err = database.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil {
		return fail(err)
	}
	if err = database.QueryRow("PRAGMA synchronous").Scan(&synchronous); err != nil {
		return fail(err)
	}
	if err = database.QueryRow("PRAGMA foreign_keys").Scan(&foreignKeys); err != nil {
		return fail(err)
	}
	if mode != "wal" || synchronous != 2 || foreignKeys != 1 {
		return fail(errors.New("SQLite durability configuration unavailable"))
	}
	parent, err := os.Open(filepath.Dir(absolute))
	if err != nil {
		return fail(err)
	}
	err = parent.Sync()
	parent.Close()
	if err != nil {
		return fail(err)
	}
	return database, nil
}
