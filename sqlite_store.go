package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	_ "modernc.org/sqlite"
)

const (
	siteDBApplicationID = 0x4b50494e // KPIN
	siteDBVersion       = 1
)

func openStore(dbFile, legacyFile string) (*siteStore, error) {
	if err := checkSiteDBPath(dbFile, legacyFile); err != nil {
		return nil, err
	}
	db, err := openSiteDB(dbFile, false)
	if err != nil {
		return nil, err
	}
	if err := initializeSiteDB(db, legacyFile); err != nil {
		db.Close()
		return nil, fmt.Errorf("initialize site database %q: %w", dbFile, err)
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS deleted_site_activations (id TEXT NOT NULL PRIMARY KEY) WITHOUT ROWID`); err != nil {
		db.Close()
		return nil, fmt.Errorf("initialize deleted-site activation log: %w", err)
	}
	sites, err := readSQLiteSites(db)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("read site database %q: %w", dbFile, err)
	}
	return &siteStore{db: db, sites: sites}, nil
}

func checkSiteDBPath(dbFile string, otherFiles ...string) error {
	dbPath, err := filepath.Abs(dbFile)
	if err != nil {
		return err
	}
	dbInfo, _ := os.Stat(dbPath)
	for _, otherFile := range otherFiles {
		if otherFile == "" {
			continue
		}
		otherPath, err := filepath.Abs(otherFile)
		if err != nil {
			return err
		}
		otherInfo, _ := os.Stat(otherPath)
		if dbPath == otherPath || (runtime.GOOS == "windows" && strings.EqualFold(dbPath, otherPath)) ||
			(dbInfo != nil && otherInfo != nil && os.SameFile(dbInfo, otherInfo)) {
			return fmt.Errorf("SQLite database and JSON state must use separate files: %q", dbFile)
		}
	}
	return nil
}

func openSiteDB(filename string, readOnly bool) (*sql.DB, error) {
	absolute, err := filepath.Abs(filename)
	if err != nil {
		return nil, err
	}
	if !readOnly {
		if err := os.MkdirAll(filepath.Dir(absolute), 0o700); err != nil {
			return nil, err
		}
		// Leave existing files alone and create new databases with private permissions.
		file, err := os.OpenFile(absolute, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			if err := file.Close(); err != nil {
				return nil, err
			}
		} else if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
	}
	path := filepath.ToSlash(absolute)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	uri := url.URL{Scheme: "file", Path: path}
	query := url.Values{"mode": {"ro"}, "_pragma": {"busy_timeout(5000)"}}
	if !readOnly {
		query.Set("mode", "rw")
		query.Add("_pragma", "synchronous(FULL)")
		query.Set("_txlock", "immediate")
	}
	uri.RawQuery = query.Encode()
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

func readSiteDBVersion(queryRow func(string, ...any) *sql.Row) (applicationID, version int, err error) {
	if err = queryRow("PRAGMA application_id").Scan(&applicationID); err == nil {
		err = queryRow("PRAGMA user_version").Scan(&version)
	}
	return
}

func unsupportedSiteDB(applicationID, version int) error {
	return fmt.Errorf("unsupported site database (application ID %#x, schema version %d)", applicationID, version)
}

func initializeSiteDB(db *sql.DB, legacyFile string) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	applicationID, version, err := readSiteDBVersion(tx.QueryRow)
	if err != nil {
		return err
	}
	if applicationID == siteDBApplicationID && version == siteDBVersion {
		return tx.Commit()
	}
	if applicationID != 0 || version != 0 {
		return unsupportedSiteDB(applicationID, version)
	}
	var hasSchema bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_schema)").Scan(&hasSchema); err != nil {
		return err
	}
	if hasSchema {
		return errors.New("existing SQLite database is not a Kinpin site database")
	}
	sites, err := readLegacySites(legacyFile)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`
		CREATE TABLE sites (
			slug TEXT NOT NULL PRIMARY KEY,
			payload TEXT NOT NULL CHECK (json_type(payload) = 'object')
		) WITHOUT ROWID
	`); err != nil {
		return err
	}
	for slug, entry := range sites {
		payload, err := json.Marshal(entry)
		if err != nil {
			return fmt.Errorf("encode legacy site %q: %w", slug, err)
		}
		if _, err := tx.Exec("INSERT INTO sites (slug, payload) VALUES (?, ?)", slug, string(payload)); err != nil {
			return fmt.Errorf("import legacy site %q: %w", slug, err)
		}
	}
	if _, err := tx.Exec(fmt.Sprintf("PRAGMA application_id = %d", siteDBApplicationID)); err != nil {
		return err
	}
	if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", siteDBVersion)); err != nil {
		return err
	}
	return tx.Commit()
}

func readLegacySites(file string) (map[string]site, error) {
	if file == "" {
		return nil, nil
	}
	data, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read legacy site state %q: %w", file, err)
	}
	var sites map[string]site
	if err := json.Unmarshal(data, &sites); err != nil {
		return nil, fmt.Errorf("decode legacy site state %q: %w", file, err)
	}
	if sites == nil {
		return nil, fmt.Errorf("legacy site state %q must be a JSON object", file)
	}
	return sites, nil
}

func readSQLiteSites(db *sql.DB) (map[string]site, error) {
	rows, err := db.Query("SELECT slug, payload FROM sites")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	sites := make(map[string]site)
	for rows.Next() {
		var slug string
		var payload []byte
		if err := rows.Scan(&slug, &payload); err != nil {
			return nil, err
		}
		var entry site
		if err := json.Unmarshal(payload, &entry); err != nil {
			return nil, fmt.Errorf("decode stored site %q: %w", slug, err)
		}
		sites[slug] = entry
	}
	return sites, rows.Err()
}

func exportSites(dbFile, output string) error {
	db, err := openSiteDB(dbFile, true)
	if err != nil {
		return err
	}
	defer db.Close()
	applicationID, version, err := readSiteDBVersion(db.QueryRow)
	if err != nil {
		return err
	}
	if applicationID != siteDBApplicationID || version != siteDBVersion {
		return unsupportedSiteDB(applicationID, version)
	}
	sites, err := readSQLiteSites(db)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(output, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(file)
	encoder.SetIndent("", "  ")
	if err = encoder.Encode(sites); err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(output)
	}
	return err
}
